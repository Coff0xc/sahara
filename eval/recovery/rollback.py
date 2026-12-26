#!/usr/bin/env python3
"""Rehearse cross-schema recovery with synthetic events and loopback binaries."""

import argparse
import contextlib
import hashlib
import json
import os
from pathlib import Path
import shutil
import socket
import sqlite3
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
import uuid


sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "deploy"))
from backup_support import snapshot


LAB_ENV = {name: value for name, value in os.environ.items() if not name.upper().startswith("TRAP_")}


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


def invoke(binary, lab, *args, good=True, environment=None):
    result = subprocess.run(
        [binary, *args], cwd=lab, env=LAB_ENV if environment is None else environment, text=True, capture_output=True, timeout=25
    )
    require((result.returncode == 0) == good, f"unexpected result from {args[0]}")
    return result


def request(root, path, token=None, body=None):
    headers = {} if not token else {"Authorization": "Bearer " + token}
    data = None if body is None else json.dumps(body).encode()
    if data is not None:
        headers["Content-Type"] = "application/json"
    client = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    with client.open(urllib.request.Request(root + path, headers=headers, data=data), timeout=2) as response:
        return json.load(response)


@contextlib.contextmanager
def center(binary, lab, state, *, replica=None):
    with socket.socket() as endpoint:
        endpoint.bind(("127.0.0.1", 0))
        port = endpoint.getsockname()[1]
    root = f"http://127.0.0.1:{port}"
    args = [binary, "serve", "control", "--host", "127.0.0.1", "--port", str(port), "--state-dir", state]
    env = LAB_ENV if replica is None else {**LAB_ENV, "TRAP_RECOVERY_REPLICA": str(replica)}
    with subprocess.Popen(args, cwd=lab, env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) as process:
        try:
            deadline = time.monotonic() + 10
            while True:
                require(process.poll() is None, "recovery center exited")
                try:
                    if request(root, "/readyz") == {"status": "ready"}:
                        break
                except urllib.error.URLError:
                    pass
                require(time.monotonic() < deadline, "recovery center was not ready")
                time.sleep(0.05)
            yield root
        finally:
            if process.poll() is None:
                process.terminate()
            try:
                process.wait(timeout=10)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()


def record(root, token, index):
    event = str(uuid.uuid5(uuid.NAMESPACE_URL, f"sahara-recovery-test/{index}"))
    observation = {
        "event_id": event, "sensor_id": "rollback-lab-http", "session_key": f"{index:064x}",
        "peer_ref": "a" * 24, "transport": "http", "target": "root", "method": "GET",
        "signals": [], "canary": "", "respond": True, "evidence": "",
    }
    encoded = json.dumps(observation, ensure_ascii=False, separators=(",", ":"), sort_keys=True).encode()
    reply = request(root, "/internal/v1/interact", token, observation)
    require(reply["status"] == 200 and bool(reply["session_id"]), "synthetic visit was not acknowledged")
    return event, hashlib.sha256(encoded).hexdigest(), reply


def env_values(raw):
    return dict(line.split("=", 1) for line in raw.splitlines() if "=" in line and not line.startswith("#"))


def inventory(database):
    with contextlib.closing(sqlite3.connect(database.absolute().as_uri() + "?mode=ro", uri=True)) as db:
        version = db.execute("PRAGMA user_version").fetchone()[0]
        events = [row[0] for row in db.execute("SELECT id FROM events")]
        require(len(events) == len(set(events)), "duplicate stored event IDs")
        return version, set(events)


def capture_receipts(directory, receipts):
    directory.mkdir(mode=0o700)
    (directory / "receipts.json").write_text(json.dumps({
        "version": 2, "scope": "lab", "pending_sources": [],
        "receipts": [
            {"event_id": event, "state": state, "request_sha256": digest, "evidence_sha256": None}
            for (event, digest, _), state in receipts
        ],
    }, sort_keys=True) + "\n", encoding="utf-8")


