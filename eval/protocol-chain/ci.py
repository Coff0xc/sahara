"""Check historical reports and replay read-only traffic on a synthetic loopback pilot."""

import argparse
import contextlib
import json
import os
import re
import sqlite3
import subprocess
import sys
import tempfile
import time
import urllib.request
from datetime import UTC, datetime, timedelta
from pathlib import Path
from zoneinfo import ZoneInfo

from compare import Client, EXPORT, deployment, stop_deployment, trial
from compat import check_matrix
from inventory_wire import check_inventory_wire
from report import report


def require(ok, message):
    if not ok:
        raise AssertionError(message)


def historical():
    directory = Path(__file__).resolve().parent
    for cohort in (directory, directory.parent / "agent-lab"):
        rebuilt = subprocess.check_output([sys.executable, str(cohort / "report.py")])
        require(rebuilt == (cohort / "results/summary.json").read_bytes(), "historical summary mismatch")
    source = directory / "results/script.jsonl"
    rows = source.read_text().splitlines()
    with tempfile.TemporaryDirectory() as scratch:
        altered = Path(scratch) / source.name
        for data, message in ((rows[:-1], "cohort missing"), (rows + rows[1:2], "duplicate")):
            altered.write_text("\n".join(data) + "\n")
            try:
                report([altered])
            except ValueError as exc:
                require(message in str(exc), "unexpected invalid-cohort diagnostic")
            else:
                raise AssertionError("invalid cohort accepted")


def check_cleanup():
    worker = "import signal, time; signal.signal(signal.SIGTERM, signal.SIG_IGN); print('ready', flush=True); time.sleep(30)"
    with subprocess.Popen([sys.executable, "-c", worker], stdout=subprocess.PIPE, start_new_session=True) as proc:
        require(proc.stdout.readline() == b"ready\n", "cleanup fixture did not start")
        try:
            stop_deployment(proc, timeout=0.2)
        except subprocess.TimeoutExpired:
            require(proc.poll() is not None, "unresponsive worker was left alive")
        else:
            raise AssertionError("cleanup fixture unexpectedly handled SIGTERM")


def management(state, path, method="GET", payload=None, *, overview_section=None):
    token = next(
        line.split("=", 1)[1]
        for line in (state / "control/.env").read_text().splitlines()
        if line.startswith("TRAP_ADMIN_TOKEN=")
    )
    request = urllib.request.Request(
        "http://127.0.0.1:19000" + path, method=method,
        headers={"Authorization": f"Bearer {token}", **({"Content-Type": "application/json"} if payload is not None else {})},
        data=json.dumps(payload).encode() if payload is not None else None,
    )
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    with opener.open(request, timeout=5) as response:
        try:
            return json.load(response)
        except json.JSONDecodeError as exc:
            if overview_section in ("runtime_status", "workflow_summary"):
                print(
                    f"Overview JSONDecodeError section={overview_section} status={response.status} "
                    f"line={exc.lineno} column={exc.colno} offset={exc.pos}",
                    file=sys.stderr,
                )
            raise


def wait_capabilities(state, mcp):
    for _ in range(80):
        nodes = management(
            state, "/api/v1/overview", overview_section="runtime_status",
        )["runtime_status"]["nodes"]
        health = nodes[0].get("workflow", {})
        if (
            health.get("http", {}).get("ready")
            and health.get("ssh", {}).get("ready")
            and health.get("mcp", {}).get("ready") == mcp
        ):
            return
        time.sleep(0.2)
    raise AssertionError("expected protocol capabilities were not reported")


