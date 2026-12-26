import hashlib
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


def check(ledger, snapshot=None, *, require_content=False):
    args = [sys.executable, str(CHECK), "--receipts", str(ledger)]
    if require_content:
        args.append("--require-content")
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
        "acknowledged_event_missing",
        "duplicate_snapshot_id",
        "durable_event_missing",
        "refused_event_present",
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


def content_fixture(ledger, snapshot):
    document = receipts(ledger)
    document["version"] = 2
    for index, row in enumerate(document["receipts"][:3]):
        row["request_sha256"] = hashlib.sha256(row["event_id"].encode()).hexdigest()
        row["evidence_sha256"] = (
            hashlib.sha256(f"envelope-{index}".encode()).hexdigest() if index else None
        )
    ledger.write_text(json.dumps(document), encoding="utf-8")
    center(snapshot, IDS[:3])
    with sqlite3.connect(snapshot) as db:
        db.execute("CREATE TABLE requests (event_id TEXT, fingerprint TEXT)")
        db.execute("CREATE TABLE event_evidence (event_id TEXT, sealed TEXT)")
        for index, row in enumerate(document["receipts"][:3]):
            db.execute("INSERT INTO requests VALUES (:event_id, :request_sha256)", row)
            if index:
                db.execute(
                    "INSERT INTO event_evidence VALUES (?, ?)", (IDS[index], f"envelope-{index}")
                )
    return document


def test_content_ledger_detects_changes_with_unchanged_inventory(tmp_path):
    ledger, snapshot = tmp_path / "ledger.json", tmp_path / "control.db"
    document = content_fixture(ledger, snapshot)
    prior = snapshot.read_bytes()
    result = check(ledger, snapshot, require_content=True)
    assert result.returncode == 0, result.stderr
    assert json.loads(result.stdout)["verification"] == "content"
    assert snapshot.read_bytes() == prior

    with sqlite3.connect(snapshot) as db:
        db.execute("UPDATE requests SET fingerprint=? WHERE event_id=?", ("0" * 64, IDS[1]))
        db.execute("DELETE FROM event_evidence WHERE event_id=?", (IDS[1],))
        db.execute("UPDATE event_evidence SET sealed='replacement' WHERE event_id=?", (IDS[2],))
        db.execute("INSERT INTO event_evidence VALUES (?, 'extra')", (IDS[0],))
        db.execute("INSERT INTO requests VALUES (?, 'orphan')", (IDS[3],))
    result = check(ledger, snapshot)
    assert result.returncode == 1, result.stderr
    report = json.loads(result.stdout)
    assert report["counts"]["acknowledged"]["present"] == 1
    assert report["violation_counts"] == {
        "request_fingerprint_mismatch": 1,
        "unexpected_evidence": 1,
        "missing_evidence": 1,
        "evidence_digest_mismatch": 1,
        "refused_content_present": 1,
    }
    assert "replacement" not in result.stdout
    assert document["receipts"][1]["request_sha256"] not in result.stdout


def test_content_ledger_requires_exactly_one_request_and_expected_envelope(tmp_path):
    ledger, snapshot = tmp_path / "ledger.json", tmp_path / "control.db"
    content_fixture(ledger, snapshot)
    with sqlite3.connect(snapshot) as db:
        db.execute("DELETE FROM requests WHERE event_id=?", (IDS[0],))
        db.execute("INSERT INTO requests SELECT * FROM requests WHERE event_id=?", (IDS[2],))
        db.execute(
            "INSERT INTO event_evidence SELECT * FROM event_evidence WHERE event_id=?", (IDS[1],)
        )
    result = check(ledger, snapshot)
    assert result.returncode == 1, result.stderr
    assert json.loads(result.stdout)["violation_counts"] == {
        "request_fingerprint_mismatch": 2,
        "evidence_digest_mismatch": 1,
    }


def test_content_gate_rejects_downgrades_and_incomplete_receipts(tmp_path):
    ledger, snapshot = tmp_path / "ledger.json", tmp_path / "control.db"
    document = content_fixture(ledger, snapshot)
    row = document["receipts"][1]
    for field, invalid in (
        ("request_sha256", None),
        ("request_sha256", "A" * 64),
        ("evidence_sha256", "bad"),
        ("evidence_sha256", 42),
    ):
        previous, row[field] = row[field], invalid
        ledger.write_text(json.dumps(document), encoding="utf-8")
        assert check(ledger, snapshot).returncode == 2
        row[field] = previous
    del row["evidence_sha256"]
    ledger.write_text(json.dumps(document), encoding="utf-8")
    assert check(ledger, snapshot).returncode == 2
    receipts(ledger)
    assert check(ledger, snapshot, require_content=True).returncode == 2
    assert json.loads(check(ledger, snapshot).stdout)["verification"] == "ids_only"
