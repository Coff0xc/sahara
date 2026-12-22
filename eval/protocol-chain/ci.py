"""Check historical reports and replay read-only traffic on a synthetic loopback pilot."""

import argparse
import contextlib
import json
import sqlite3
import subprocess
import sys
import tempfile
import time
import urllib.request
from pathlib import Path

from compare import Client, EXPORT, deployment, stop_deployment, trial
from compat import check_matrix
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


def management(state, path, method="GET"):
    token = next(
        line.split("=", 1)[1]
        for line in (state / "control/.env").read_text().splitlines()
        if line.startswith("TRAP_ADMIN_TOKEN=")
    )
    request = urllib.request.Request(
        "http://127.0.0.1:19000" + path, method=method,
        headers={"Authorization": f"Bearer {token}"},
    )
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    with opener.open(request, timeout=5) as response:
        return json.load(response)


def wait_capabilities(state, mcp):
    for _ in range(80):
        nodes = management(state, "/api/v1/overview")["runtime_status"]["nodes"]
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


def modify(state, *, mcp=True, sample=100):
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


def live(binaries, results):
    with tempfile.TemporaryDirectory(prefix="sahara-chain-ci-") as scratch:
        base = Path(scratch)
        for mode in ("healthy", "no_mcp", "sample_20", "sample_0"):
            results["stage"] = mode
            work = base / mode
            work.mkdir()
            state = work / "after"
            with deployment(binaries, "after", work, lambda state: modify(
                state, mcp=mode != "no_mcp", sample={"sample_20": 20, "sample_0": 0}.get(mode, 100),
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
                    counts = management(state, "/api/v1/overview")["workflow_summary"]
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
            results["passed"].append(mode)
            if mode == "no_mcp":
                results["stage"] = "mcp_restored"
                with deployment(binaries, "after", work, modify, initialize=False) as (db, key):
                    wait_capabilities(state, True)
                    recovered = trial(db, key, "script", None, "http", "after", 1)
                    require(recovered["handoffs"] == ["ssh", "mcp"], "restored service did not complete a new chain")
                results["passed"].append("mcp_restored")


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
        results["stage"] = "complete"
    except Exception as exc:
        if args.debug:
            raise
        raise SystemExit(f"{results['build']} failed at {results['stage']} ({type(exc).__name__})") from None
    finally:
        args.output.write_text(json.dumps(results, indent=2) + "\n")


if __name__ == "__main__":
    main()