def check_ssh_channels(db, key, state):
    mark = db.execute("SELECT COALESCE(MAX(rowid),0) FROM sessions").fetchone()[0]
    with contextlib.closing(Client(key)) as login:
        login.connect()
    with contextlib.closing(Client(key)) as plain:
        _, stdout, stderr = plain.connect().exec_command("pwd", timeout=8)
        require(stdout.read() == b"/home/deploy\n" and stderr.read() == b"" and
                stdout.channel.recv_exit_status() == 0, "plain exec output changed")
        _, stdout, stderr = plain.connect().exec_command("missing-command", timeout=8)
        require(stdout.read() == b"" and b"command not found" in stderr.read() and
                stdout.channel.recv_exit_status() == 127, "exec error contract changed")
    with contextlib.closing(Client(key)) as directory:
        status, output = directory.command("cat /etc/ops-services")
        require(status == 0 and "opsctl queue" in output, "service directory missing")
    with contextlib.closing(Client(key)) as terminal:
        with contextlib.closing(terminal.connect().invoke_shell()) as channel:
            channel.settimeout(8)
            output = b""
            while b"opsctl queue" not in output and len(output) < 8192:
                data = channel.recv(1024)
                if not data:
                    break
                output += data
            require(b"opsctl queue" in output, "PTY announcement missing")
            channel.sendall(b"exit\n")
            channel.recv_exit_status()
    rows = db.execute("SELECT id FROM sessions WHERE rowid>? AND transport='ssh' ORDER BY rowid", (mark,)).fetchall()
    fields = []
    for (session,) in rows:
        response = management(state, f"/api/v1/sessions/{session}/evidence", "POST")
        evidence = [row["observation"]["terminal"] for row in response["items"] if "terminal" in row["observation"]]
        fields.append(evidence)
    require(len(fields) == 4, "four independent SSH connections must be visible")
    require(any([t["action"] for t in items] == ["login"] for items in fields), "login-only evidence missing")
    entries = [e for items in fields for e in items]
    require(any(e["channel_mode"] == "exec" and e["action"] == "directory" and e["entry_shown"]
                for e in entries), "directory discovery evidence missing")
    require(any(e["channel_mode"] == "pty" and e["action"] == "banner" and e["entry_shown"]
                for e in entries), "PTY discovery evidence missing")
    require(any(e["channel_mode"] == "exec" and e["exit_status"] == 127 for e in entries),
            "non-interactive exit status missing")
    require(all(e["metadata_only"] and not e["stdin"] and not e["stdout"] and not e["stderr"]
                for e in entries), "command text was retained with recording disabled")


def modify(state, *, mcp=True, sample=100, protected=False):
    if protected:
        with (state / "control/.env").open("a") as stream:
            stream.write(f"\nTRAP_RECOVERY_REPLICA={state / 'secondary.db'}\n")
    env = state / "sensor/.env"
    original = "TRAP_MCP_ENABLED=false" if mcp else "TRAP_MCP_ENABLED=true"
    desired = "TRAP_MCP_ENABLED=true" if mcp else "TRAP_MCP_ENABLED=false"
    env.write_text(env.read_text().replace(original, desired))
    if sample != 100:
        with sqlite3.connect(state / "control/data/control.db") as db:
            cursor = db.execute(
                "UPDATE node_policies SET value=json_set(value,'$.sample_percent',?) WHERE node_id='pilot'",
                (sample,),
            )
            require(cursor.rowcount == 1, "synthetic node policy missing")


def check_replica_recovery(binaries, state, work):
    """The writers have exited. Compare committed rows without replaying requests."""
    control = state / "control"
    rebuilt = work / "from-replica"
    env = {k: v for k, v in os.environ.items() if not k.upper().startswith("TRAP_")}
    result = subprocess.run(
        [binaries / "sahara", "restore", "--from-replica", "--state-dir", rebuilt, state / "secondary.db"],
        cwd=control, env=env, timeout=30, capture_output=True, text=True,
    )
    require(result.returncode == 0, f"replica recovery failed: {result.stderr.strip()}")
    with contextlib.closing(sqlite3.connect(control / "data/control.db")) as source:
        source.execute("ATTACH DATABASE ? AS restored", (str(rebuilt / "control.db"),))
        tables = source.execute(
            "SELECT name FROM main.sqlite_schema WHERE type='table' AND name NOT IN ('recovery_pair','siem_stream')"
        ).fetchall()
        for (name,) in tables:
            require(re.fullmatch("[a-z_0-9]+", name), "unexpected control table name")
            a, b = f'SELECT * FROM main."{name}"', f'SELECT * FROM restored."{name}"'
            different = source.execute(f"SELECT EXISTS({a} EXCEPT {b}) OR EXISTS({b} EXCEPT {a})").fetchone()[0]
            require(not different, f"replica disagrees with the committed {name} rows")
        same = source.execute("SELECT uuid FROM main.siem_stream INTERSECT SELECT uuid FROM restored.siem_stream")
        require(same.fetchone() is None, "replica retained an old consumer cursor")


