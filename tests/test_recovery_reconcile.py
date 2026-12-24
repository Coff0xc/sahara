import json
import sqlite3
import subprocess
import sys
from pathlib import Path

CHECK = Path(__file__).resolve().parents[1] / "eval" / "recovery" / "reconcile.py"
IDS = [f"d1e7281a-d4d5-4c2a-92f6-{n:012d}" for n in range(1, 6)]


def receipts(path, *, pending=()):
    document = {
        "version": 1,
        "scope": "lab",
        "pending_sources": list(pending),
        "receipts": [
            {"event_id": event, "state": state}
            for event, state in zip(
                IDS[:4], ("checkpointed", "queued", "acknowledged", "refused"), strict=True
            )
        ],
    }
    path.write_text(json.dumps(document), encoding="utf-8")
    return document


def center(path, ids):
    with sqlite3.connect(path) as database:
        database.execute("PRAGMA user_version=20")
        database.execute("CREATE TABLE events (id TEXT)")
        database.executemany("INSERT INTO events (id) VALUES (?)", [(event,) for event in ids])


def check(ledger, snapshot=None):
    args = [sys.executable, str(CHECK), "--receipts", str(ledger)]
    if snapshot is not None:
        args.extend(["--snapshot", str(snapshot)])
    return subprocess.run(  # noqa: S603 - fixed offline verifier and generated local files.
        args, capture_output=True, check=False, text=True, timeout=15
    )


def test_verified_snapshot_reconciles_only_registered_ids(tmp_path):
    ledger, snapshot = tmp_path / "ledger.json", tmp_path / "control.db"
    receipts(ledger)
    center(snapshot, [*IDS[:3], IDS[4]])
    prior = snapshot.read_bytes()
    result = check(ledger, snapshot)
    assert result.returncode == 0, result.stderr
    report = json.loads(result.stdout)
    assert report["status"] == "verified"
    assert report["snapshot_schema"] == 20
    assert report["counts"]["refused"] == {"expected": 1, "present": 0, "missing": 1, "unknown": 0}
    assert report["anomalies"] == []
    assert snapshot.read_bytes() == prior


def test_disagreed_receipts_fail_with_bounded_evidence(tmp_path):
    ledger, snapshot = tmp_path / "ledger.json", tmp_path / "control.db"
    receipts(ledger)
    center(snapshot, [IDS[0], IDS[0], IDS[3]])
    result = check(ledger, snapshot)
    assert result.returncode == 1, result.stderr
    report = json.loads(result.stdout)
    assert report["status"] == "failed"
    assert report["violations"] == [
        "acknowledged_event_missing", "duplicate_snapshot_id",
        "durable_event_missing", "refused_event_present",
    ]
    assert {item["event_id"] for item in report["anomalies"]} == set(IDS[:4])


def test_missing_snapshot_and_external_sources_stay_pending(tmp_path):
    ledger, snapshot = tmp_path / "ledger.json", tmp_path / "control.db"
    receipts(ledger, pending=("siem_receiver",))
    result = check(ledger, snapshot)
    assert result.returncode == 2
    report = json.loads(result.stdout)
    assert report["status"] == "pending"
    assert report["counts"]["queued"]["unknown"] == 1
    assert set(report["pending_sources"]) == {"center_snapshot", "siem_receiver"}

    center(snapshot, IDS[:3])
    result = check(ledger, snapshot)
    assert result.returncode == 2
    report = json.loads(result.stdout)
    assert report["status"] == "pending"
    assert report["counts"]["queued"]["present"] == 1
    assert report["pending_sources"] == ["siem_receiver"]


def test_duplicate_receipts_and_raw_wal_are_invalid(tmp_path):
    ledger, snapshot = tmp_path / "ledger.json", tmp_path / "control.db"
    document = receipts(ledger)
    document["receipts"].append(document["receipts"][0])
    ledger.write_text(json.dumps(document), encoding="utf-8")
    result = check(ledger)
    assert result.returncode == 2
    assert "duplicate event ID" in result.stderr

    receipts(ledger)
    center(snapshot, IDS[:3])
    snapshot.with_name(snapshot.name + "-wal").touch()
    alias = tmp_path / "alias.db"
    try:
        alias.symlink_to(snapshot)
    except OSError:
        alias = snapshot
    result = check(ledger, alias)
    assert result.returncode == 2
    assert "standalone backup" in result.stderr
