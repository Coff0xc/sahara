"""Synthetic offline contract tests only. No output is usable as a field result."""

import hashlib
import json
import runpy
import shutil
import sqlite3
import subprocess
import sys
from pathlib import Path
from uuid import UUID

import pytest
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from cryptography.hazmat.primitives.serialization import Encoding, PublicFormat

CHECK = Path(__file__).resolve().parents[1] / "eval" / "recovery" / "site.py"
IDENTITY = {"site": "unittest", "commit": "c" * 40, "binary_sha256": "b" * 64}
EXHIBITS = {
    "independent_storage": ("topology.log", "volume-loss.log"),
    "power_loss": ("power-controller.log", "filesystem.log"),
    "production_wan": ("wan.log", "reconnect.log"),
}
START = 1_700_000_000_000
FAULT = START + 65_000
RESTORE = FAULT + 60_000


def write(path, obj):
    path.write_text(json.dumps(obj), encoding="utf-8")


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def run(root, *trust):
    outcome = subprocess.run(  # noqa: S603 - fixed offline script and test fixtures.
        [
            sys.executable,
            str(CHECK),
            "--root",
            str(root),
            "--site",
            IDENTITY["site"],
            "--commit",
            IDENTITY["commit"],
            "--binary-sha256",
            IDENTITY["binary_sha256"],
            *map(str, trust),
        ],
        check=False,
        text=True,
        capture_output=True,
        timeout=90,
    )
    report = json.loads(outcome.stdout)
    assert outcome.returncode == {"verified": 0, "failed": 1, "pending": 2}[report["status"]]
    assert not outcome.stderr
    for excluded in ("private-test-data", "10.1.1.2", "raw-payload", "secret-evidence"):
        assert excluded not in outcome.stdout
    return report


@pytest.fixture(scope="module")
def baseline(tmp_path_factory):
    path = tmp_path_factory.mktemp("site-seed") / "control.db"
    # A minimal, synthetic set of the schema-23 relations the verifier reads.
    with sqlite3.connect(path) as db:
        db.executescript("""
            PRAGMA user_version=23;
            CREATE TABLE sessions (id TEXT PRIMARY KEY);
            CREATE TABLE events (id TEXT PRIMARY KEY,session_id TEXT REFERENCES sessions(id));
            CREATE TABLE audit (id INTEGER PRIMARY KEY);
            CREATE TABLE requests (
                event_id TEXT PRIMARY KEY REFERENCES events(id), fingerprint TEXT
            );
            CREATE TABLE nodes (id TEXT PRIMARY KEY);
            CREATE TABLE event_evidence (
                event_id TEXT PRIMARY KEY REFERENCES events(id),
                node_id TEXT REFERENCES nodes(id),sealed TEXT
            );
            CREATE TABLE ssh_connections (id);
            CREATE TABLE ssh_lifecycle (id);
            CREATE TABLE agent_events (id);
            CREATE TABLE workflow_handoffs (origin_event,redeemed_event);
            CREATE TABLE node_evidence_key_history (node_id);
            CREATE TABLE recovery_pair (id);
            CREATE TABLE siem_stream (id);
            CREATE TABLE siem_offsets (sequence);
            CREATE TABLE workflow_revision (id);
            CREATE TABLE workflow_handoff_revocations (origin_event);
            CREATE TABLE credential_links (event_id);
            CREATE TABLE investigation_cases (id);
            CREATE TABLE investigation_case_advisory_reviews (id);
            CREATE TABLE investigation_case_assignments (case_id);
            CREATE TABLE investigation_case_assignment_history (case_id);
            CREATE TABLE evidence_access_requests (id);
            INSERT INTO audit VALUES(1);
            INSERT INTO nodes VALUES('node');
            WITH RECURSIVE s(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM s WHERE i<100000)
            INSERT INTO sessions SELECT printf('seed-%06d',i) FROM s;
            INSERT INTO events SELECT id,id FROM sessions;
            INSERT INTO event_evidence SELECT id,'node','secret-evidence' FROM sessions;
            INSERT INTO requests SELECT id,printf('%064d',rowid) FROM sessions;
        """)
    db.close()
    output = subprocess.run(  # noqa: S603 - fixed verifier and synthetic snapshot.
        [sys.executable, str(CHECK), "--seed-snapshot", str(path)],
        capture_output=True,
        text=True,
        check=True,
        timeout=60,
    )
    return path, json.loads(output.stdout)["seed_inventory_sha256"]