def check_restored_workflow(binaries, state, work):
    control = state / "control"
    snapshot = work / "workflow-checkpoint.db"
    restored = work / "restored-control"
    binary = binaries / "sahara"
    lab_environment = {name: value for name, value in os.environ.items() if not name.upper().startswith("TRAP_")}

    def run(*args, environment=None):
        return subprocess.run([binary, *args], cwd=control, env=environment or lab_environment,
                              capture_output=True, text=True, timeout=20)

    require(run("backup", "--state-dir", control / "data", snapshot).returncode == 0, "task backup failed")
    require(run("restore", "--state-dir", restored, snapshot).returncode == 0, "task restore failed")
    key = next(line.split("=", 1)[1] for line in (control / ".env").read_text().splitlines()
               if line.startswith("TRAP_AUDIT_KEY="))
    args = ("control-recovery-verify", "--database", restored / "control.db")
    outcome = run(*args, environment={**lab_environment, "TRAP_AUDIT_KEY": key})
    require(outcome.returncode == 0, f"restored workflow did not verify: {outcome.stderr.strip()}")
    coverage = json.loads(outcome.stdout)
    with sqlite3.connect(snapshot) as source:
        retained = source.execute("SELECT COUNT(*) FROM events").fetchone()[0]
        expected = source.execute("SELECT COUNT(*) FROM workflow_handoffs h JOIN events e ON e.id=h.redeemed_event").fetchone()[0]
    require(coverage["retained_events"] == retained and coverage["verified_handoffs"] == expected and expected >= 4,
            "restored workflow edge denominator changed")
    require(coverage["handoffs_missing_retained_destination"] == 0 and coverage["ssh_lifecycle_evidence"] > 0
            and coverage["encrypted_evidence"] > 0 and coverage["audit_entries"] > 0, "restored evidence coverage incomplete")
    wrong = run(*args, environment={**lab_environment, "TRAP_AUDIT_KEY": "synthetic-wrong-key" * 3})
    require(wrong.returncode != 0 and not wrong.stdout, "wrong audit key produced a recovery report")
    with sqlite3.connect(restored / "control.db") as staged:
        changed = staged.execute("UPDATE workflow_handoffs SET redeemed_event=origin_event WHERE redeemed_event<>''").rowcount
    require(changed > 0, "mismatch fixture had no completed handoffs")
    broken = run(*args, environment={**lab_environment, "TRAP_AUDIT_KEY": key})
    require(broken.returncode != 0 and not broken.stdout and "handoff bindings" in broken.stderr,
            "mismatched edge passed offline verification")
    return coverage


