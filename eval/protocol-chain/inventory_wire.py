"""Verify reviewed graph rollout through real isolated protocol adapters."""
import contextlib
import json
import re
import subprocess
import tempfile
import time
from datetime import UTC, datetime, timedelta
from pathlib import Path
from zoneinfo import ZoneInfo

from case_wire import preview_pool_protocols, signed_case_replay, signed_isolation_effect
from compare import Client, deployment
from compat import DirectMCP, check_matrix, document, http_preview, require, ssh_preview


def reviewed_releases(binary, templates, work):
    now = datetime.now(UTC)
    offset = (13 - now.hour + 12) % 24 - 12
    zone = f"Etc/GMT{-offset:+}" if offset else "UTC"
    source = json.loads((templates / "enterprise-artifact-search.json").read_bytes())
    start = now.astimezone(ZoneInfo(zone)).date() - timedelta(days=20)
    source.update(time_zone=zone, start_date=start.isoformat(), rolling=True,
                  schedule_days=1, placement_until=(now + timedelta(days=4)).isoformat(),
                  business_days=["sun", "mon", "tue", "wed", "thu", "fri", "sat"])
    source_path, base = work / "calendar.json", work / "base.json"
    source_path.write_text(json.dumps(source))
    base.write_bytes(subprocess.check_output([binary, "scenario", "synthesize", "--input", source_path]))
    first, second = (templates / f"enterprise-inventory-r{revision}.json" for revision in (1, 2))
    service_restored = json.loads(second.read_bytes())
    first_graph = json.loads(first.read_bytes())
    service_restored["revision"] = 3
    service_restored["dependencies"] = first_graph["dependencies"]
    service_restored["roles"].append(first_graph["roles"][1])
    service_restored["assignments"].append(first_graph["assignments"][1])
    third = work / "snapshot-restored.json"
    third.write_text(json.dumps(service_restored))
    for revision, graph in enumerate((first, second, third), 2):
        arguments = ["--site", "northwind", "--spec", base, "--input", graph]
        preview = json.loads(subprocess.check_output([binary, "world", "preview", *arguments]))
        approved = preview["approval"]["sha256"]
        base = work / f"revision-{revision}.json"
        base.write_bytes(subprocess.check_output([binary, "world", "import", *arguments, "--approve-sha256", approved]))
        out = work / f"bundle-{revision}"
        subprocess.run([binary, "scenario", "generate", "--spec", base, "--output", out],
                       check=True, stdout=subprocess.DEVNULL)
        result = subprocess.check_output([binary, "scenario-verify", "--bundle", out / "bundle.json",
                                          "--gateway", out / "gateway.json"], text=True)
        bundle = re.search(r"bundle_sha256=([0-9a-f]{64})", result)
        require(bundle is not None, "inventory-driven bundle did not verify")
        yield revision, json.loads(base.read_bytes()), approved, bundle[1], out / "bundle.json"


def configure_bundle(state, bundle, signing_key):
    control = state / "control" / ".env"
    if "TRAP_CASE_SIGNING_KEY_FILE=" not in control.read_text():
        with control.open("a") as handle:
            handle.write(f"TRAP_CASE_SIGNING_KEY_FILE={signing_key}\n")
    prefix = ("TRAP_SCENARIO_BUNDLE=", "TRAP_SCENARIO_ROLE=")
    for service, role in (("sensor", "web"), ("terminal", "terminal")):
        env = state / service / ".env"
        entries = [line for line in env.read_text().splitlines() if not line.startswith(prefix)]
        entries.extend((f"TRAP_SCENARIO_BUNDLE={bundle}", f"TRAP_SCENARIO_ROLE={role}"))
        env.write_text("\n".join(entries) + "\n")


def check_revoked_mcp(reference):
    with contextlib.closing(DirectMCP()) as client:
        code, initialized = client.rpc("initialize", {
            "protocolVersion": "2025-11-25", "clientInfo": {"name": "inventory-regression", "version": "1"},
            "capabilities": {},
        })
        require(code == 200 and initialized["result"]["protocolVersion"] == "2025-11-25", "MCP initialization failed")
        client.rpc("notifications/initialized")
        code, receipt = client.rpc("tools/call", {"name": "read_review_receipt", "arguments": {"reference": reference}})
        require(code == 200 and receipt["result"]["isError"], "inactive inventory receipt was accepted")


def retained_workflow(management, state, version, inventory, expected_failure):
    index = management(state, f"/api/v1/workflow-timeline?version={version}")
    events = []
    for result in index["items"]:
        analysis = management(state, f"/api/v1/sessions/{result['session_id']}/analysis")
        events.extend(event for task in analysis["workflow_tasks"] for event in task["events"]
                      if event.get("scenario_version") == version)
    required = {"http", "ssh", "mcp"} if expected_failure is None else ({"http"} if expected_failure == "business_snapshot_unavailable" else {"http", "ssh"})
    backed = {event["protocol"] for event in events
              if event.get("business", {}).get("view", {}).get("inventory_sha256") == inventory}
    require(required <= backed, "retained workflow lacks the approved inventory on a required protocol")
    if expected_failure:
        require(any(event.get("failure") == expected_failure for event in events),
                "investigation did not preserve the inventory decision")
    return sorted(backed), events