def case(folder, baseline):
    folder.mkdir(parents=True)
    kind = folder.name
    offset = 100_000 * (list(EXHIBITS).index(kind) + 1)
    run_id = str(UUID(int=offset))
    facts = {"scope": "site", "run_id": run_id}
    failure = {
        "independent_storage": {
            "source": "physical_volume_loss",
            "disjoint_block_devices_verified": True,
            "restored_from_replica": True,
            "primary_device": "disk-a",
            "replica_device": "disk-b",
            "primary_domain": "a",
            "replica_domain": "b",
        },
        "power_loss": {
            "source": "external_power_controller",
            "power_removed": True,
            "boot_before": str(UUID(int=3)),
            "boot_after": str(UUID(int=4)),
            "filesystem_checked": True,
        },
        "production_wan": {
            "source": "production_wan",
            "real_path_verified": True,
            "origin_site": IDENTITY["site"],
            "remote_site": "south",
            "origin_ip": "10.1.1.2",
            "remote_ip": "10.3.1.2",
            "rtt_p95_us": 5000,
            "loss_ppm": 10,
            "reconnects": 1,
            "retries": 1,
            "rate_limited": 0,
        },
    }[kind]
    write(
        folder / "fault.json",
        {
            **facts,
            **failure,
            "observed_loss_ms": FAULT,
            "observed_recovery_ms": RESTORE,
        },
    )
    ids = [str(UUID(int=offset + i + 1)) for i in range(26_501)]
    burst = [
        [event, START + i * 1000 // 175, START + i * 1000 // 175 + 500]
        for i, event in enumerate(ids[:10_500])
    ]
    write(
        folder / "traffic.json",
        {
            **facts,
            "seed_sessions": 100_000,
            "workers": 24,
            "management_read_errors": 0,
            "valid_reads": {
                name: {"metrics": 80, "overview": 60, "workflow": 30}
                for name in ("steady", "burst", "after")
            },
            "steady_start_ms": START - 65_000,
            "after_start_ms": RESTORE + 200,
            "steady": [
                [event, START - 65_000 + i * 20, START - 64_990 + i * 20]
                for i, event in enumerate(ids[10_500:13_500])
            ],
            "after": [
                [event, RESTORE + 200 + i * 20, RESTORE + 210 + i * 20]
                for i, event in enumerate(ids[13_500:16_500])
            ],
            "queue_remaining": 0,
            "burst": burst,
            "live": [[ids[16_500], RESTORE + 5, RESTORE + 10]],
            "queued": [
                [event, FAULT + i * 6, RESTORE + i // 110] for i, event in enumerate(ids[-10_000:])
            ],
        },
    )

    digest = hashlib.sha256(b"secret-evidence").hexdigest()
    receipts = [
        {
            "event_id": event,
            "state": "queued" if index >= 16_501 else "acknowledged",
            "request_sha256": hashlib.sha256(event.encode()).hexdigest(),
            "evidence_sha256": digest,
        }
        for index, event in enumerate(ids)
    ]
    write(
        folder / "receipts.json",
        {
            "version": 2,
            "scope": "site",
            "pending_sources": [],
            "receipts": receipts,
        },
    )
    seed, seed_digest = baseline
    shutil.copyfile(seed, folder / "control.db")
    with sqlite3.connect(folder / "control.db") as db:
        db.executemany("INSERT INTO sessions VALUES (:event_id)", receipts)
        db.executemany("INSERT INTO events VALUES (:event_id,:event_id)", receipts)
        db.executemany("INSERT INTO requests VALUES (:event_id, :request_sha256)", receipts)
        db.executemany(
            "INSERT INTO event_evidence VALUES (:event_id,'node','secret-evidence')", receipts
        )
    db.close()
    write(
        folder / "verification.json",
        {
            "audit_entries": 1,
            "audit_key_exercised": True,
            "schema": 23,
            "retained_events": 126_501,
            "encrypted_evidence": 126_501,
            "ssh_lifecycle_evidence": 0,
            "agent_evidence": 0,
            "verified_handoffs": 0,
            "handoffs_missing_retained_destination": 0,
            "unredeemed_handoffs": 0,
        },
    )
    for name in EXHIBITS[kind]:
        (folder / name).write_text("private-test-data " + name)
    manifest = {
        **facts,
        **IDENTITY,
        "version": 1,
        "schema": 23,
        "scenario": kind,
        "reviewer": "auditor",
        "operator": "collector",
        "field_observed": True,
        "failure_domains_reviewed": True,
        "clocks_synchronized": True,
        "independent_witness": True,
        "seed_inventory_sha256": seed_digest,
        "verification_exit_code": 0,
        "burst_start_ms": START,
        "fault_ms": FAULT,
        "restore_start_ms": RESTORE,
        "reconciled_ms": RESTORE + 100,
        "reviewed_ms": RESTORE + 61_000,
        "files": {p.name: sha(p) for p in folder.iterdir()},
    }
    write(folder / "manifest.json", manifest)
    return manifest


def pins(root):
    path = root.parent / "review.json"
    write(
        path,
        {**IDENTITY, "manifests": {p.parent.name: sha(p) for p in root.glob("*/manifest.json")}},
    )
    return path


def test_site_independent_review_and_no_leaked_payloads(tmp_path, baseline):
    root = tmp_path / "captures"
    report = run(root)
    assert report["status"] == "pending"
    assert set(report["checks"]) == set(EXHIBITS)
    for kind in EXHIBITS:
        case(root / kind, baseline)
    report = run(root, "--pins", pins(root))
    assert report["status"] == "verified", report
    for item in report["checks"].values():
        assert item["p99_ms"] == 500 and item["burst_count"] == 10_500
        assert item["rto_ms"] == 60_100 and item["active_recovery_ms"] == 100
    # Exercise missing trust with just one of the otherwise complete cases.
    (root / "independent_storage").rename(tmp_path / "old-storage")
    (root / "power_loss").rename(tmp_path / "old-power")
    report = run(root)
    assert report["checks"]["production_wan"]["status"] == "pending"
    (tmp_path / "old-power").rename(root / "power_loss")
    (root / "power_loss" / "filesystem.log").unlink()
    report = run(root, "--pins", pins(root))
    assert report["status"] == "pending"
    assert report["checks"]["power_loss"]["pending"] == ["filesystem.log"]
    (root / "production_wan" / "wan.log").write_text("raw-payload")
    assert run(root, "--pins", pins(root))["status"] == "failed"


@pytest.mark.parametrize(
    ("kind", "changes"),
    [
        ("independent_storage", {"replica_domain": "a"}),
        ("power_loss", {"boot_after": str(UUID(int=3))}),
        ("production_wan", {"remote_ip": "::ffff:127.0.0.1"}),
        ("production_wan", {"origin_site": "unrelated"}),
    ],
)
def test_site_rejects_simulated_or_shared_domain_evidence(tmp_path, kind, changes, baseline):
    root = tmp_path / "captures"
    folder = root / kind
    m = case(folder, baseline)
    fault = folder / "fault.json"
    write(fault, {**json.loads(fault.read_bytes()), **changes})
    m["files"]["fault.json"] = sha(fault)
    write(folder / "manifest.json", m)
    assert run(root, "--pins", pins(root))["status"] == "failed"


def test_site_signature_cannot_override_faults_or_candidate_identity(tmp_path, baseline):
    root = tmp_path / "captures"
    folder = root / "power_loss"
    m = case(folder, baseline)
    key = Ed25519PrivateKey.generate()
    public = tmp_path / "owner.pem"
    public.write_bytes(
        key.public_key().public_bytes(Encoding.PEM, PublicFormat.SubjectPublicKeyInfo)
    )

    def signed_check():
        write(folder / "manifest.json", m)
        (folder / "approval.sig").write_bytes(key.sign((folder / "manifest.json").read_bytes()))
        return run(root, "--review-key", public)["checks"]["power_loss"]

    assert signed_check()["status"] == "verified"
    (folder / "approval.sig").write_bytes(bytes(64))
    assert run(root, "--review-key", public)["status"] == "failed"
    for name, value in (
        ("commit", "a" * 40),
        ("site", "elsewhere"),
        ("binary_sha256", "e" * 64),
        ("scope", "lab"),
        ("operator", "auditor"),
        ("reviewed_ms", START),
        ("failure_domains_reviewed", False),
        ("verification_exit_code", 1),
        ("seed_inventory_sha256", "f" * 64),
    ):
        prior, m[name] = m[name], value
        assert signed_check()["status"] == "failed"
        m[name] = prior
    m["reviewed_ms"] = m["reconciled_ms"] = FAULT + 900_001
    assert signed_check()["status"] == "failed"


def test_site_rechecks_v2_content_and_tail_under_valid_pins(tmp_path, baseline):
    root = tmp_path / "captures"
    folder = root / "production_wan"
    m = case(folder, baseline)

    def check():
        for name in m["files"]:
            m["files"][name] = sha(folder / name)
        write(folder / "manifest.json", m)
        return run(root, "--pins", pins(root))["checks"][folder.name]

    ledger = folder / "receipts.json"
    original = json.loads(ledger.read_bytes())
    write(ledger, {**original, "scope": "lab"})
    assert check()["status"] == "failed"
    write(ledger, {**original, "pending_sources": ["audit_owner"]})
    assert check()["status"] == "pending"
    write(ledger, original)
    traffic = folder / "traffic.json"
    data = json.loads(traffic.read_bytes())
    for item in data["burst"][:106]:
        item[2] += 1
    write(traffic, data)
    assert check()["status"] == "failed"
    for item in data["burst"][:106]:
        item[2] -= 1
    write(traffic, data)
    original["receipts"][-1]["evidence_sha256"] = "0" * 64
    write(ledger, original)
    assert "evidence_digest_mismatch" in check()["violations"]


def test_field_template_and_no_sparse_workload(tmp_path, monkeypatch, baseline):
    monkeypatch.syspath_prepend(str(CHECK.parent))
    module = runpy.run_path(str(CHECK))
    template = module["template"]()
    assert template["pins"]["manifests"] == dict.fromkeys(EXHIBITS)
    folder = tmp_path / "production_wan"
    manifest = case(folder, baseline)
    data = json.loads((folder / "traffic.json").read_bytes())
    traffic = module["check_traffic"]
    assert traffic(data, manifest, None)["queued"] == 10_000
    for key in ("steady", "after", "queued", "burst", "live"):
        with pytest.raises(ValueError):
            traffic({**data, key: data[key][1:]}, manifest, None)
    data["valid_reads"]["burst"]["workflow"] = 0
    with pytest.raises(ValueError):
        traffic(data, manifest, None)
    with pytest.raises(ValueError):
        module["check_manifest"](
            {**manifest, "restore_start_ms": RESTORE - 1}, IDENTITY, folder.name
        )


def test_site_requires_a_matching_seed_and_complete_offline_verification(
    tmp_path, monkeypatch, baseline
):
    monkeypatch.syspath_prepend(str(CHECK.parent))
    module = runpy.run_path(str(CHECK))
    folder = tmp_path / "power_loss"
    case(folder, baseline)
    db_path = folder / "control.db"
    rows = json.loads((folder / "receipts.json").read_bytes())["receipts"]
    receipts = {row["event_id"]: row for row in rows}
    verify = json.loads((folder / "verification.json").read_bytes())
    module["check_verification"](verify)
    for altered in (
        {k: v for k, v in verify.items() if k != "agent_evidence"},
        {**verify, "ssh_lifecycle_evidence": False},
        {**verify, "verified_handoffs": -1},
        {**verify, "unrecognized": 1},
    ):
        with pytest.raises(ValueError):
            module["check_verification"](altered)
    with sqlite3.connect(db_path) as db:
        module["check_coverage"](db, verify)
        for name in ("ssh_lifecycle_evidence", "agent_evidence", "unredeemed_handoffs"):
            with pytest.raises(ValueError):
                module["check_coverage"](db, {**verify, name: 1})
        for statement in (
            "UPDATE events SET session_id='seed-000001' WHERE id='seed-000002'",
            "DELETE FROM requests WHERE event_id='seed-000001'",
            "INSERT INTO events VALUES('extra','seed-000001')",
        ):
            db.execute(statement)
            with pytest.raises(ValueError):
                module["seed_inventory"](db, receipts)
            db.rollback()
        # Same row counts and the same fresh confirmations, changed history.
        db.execute("UPDATE event_evidence SET sealed='altered' WHERE event_id='seed-000001'")
        assert module["seed_inventory"](db, receipts) != baseline[1]
        db.rollback()
        db.execute("UPDATE event_evidence SET node_id='absent' WHERE event_id='seed-000001'")
        with pytest.raises(ValueError):
            module["check_control"](db, 23)
        db.rollback()
        db.execute("DROP TABLE recovery_pair")
        with pytest.raises(ValueError):
            module["check_control"](db, 23)
    db.close()


def test_site_wan_interval_and_post_ack_fault_bounds(tmp_path, monkeypatch, baseline):
    monkeypatch.syspath_prepend(str(CHECK.parent))
    module = runpy.run_path(str(CHECK))
    folder = tmp_path / "production_wan"
    manifest = case(folder, baseline)
    data = json.loads((folder / "traffic.json").read_bytes())
    traffic = module["check_traffic"]
    # The live request may start before the first replay completes.
    for sample in data["queued"]:
        sample[2] += 7
    assert traffic(data, manifest, None)["queued"] == 10_000
    for ack in (data["queued"][0][2], data["queued"][-1][2]):
        data["live"][0][2] = ack
        with pytest.raises(ValueError):
            traffic(data, manifest, None)
    data["live"][0][2] = RESTORE + 10
    for sample in data["burst"]:
        sample[2] = sample[1]
    # A five-second gap since the planned end can still be too long after the last ACK.
    with pytest.raises(ValueError):
        traffic(data, manifest, None)
    data["burst"][-1][2] = FAULT - 5_000
    assert traffic(data, manifest, None)["queued"] == 10_000
    data["burst"][-1][2] = FAULT
    with pytest.raises(ValueError):
        traffic(data, manifest, None)
    with pytest.raises(ValueError):
        module["check_manifest"]({**manifest, "burst_start_ms": START - 1}, IDENTITY, folder.name)