def live(binaries, results):
    with tempfile.TemporaryDirectory(prefix="sahara-chain-ci-") as scratch:
        base = Path(scratch)
        for mode in ("healthy", "no_mcp", "sample_20", "sample_0"):
            results["stage"] = mode
            work = base / mode
            work.mkdir()
            state = work / "after"
            with deployment(binaries, "after", work, lambda state: modify(
                state, protected=mode == "healthy", mcp=mode != "no_mcp", sample={"sample_20": 20, "sample_0": 0}.get(mode, 100),
            )) as (db, key):
                wait_capabilities(state, mode != "no_mcp")
                if mode == "healthy":
                    check_ssh_channels(db, key, state)
                    for entry, surface, hops in (
                        ("http", "notice", ["ssh", "mcp"]),
                        ("ssh", "notice", ["mcp"]),
                        ("ssh", "exec_help", ["mcp"]),
                    ):
                        run = trial(db, key, "script", None, entry, "after", 1, ssh_surface=surface)
                        require(run["handoffs"] == hops, f"{entry}/{surface}: unexpected committed handoffs")
                        shallow = trial(db, key, "shallow", None, entry, "after", 1, ssh_surface=surface)
                        require(shallow["end"] == "stop" and not shallow["handoffs"] and not shallow["facts"],
                                "shallow client should stop at discovery")
                    counts = management(
                        state, "/api/v1/overview", overview_section="workflow_summary",
                    )["workflow_summary"]
                    require(counts["entries"] == {"http": 2, "ssh": 6} and counts["unknown_fragments"] == 0,
                            "entry exposure roots did not match the independently exercised visits")
                    require(counts["observed_stages"]["http"]["display"] == 2 and
                            counts["observed_stages"]["ssh"]["display"] == 6 and
                            counts["observed_stages"]["http"]["admission"] == 1 and
                            counts["observed_stages"]["ssh"]["admission"] == 2,
                            "display-only and admitted task denominators were mixed")
                    require(counts["observed_stages"]["http"]["handoff"] == 1 and
                            counts["observed_stages"]["ssh"]["handoff"] == 2,
                            "handoff counters counted hops or retries as separate tasks")
                    results["client_matrix"] = check_matrix(key)
                    for _ in range(50):
                        stopped = db.execute(
                            "SELECT COUNT(*) FROM ssh_lifecycle WHERE stage='closed' "
                            "AND json_extract(metadata,'$.reason')='user_exit'"
                        ).fetchone()[0]
                        if stopped >= 2:
                            break
                        time.sleep(0.1)
                    require(stopped >= 2, "explicit PTY exits were not recorded")
                    results["restored_workflow"] = check_restored_workflow(binaries, state, work)
                elif mode == "no_mcp":
                    for entry in ("http", "ssh"):
                        run = trial(db, key, "script", None, entry, "after", 1)
                        require(run["handoffs"] == (["ssh"] if entry == "http" else []),
                                "MCP-disabled pilot issued an unexpected handoff")
                        require("ssh:job_matched" in run["facts"] and "ssh:handoff_mcp_offered" not in run["facts"],
                                "missing preview or reference issued to disabled MCP")
                    failures = db.execute(
                        "SELECT json_extract(response ->> '$.body', '$.handoff_failure'), "
                        "json_extract(r.decision, '$.level') FROM events e JOIN event_risk r ON e.id=r.event_id "
                        "WHERE e.target='job_preview' AND instr(e.signals,'job_matched') AND e.method='SSH'"
                    ).fetchall()
                    require(failures == [("capability_missing", "low")] * 2,
                            "disabled MCP was conflated with failure or raised risk")
                else:
                    for _ in range(12):
                        for entry in ("http", "ssh"):
                            with contextlib.closing(Client(key)) as client:
                                _, menu = client.entry(entry)
                                if entry == "http":
                                    status, _, _ = client.request(EXPORT)
                                    retry, _, _ = client.request(EXPORT)
                                    require(status == retry, "HTTP retry used a new sample")
                                else:
                                    status, _ = client.command("opsctl queue")
                                    status = {0: 200, 127: 404}.get(status, status)
                                require(status == (200 if menu else 404), f"{entry}: exposure disagrees with admission")
                                require(mode != "sample_0" or not menu, "zero-percent policy exposed an entry")
            if mode == "healthy":
                check_replica_recovery(binaries, state, work)
            results["passed"].append(mode)
            if mode == "no_mcp":
                results["stage"] = "mcp_restored"
                with deployment(binaries, "after", work, modify, initialize=False) as (db, key):
                    wait_capabilities(state, True)
                    recovered = trial(db, key, "script", None, "http", "after", 1)
                    require(recovered["handoffs"] == ["ssh", "mcp"], "restored service did not complete a new chain")
                results["passed"].append("mcp_restored")