def check_inventory_wire(binaries, management, wait_capabilities):
    templates = Path(__file__).resolve().parents[2] / "docs" / "scenarios"
    with tempfile.TemporaryDirectory(prefix="sahara-inventory-wire-") as directory:
        work = Path(directory)
        state = work / "after"
        private, public = work / "case.seed", work / "case.pub"
        subprocess.run([binaries / "sahara", "case-key", "--private", private, "--public", public], check=True)
        releases = list(reviewed_releases(binaries / "sahara", templates, work))
        retained = []
        reference = None
        for generation, (revision, spec, inventory, digest, bundle) in enumerate(releases, 1):
            with deployment(binaries, "after", work, lambda path: configure_bundle(path, bundle, private),
                            initialize=generation == 1) as (_, host_key):
                wait_capabilities(state, True)
                published = management(state, "/api/v1/scenario-workflow-releases", "POST",
                                       {"spec": spec, "bundle_sha256": digest})
                require(published["revision"] == revision, "wrong inventory release")
                path = f"/api/v1/scenarios/{spec['id']}/nodes/pilot/deployment"
                assigned = management(state, path, "PUT", {"revision": revision, "sha256": digest,
                                                            "expected_version": generation - 1})
                require(assigned["version"] == generation and not assigned["applied"], "rollout skipped the load handshake")
                for _ in range(100):
                    items = management(state, f"/api/v1/scenario-deployments?scenario_id={spec['id']}")["items"]
                    if len(items) == 1 and items[0].get("applied_sha256") == digest and items[0]["applied"]:
                        break
                    time.sleep(0.2)
                else:
                    raise AssertionError("inventory-driven release was not loaded")
                version = f"{spec['id']}@{revision}"
                failure = None
                with contextlib.closing(Client(host_key)) as client:
                    expected = "reapproved" if generation == 1 else "approved"
                    preview = http_preview(client, enterprise=True, expected_status=expected)
                    access = preview["object"]["business"]["inventory_access"]
                    require(preview["object"]["business"]["inventory_sha256"] == inventory and
                            access["preview_object"] and preview["object"]["business"]["edition"] == 62,
                            "HTTP did not serve the approved day-20 inventory")
                    if generation == 2:
                        failure = "business_snapshot_unavailable"
                        require(access["read_metadata"] and not access["snapshot_available"] and
                                preview["handoff_failure"] == failure and "handoff" not in preview,
                                "revoking the snapshot did not affect HTTP handoff")
                        denied = document(client.command("opsctl queue"), 3)
                        require(denied["error"] == failure, "direct SSH did not enforce snapshot availability")
                    else:
                        require(access["snapshot_available"], "loaded workflow lacks its approved SSH snapshot")

                        def invoke(command):
                            code, raw = client.command(command)
                            require(code in (0, 3), "SSH workflow failed")
                            return json.loads(raw)

                        opened = invoke(f"opsctl queue {preview['handoff']['reference']}")
                        if generation == 1:
                            require(access["review_receipt"], "first release lacks the reviewed receipt grant")
                            reference = ssh_preview(invoke, opened, preview["object"])
                            check_matrix(host_key, scenario=version, enterprise=True)
                        else:
                            require(not access["review_receipt"], "restoring the snapshot granted a receipt")
                            failure = "review_permission_unavailable"
                            ssh_preview(invoke, opened, preview["object"], expected_status=expected, handoff_failure=failure)
                            # Register an ordinary recheck and then one protected
                            # synthetic follow-up before reading their receipts.
                            for _ in range(2):
                                code, raw = client.command(f"opsctl list {opened['ticket']}")
                                require(code == 0 and json.loads(raw)["object"]["id"] == preview["object"]["id"],
                                        "post-review read did not complete on the retained SSH session")
                if generation > 1:
                    check_revoked_mcp(reference)
                summary, events = retained_workflow(management, state, version, inventory, failure)
                result = {"revision": revision, "inventory_sha256": inventory, "protocols_retained": summary,
                          "access": access, "expected_failure": failure, "prior_mcp_reference_rejected": generation > 1}
                if generation == 1:
                    result["pool_protocols"] = preview_pool_protocols(
                        binaries / "sahara", management, state, work, public, events)
                if generation == 2:
                    result["signed_history_replay"] = signed_case_replay(
                        binaries / "sahara", management, state, work, public, events)
                if generation == 3:
                    result["signed_isolation_effect"] = signed_isolation_effect(
                        binaries / "sahara", management, state, work, public, events)
                retained.append(result)
        return retained