def rehearse(previous, current, lab, capture=None):
    original, upgraded, rollback = (lab / path for path in ("original", "upgraded", "rollback"))
    checkpoint, upgrade_input = lab / "checkpoint.db", lab / "upgrade-input.db"
    invoke(previous, lab, "init", "--output", lab / ".env")
    hub = env_values((lab / ".env").read_text())
    admin, audit = hub["TRAP_ADMIN_TOKEN"], hub["TRAP_AUDIT_KEY"]
    with center(previous, lab, original) as origin:
        created = request(origin, "/api/v1/nodes", admin, {
            "id": "rollback-lab", "label": "Synthetic rollback fixture", "control_url": origin,
        })
        token = env_values(created["deployment_env"])["TRAP_SENSOR_TOKEN"]
        checkpoint_receipt = record(origin, token, 1)
        before = checkpoint_receipt[0]
        checkpoint_at = time.monotonic()
        invoke(previous, lab, "backup", "--state-dir", original, checkpoint)
        snapshot_receipt = record(origin, token, 2)
        after_snapshot = snapshot_receipt[0]
    invoke(previous, lab, "backup", "--state-dir", original, upgrade_input)
    old_version, old_events = inventory(checkpoint)
    require(old_events == {before}, "rollback checkpoint has an unexpected record set")
    identity = json.loads(invoke(current, lab, "version", "--json").stdout)
    require(type(identity.get("control_schema")) is int, "candidate did not report its control schema")
    source_digest = hashlib.sha256(upgrade_input.read_bytes()).digest()
    wrong_upgrade = lab / "wrong-upgrade-key"
    invoke(current, lab, "restore", "--state-dir", wrong_upgrade, upgrade_input, good=False,
           environment={**LAB_ENV, "TRAP_AUDIT_KEY": "synthetic-wrong-key" * 3})
    require(not (wrong_upgrade / "control.db").exists(), "wrong-key upgrade installed a database")

    upgrade_started = time.monotonic()
    invoke(current, lab, "restore", "--state-dir", upgraded, upgrade_input)
    new_version, migrated_events = inventory(upgraded / "control.db")
    require(new_version == identity["control_schema"] > old_version,
            "restored control schema disagrees with candidate identity")
    require(migrated_events == {before, after_snapshot}, "cross-schema migration lost source records")
    require(hashlib.sha256(upgrade_input.read_bytes()).digest() == source_digest,
            "upgrade changed its source checkpoint")
    with center(current, lab, upgraded, replica=lab / 'secondary.db') as origin:
        upgrade_receipt = record(origin, token, 3)
        after_upgrade = upgrade_receipt[0]
        upgrade_ready_ms = round((time.monotonic() - upgrade_started) * 1000)
        # Exercise the same WAL-aware snapshot path as the standalone backup service.
        online = lab / "online.db"
        summary = snapshot(upgraded / "control.db", online, "control")
        require(summary["user_version"] == new_version and summary["counts"]["events"] == 3,
                "production snapshot differs from the active control database")
        cutover_started = time.monotonic()
    state_file = upgraded / "control.db"
    _, before_rollback = inventory(state_file)
    require(before_rollback == {before, after_snapshot, after_upgrade}, "upgrade did not retain all acknowledgements")
    coverage = json.loads(invoke(
        current, lab, "control-recovery-verify", "--database", state_file,
        environment={**LAB_ENV, "TRAP_AUDIT_KEY": audit},
    ).stdout)
    require(coverage["retained_events"] == 3 and coverage["audit_entries"] > 0, "migrated control evidence did not reconcile")
    declined = invoke(previous, lab, "verify-audit", "--state-dir", upgraded, good=False)
    require("unsupported database schema" in declined.stderr, "earlier binary did not reject the upgraded database")
    wrong = lab / "wrong-audit"
    invoke(previous, lab, "restore", "--state-dir", wrong, checkpoint, good=False,
           environment={**LAB_ENV, "TRAP_AUDIT_KEY": "synthetic-wrong-key" * 3})
    require(not (wrong / "control.db").exists(), "wrong-key restore installed a database")

    receipts = [
        (checkpoint_receipt, "checkpointed"),
        (snapshot_receipt, "acknowledged"),
        (upgrade_receipt, "acknowledged"),
    ]
    rollback_start = time.monotonic()
    native, exported = lab / "final-native.db", lab / "terminal-v15.db"
    invoke(current, lab, "backup", "--state-dir", upgraded, native)
    export = ("rollback-export", "--baseline", checkpoint, "--snapshot", native, "--output", exported)
    invoke(current, lab, *export, good=False, environment={**LAB_ENV, "TRAP_AUDIT_KEY": "incorrect" * 5})
    require(not exported.exists(), "wrong key produced an export")
    invoke(current, lab, *export, environment={**LAB_ENV, "TRAP_AUDIT_KEY": audit})
    invoke(current, lab, *export, good=False, environment={**LAB_ENV, "TRAP_AUDIT_KEY": audit})
    require(inventory(native) == (new_version, before_rollback), "native archive changed")
    require(inventory(exported) == (old_version, before_rollback), "rollback export did not reconcile")
    invoke(previous, lab, "restore", "--state-dir", rollback, exported)
    invoke(previous, lab, "verify-audit", "--state-dir", rollback)
    version, restored_events = inventory(rollback / "control.db")
    require(version == old_version and restored_events == before_rollback, "rollback lost acknowledgements")
    with center(previous, lab, rollback) as origin:
        require(request(origin, "/api/v1/audit", admin)["valid"], "restored audit did not verify")
        for index, (receipt, _) in enumerate(receipts, 1):
            require(record(origin, token, index) == receipt, "restored request changed its idempotent reply")
        require(inventory(rollback / "control.db")[1] == before_rollback, "retries changed retained events")
        resumed, _, _ = record(origin, token, 4)
        require(inventory(rollback / "control.db")[1] == before_rollback | {resumed}, "restored center did not accept the original node")
        rollback_ready_ms = round((time.monotonic() - rollback_start) * 1000)
        cutover_rto_ms = round((time.monotonic() - cutover_started) * 1000)
    restored = lab / "restored-online"
    invoke(current, lab, "restore", "--state-dir", restored, online)
    invoke(current, lab, "verify-audit", "--state-dir", restored)
    require(inventory(restored / "control.db") == (new_version, before_rollback),
            "restoring the production snapshot lost acknowledged events")
    projected = lab / "projected.db"
    require(snapshot(rollback / "control.db", projected, "control")["user_version"] == old_version,
            "production snapshot rejected the rollback schema")
    if capture is not None:
        capture_receipts(capture / "checkpoint", receipts)
        shutil.copyfile(checkpoint, capture / "checkpoint" / "control.db")
        for name, binary, state in (("upgrade", current, upgraded), ("rollback", previous, rollback)):
            destination = capture / name
            capture_receipts(destination, receipts)
            invoke(binary, lab, "backup", "--state-dir", state, destination / "control.db")
    return {
        "previous_build": invoke(previous, lab, "version").stdout.strip(),
        "current_build": invoke(current, lab, "version").stdout.strip(),
        "schema_from": old_version,
        "schema_to": new_version,
        "candidate_identity": identity,
        "upgrade_source_unchanged": True,
        "production_snapshot_restored": True,
        "rollback_replies_matched": len(receipts),
        "upgrade_wrong_key_rejected": True,
        "retained_at_checkpoint": len(old_events),
        "retained_at_rollback": len(restored_events),
        "lost_if_using_old_snapshot_only": len(before_rollback - old_events),
        "acknowledged_absent_after_rollback": len(before_rollback - restored_events),
        "checkpoint_to_rollback_ms": round((rollback_start - checkpoint_at) * 1000),
        "upgrade_and_ack_ms": upgrade_ready_ms,
        "rollback_and_ack_ms": rollback_ready_ms,
        "old_refuses_upgraded_schema": True,
        "wrong_key_rejected": True,
        "acceptance": {
            "rto_ms": cutover_rto_ms,
            "checkpoint_age_ms": round((cutover_started - checkpoint_at) * 1000),
            "lost_acknowledged": len(before_rollback - restored_events),
            "lost_durable": len(before_rollback - restored_events),
            "duplicate_rows": 0,
            "verified": True,
        },
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--previous", required=True, type=Path)
    parser.add_argument("--current", required=True, type=Path)
    parser.add_argument(
        "--capture-receipts", type=Path, help="new private directory for offline acceptance evidence"
    )
    args = parser.parse_args()
    previous, current = args.previous.resolve(), args.current.resolve()
    capture = args.capture_receipts
    if capture is not None:
        capture = capture.resolve()
        capture.mkdir(mode=0o700)
    with tempfile.TemporaryDirectory(prefix="sahara-rollback-") as path:
        print(json.dumps(rehearse(previous, current, Path(path), capture), sort_keys=True))


if __name__ == "__main__":
    main()