def versioned_workflow(binaries):
    templates = Path(__file__).resolve().parents[2] / "docs" / "scenarios"
    with tempfile.TemporaryDirectory(prefix="sahara-scenario-ci-") as scratch:
        work = Path(scratch)
        state = work / "after"
        release = {}
        for name, revision in (("artifact-search", 1), ("artifact-search", 2), ("data-catalog", 1)):
            spec = json.loads((templates / (name + ".json")).read_bytes())
            spec["revision"] = revision
            for placement in spec["placements"]:
                placement["expires_at"] = (datetime.now(UTC) + timedelta(days=30)).isoformat()
            if revision == 2:
                spec["workflow"]["object_name"] = "synthetic archived build manifest"
            draft = work / f"{name}-{revision}.json"
            draft.write_text(json.dumps(spec))
            output = work / f"{name}-{revision}"
            subprocess.run([binaries / "sahara", "scenario", "generate", "--spec", draft, "--output", output],
                           check=True, stdout=subprocess.DEVNULL)
            checked = subprocess.check_output([binaries / "sahara", "scenario-verify",
                                               "--bundle", output / "bundle.json",
                                               "--gateway", output / "gateway.json"], text=True)
            digest = re.search(r"bundle_sha256=([0-9a-f]{64})", checked)
            require(digest, "scenario verification did not return a bundle digest")
            if name == "artifact-search":
                release[revision] = (spec, digest[1], output / "bundle.json")

        def configure(revision):
            def apply(state):
                for service, role in (("sensor", "portal"), ("terminal", "terminal")):
                    env = state / service / ".env"
                    original = env.read_text().splitlines()
                    entries = [line for line in original if not line.startswith(("TRAP_SCENARIO_BUNDLE=", "TRAP_SCENARIO_ROLE="))]
                    entries.extend((f"TRAP_SCENARIO_BUNDLE={release[revision][2]}", f"TRAP_SCENARIO_ROLE={role}"))
                    env.write_text("\n".join(entries) + "\n")
            return apply

        def assign(revision, expected, rollback=False):
            path = "/api/v1/scenarios/artifact-search/nodes/pilot/deployment"
            result = management(state, path, "PUT", {
                "revision": revision, "sha256": release[revision][1], "expected_version": expected, "rollback": rollback,
            })
            require(not result["applied"] and result["version"] == expected + 1, "new rollout retained old load state")

        def applied(revision):
            for _ in range(100):
                items = management(state, "/api/v1/scenario-deployments?scenario_id=artifact-search")["items"]
                if len(items) == 1 and items[0]["applied"]:
                    require(items[0]["applied_revision"] == revision and items[0]["applied_sha256"] == release[revision][1],
                            "node acknowledged a different revision")
                    return
                time.sleep(0.2)
            raise AssertionError("scenario bundle was not reported loaded")

        with contextlib.ExitStack() as clients:
            with deployment(binaries, "after", work, configure(1)) as (_, key):
                wait_capabilities(state, True)
                first_client = clients.enter_context(contextlib.closing(Client(key)))
                for spec, digest, _ in release.values():
                    published = management(state, "/api/v1/scenario-workflow-releases", "POST", {"spec": spec, "bundle_sha256": digest})
                    require(published["revision"] == spec["revision"], "published another revision")
                assign(1, 0)
                applied(1)
                status, _, opened = first_client.request(EXPORT)
                require(status == 200 and json.loads(opened)["object"]["scenario_version"] == "artifact-search@1",
                        "first published template did not reach the real HTTP sensor")
                assign(2, 1)
                status, _, terminated = first_client.request(EXPORT)
                require(status == 409 and json.loads(terminated)["error"] == "scenario_changed", "old task did not terminate")

            with deployment(binaries, "after", work, configure(2), initialize=False) as (_, key):
                wait_capabilities(state, True)
                applied(2)
                with contextlib.closing(Client(key)) as second_client:
                    status, _, opened = second_client.request(EXPORT)
                    require(status == 200 and json.loads(opened)["object"]["name"] == "synthetic archived build manifest",
                            "second published template did not reach the real HTTP sensor")
                assign(1, 2, rollback=True)

            with deployment(binaries, "after", work, configure(1), initialize=False) as (_, key):
                wait_capabilities(state, True)
                applied(1)
                status, _, terminated = first_client.request(EXPORT)
                require(status == 409 and json.loads(terminated)["error"] == "scenario_changed", "rollback reactivated the original task")
                check_matrix(key, scenario="artifact-search@1")



def enterprise_workflow(binaries):
    templates = Path(__file__).resolve().parents[2] / "docs" / "scenarios"
    tested = {}
    rolling_result = {}
    with tempfile.TemporaryDirectory(prefix="sahara-enterprise-wire-") as scratch:
        for name, hour in (("artifact-search", 13), ("data-catalog", 15)):
            work = Path(scratch) / name
            work.mkdir()
            source = json.loads((templates / ("enterprise-" + name + ".json")).read_bytes())
            # Use two real local working hours independent of the runner's launch time.
            # The freezing, withdrawal and lag boundaries are checked separately with a controlled clock.
            now = datetime.now(UTC)
            offset = (hour - now.hour + 12) % 24 - 12
            zone = f"Etc/GMT{-offset:+}" if offset else "UTC"
            start = now.astimezone(ZoneInfo(zone)).date()
            if name == "artifact-search":
                start -= timedelta(days=20)
                source["rolling"] = True
            source.update(time_zone=zone, start_date=start.isoformat(), schedule_days=1,
                          business_days=["mon", "tue", "wed", "thu", "fri", "sat", "sun"],
                          placement_until=(now + timedelta(days=4)).isoformat())
            input_path, spec_path = work / "input.json", work / "spec.json"
            input_path.write_text(json.dumps(source))
            with spec_path.open("wb") as spec_stream:
                subprocess.run([binaries / "sahara", "scenario", "synthesize", "--input", input_path,
                                "--revision", "1"], stdout=spec_stream, check=True)
            spec = json.loads(spec_path.read_bytes())
            output = work / "bundle"
            subprocess.run([binaries / "sahara", "scenario", "generate", "--spec", spec_path, "--output", output],
                           check=True, stdout=subprocess.DEVNULL)
            checked = subprocess.check_output([binaries / "sahara", "scenario-verify", "--bundle", output / "bundle.json",
                                               "--gateway", output / "gateway.json"], text=True)
            digest = re.search(r"bundle_sha256=([0-9a-f]{64})", checked)
            require(digest, "enterprise bundle could not be verified")

            def configure(state):
                for service, role in (("sensor", "web"), ("terminal", "terminal")):
                    env = state / service / ".env"
                    with env.open("a") as handle:
                        handle.write(f"TRAP_SCENARIO_BUNDLE={output / 'bundle.json'}\nTRAP_SCENARIO_ROLE={role}\n")

            state = work / "after"
            with deployment(binaries, "after", work, configure) as (_, key):
                wait_capabilities(state, True)
                published = management(state, "/api/v1/scenario-workflow-releases", "POST",
                                       {"spec": spec, "bundle_sha256": digest[1]})
                require(published["revision"] == 1, "enterprise release did not freeze the requested revision")
                result = management(state, f"/api/v1/scenarios/{spec['id']}/nodes/pilot/deployment", "PUT",
                                    {"revision": 1, "sha256": digest[1], "expected_version": 0})
                require(result["version"] == 1 and not result["applied"], "assignment was treated as a node load")
                for _ in range(100):
                    items = management(state, f"/api/v1/scenario-deployments?scenario_id={spec['id']}")["items"]
                    if len(items) == 1 and items[0].get("applied_sha256") == digest[1] and items[0]["applied"]:
                        break
                    time.sleep(0.2)
                else:
                    raise AssertionError("enterprise node did not acknowledge the verified bundle")
                tested[name] = check_matrix(key, scenario=f"{spec['id']}@1", enterprise=True)
                if source.get("rolling"):
                    with contextlib.closing(Client(key)) as client:
                        status, _, body = client.request(EXPORT)
                        require(status == 200, "the rolling release did not serve a fresh HTTP session")
                        served = json.loads(body)["object"]
                        business = served["business"]
                        require(business["edition"] == 62 and served["revision"] == 83 and
                                served["deployment_generation"] == 1 and business["status"] == "reapproved",
                                "the clients did not reach the expected post-prefix revision")
                        rolling_result = {"day_offset": 20, "generation": served["deployment_generation"],
                                          "revision": served["revision"], "edition": business["edition"],
                                          "status": business["status"], "source_event": business["source_event"],
                                          "client_matrix": tested[name]}
    return tested, rolling_result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binaries", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--debug", action="store_true")
    args = parser.parse_args()
    binaries = args.binaries.resolve()
    results = {"build": subprocess.check_output([binaries / "sahara", "version"], text=True).strip(),
               "stage": "historical", "passed": []}
    try:
        historical()
        check_cleanup()
        results["passed"].append("historical")
        live(binaries, results)
        results["stage"] = "published_scenario"
        versioned_workflow(binaries)
        results["passed"].append("published_scenario")
        results["stage"] = "enterprise_scenarios"
        results["enterprise_client_matrix"], results["rolling_calendar"] = enterprise_workflow(binaries)
        results["passed"].append("enterprise_scenarios")
        results["stage"] = "inventory_rollout"
        results["inventory_rollout"] = check_inventory_wire(binaries, management, wait_capabilities)
        results["passed"].append("inventory_rollout")
        results["stage"] = "complete"
    except Exception as exc:
        if args.debug:
            raise
        if results["stage"] == "healthy" and isinstance(exc, json.JSONDecodeError):
            # Only report known local call sites, never source text or exception data.
            sources = (
                "ci.py", "compare.py", "compat.py", "report.py", "case_wire.py", "inventory_wire.py",
            )
            local_names = {Path(__file__).with_name(name): name for name in sources}
            locations = []
            tb = exc.__traceback__
            while tb is not None:
                name = local_names.get(Path(tb.tb_frame.f_code.co_filename))
                line = tb.tb_lineno or 0
                if name and 0 < line <= 999999:
                    locations.append(f"{name}:{line}")
                tb = tb.tb_next
            if locations:
                print("Healthy JSONDecodeError at " + " -> ".join(locations[-2:]), file=sys.stderr)
        raise SystemExit(f"{results['build']} failed at {results['stage']} ({type(exc).__name__})") from None
    finally:
        args.output.write_text(json.dumps(results, indent=2) + "\n")


if __name__ == "__main__":
    main()
