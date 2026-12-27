#!/usr/bin/env python3
"""Check approved, offline Sahara field evidence without accessing a site or its credentials."""

import argparse
import hashlib
import ipaddress
import json
import re
import sqlite3
import time
import uuid
from pathlib import Path

from reconcile import DIGEST, center_snapshot, read_receipts, reconcile, unique_object

EXHIBITS = {
    "independent_storage": ("topology.log", "volume-loss.log"),
    "power_loss": ("power-controller.log", "filesystem.log"),
    "production_wan": ("wan.log", "reconnect.log"),
}
COMMON = ("receipts.json", "control.db", "verification.json", "traffic.json", "fault.json")
ALIAS = re.compile(r"[a-z][a-z0-9_-]{0,47}")
COMMIT = re.compile(r"[0-9a-f]{40}")
INVALID = (OSError, ValueError, TypeError, KeyError, RecursionError, sqlite3.Error)
RATE = 175
SESSIONS = 100_000
MAX_POST_BURST_MS = 5_000
VERIFICATION_FIELDS = {
    "schema",
    "audit_entries",
    "audit_key_exercised",
    "retained_events",
    "encrypted_evidence",
    "ssh_lifecycle_evidence",
    "agent_evidence",
    "verified_handoffs",
    "handoffs_missing_retained_destination",
    "unredeemed_handoffs",
}
CONTROL_TABLES = {
    "events",
    "sessions",
    "requests",
    "event_evidence",
    "nodes",
    "audit",
    "ssh_lifecycle",
    "ssh_connections",
    "agent_events",
    "workflow_handoffs",
    "node_evidence_key_history",
    "recovery_pair",
    "siem_stream",
    "siem_offsets",
    "workflow_revision",
    "workflow_handoff_revocations",
    "credential_links",
    "investigation_cases",
    "investigation_case_advisory_reviews",
    "investigation_case_assignments",
    "investigation_case_assignment_history",
    "evidence_access_requests",
}


MANIFEST_FIELDS = """
version schema site commit binary_sha256 scenario scope run_id operator reviewer
field_observed failure_domains_reviewed independent_witness clocks_synchronized
burst_start_ms fault_ms restore_start_ms reconciled_ms reviewed_ms files
seed_inventory_sha256 verification_exit_code
""".split()
FAULT_FIELDS = {
    "independent_storage": (
        "disjoint_block_devices_verified restored_from_replica primary_device replica_device "
        "primary_domain replica_domain"
    ),
    "power_loss": "power_removed boot_before boot_after filesystem_checked",
    "production_wan": (
        "real_path_verified origin_site remote_site origin_ip remote_ip rtt_p95_us loss_ppm "
        "reconnects retries rate_limited"
    ),
}
TRAFFIC_FIELDS = """
scope run_id seed_sessions workers management_read_errors queue_remaining steady_start_ms
after_start_ms valid_reads steady burst after live queued
""".split()


def template():
    result = {
        "pins": {
            "site": None,
            "commit": None,
            "binary_sha256": None,
            "manifests": dict.fromkeys(EXHIBITS),
        }
    }
    for name, exhibits in EXHIBITS.items():
        result[name] = {
            "manifest.json": {
                **dict.fromkeys(MANIFEST_FIELDS),
                "version": 1,
                "schema": 23,
                "scope": "site",
                "scenario": name,
                "files": dict.fromkeys((*COMMON, *exhibits)),
            },
            "fault.json": {
                **dict.fromkeys(FAULT_FIELDS[name].split()),
                "scope": "site",
                "run_id": None,
                "source": None,
                "observed_loss_ms": None,
                "observed_recovery_ms": None,
            },
            "traffic.json": {
                **dict.fromkeys(TRAFFIC_FIELDS),
                "scope": "site",
                "seed_sessions": SESSIONS,
                "workers": 24,
                "valid_reads": {
                    phase: dict.fromkeys(("metrics", "overview", "workflow"))
                    for phase in ("steady", "burst", "after")
                },
            },
            "receipts.json": {"version": 2, "scope": "site", "pending_sources": [], "receipts": []},
        }
    return result


def require(condition):
    if not condition:
        raise ValueError("invalid evidence")


def alias(value):
    return isinstance(value, str) and ALIAS.fullmatch(value)


def canonical_id(value):
    return isinstance(value, str) and str(uuid.UUID(value)) == value and uuid.UUID(value).int > 0


def present(path):
    require(not path.is_symlink())
    if not path.exists():
        return False
    require(path.is_file() and path.stat().st_size > 0)
    return True


def read(path, limit=64 << 10):
    require(present(path) and path.stat().st_size <= limit)
    return path.read_bytes()


def decode(raw):
    result = json.loads(raw, object_pairs_hook=unique_object)
    require(isinstance(result, dict))
    return result


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def integer(value, minimum=0, maximum=2**63 - 1):
    require(type(value) is int and minimum <= value <= maximum)
    return value


def review_trust(args, identity):
    """Only trust a key or pinned digest list supplied independently of the evidence."""
    path = args.pins or args.review_key
    if path is None or not present(path):
        return {}, None
    require(not path.resolve().is_relative_to(args.root.resolve()))
    if args.pins:
        pins = decode(read(path))
        require(set(pins) == {*identity, "manifests"})
        require(all(pins[k] == v for k, v in identity.items()))
        digests = pins["manifests"]
        require(isinstance(digests, dict) and set(digests) <= set(EXHIBITS))
        require(all(isinstance(v, str) and DIGEST.fullmatch(v) for v in digests.values()))
        return digests, None
    from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PublicKey
    from cryptography.hazmat.primitives.serialization import load_pem_public_key

    key = load_pem_public_key(read(path))
    require(isinstance(key, Ed25519PublicKey))
    return {}, key


def verify_review(folder, raw, result, trust):
    pins, key = trust
    if key is None:
        if folder.name not in pins:
            result["pending"].append("review_pin_or_key")
        elif pins[folder.name] != result["manifest_sha256"]:
            result["violations"].append("manifest_digest_mismatch")
        return
    from cryptography.exceptions import InvalidSignature

    signature = folder / "approval.sig"
    if not present(signature):
        result["pending"].append("approval.sig")
        return
    try:
        key.verify(read(signature, 64), raw)
    except InvalidSignature:
        result["violations"].append("invalid_signature")


def check_manifest(m, identity, scenario):
    require(set(m) == set(MANIFEST_FIELDS))
    require(all(m[k] == v for k, v in identity.items()))
    require(integer(m["version"]) == 1 and integer(m["schema"]) == 23)
    require(m["scope"] == "site" and m["scenario"] == scenario)
    require(canonical_id(m["run_id"]))
    require(alias(m["reviewer"]) and alias(m["operator"]) and m["operator"] != m["reviewer"])
    require(m["field_observed"] is True and m["failure_domains_reviewed"] is True)
    require(m["independent_witness"] is True and m["clocks_synchronized"] is True)
    start, fault, restore, done, reviewed = [
        integer(m[k], 1_600_000_000_000)
        for k in ("burst_start_ms", "fault_ms", "restore_start_ms", "reconciled_ms", "reviewed_ms")
    ]
    require(start + 60_000 <= fault < restore < done <= reviewed <= time.time_ns() // 1_000_000)
    require(fault - (start + 60_000) <= MAX_POST_BURST_MS)
    require(restore - fault >= 60_000 and done - fault <= 900_000)
    require(integer(m["verification_exit_code"]) == 0)
    require(
        isinstance(m["seed_inventory_sha256"], str) and DIGEST.fullmatch(m["seed_inventory_sha256"])
    )
    files = m["files"]
    require(isinstance(files, dict) and set(files) == {*COMMON, *EXHIBITS[scenario]})
    require(all(isinstance(v, str) and DIGEST.fullmatch(v) for v in files.values()))
    require(len(set(files.values())) == len(files))


def check_fault(f, m):
    require(
        set(f)
        == {
            "scope",
            "run_id",
            "source",
            "observed_loss_ms",
            "observed_recovery_ms",
            *FAULT_FIELDS[m["scenario"]].split(),
        }
    )
    require(f["run_id"] == m["run_id"] and f["scope"] == "site")
    require(integer(f["observed_loss_ms"]) == m["fault_ms"])
    require(integer(f["observed_recovery_ms"]) == m["restore_start_ms"])
    if m["scenario"] == "independent_storage":
        require(f["source"] == "physical_volume_loss")
        require(f["disjoint_block_devices_verified"] is True and f["restored_from_replica"] is True)
        for name in ("device", "domain"):
            primary, replica = f["primary_" + name], f["replica_" + name]
            require(alias(primary) and alias(replica) and primary != replica)
    elif m["scenario"] == "power_loss":
        require(f["source"] == "external_power_controller" and f["power_removed"] is True)
        require(canonical_id(f["boot_before"]) and canonical_id(f["boot_after"]))
        require(f["boot_before"] != f["boot_after"] and f["filesystem_checked"] is True)
    else:
        require(f["source"] == "production_wan" and f["real_path_verified"] is True)
        require(alias(f["origin_site"]) and alias(f["remote_site"]))
        require(f["origin_site"] != f["remote_site"])
        require(m["site"] in {f["origin_site"], f["remote_site"]})
        addresses = []
        for endpoint in ("origin_ip", "remote_ip"):
            require(isinstance(f[endpoint], str) and "%" not in f[endpoint])
            ip = ipaddress.ip_address(f[endpoint])
            ip = getattr(ip, "ipv4_mapped", None) or ip
            require(
                not (ip.is_loopback or ip.is_unspecified or ip.is_link_local or ip.is_multicast)
            )
            addresses.append(ip)
        require(addresses[0] != addresses[1])
        integer(f["rtt_p95_us"], 1)
        integer(f["loss_ppm"], 0, 1_000_000)
        integer(f["reconnects"], 1)
        integer(f["retries"])
        integer(f["rate_limited"])


def check_traffic(t, m, receipts):
    require(set(t) == set(TRAFFIC_FIELDS))
    require(t["scope"] == "site" and t["run_id"] == m["run_id"])
    require(integer(t["seed_sessions"]) == SESSIONS and integer(t["workers"]) == 24)
    require(integer(t["management_read_errors"]) == integer(t["queue_remaining"]) == 0)
    start, fault = m["burst_start_ms"], m["fault_ms"]
    restore, done = m["restore_start_ms"], m["reconciled_ms"]
    seen = set()

    def track(event, state):
        require(canonical_id(event) and event not in seen)
        if receipts is not None:
            require(receipts[event]["state"] == state)
        seen.add(event)

    def phase(name, anchor, rate, deadline):
        samples = t[name]
        require(isinstance(samples, list) and len(samples) == rate * 60)
        require(anchor + 60_000 <= deadline)
        for endpoint in ("metrics", "overview", "workflow"):
            integer(t["valid_reads"][name][endpoint], 1)
        latencies = []
        for i, (event, scheduled, ack) in enumerate(samples):
            track(event, "acknowledged")
            require(integer(scheduled) == anchor + i * 1000 // rate)
            latencies.append(integer(ack, scheduled, deadline - 1) - scheduled)
        latencies.sort()
        return latencies[(len(latencies) * 99 + 99) // 100 - 1]

    phase("steady", integer(t["steady_start_ms"], 1_600_000_000_000), 50, start)
    p99 = phase("burst", start, RATE, fault)
    require(p99 <= 500)
    require(0 < fault - max(ack for _, _, ack in t["burst"]) <= MAX_POST_BURST_MS)
    phase("after", integer(t["after_start_ms"], done), 50, m["reviewed_ms"])
    require(isinstance(t["queued"], list) and len(t["queued"]) >= 10_000)
    first_ack, drained = done, restore
    for event, persisted, ack in t["queued"]:
        track(event, "queued")
        integer(persisted, fault, restore - 1)
        integer(ack, restore, done)
        first_ack, drained = min(first_ack, ack), max(drained, ack)
    require(isinstance(t["live"], list))
    during = False
    for event, scheduled, ack in t["live"]:
        track(event, "acknowledged")
        integer(scheduled, restore, done)
        integer(ack, scheduled, done)
        during |= first_ack < ack < drained
    if m["scenario"] == "production_wan":
        require(during)
    if receipts is not None:
        require(set(receipts) == seen)
    return {"burst_count": len(t["burst"]), "p99_ms": p99, "queued": len(t["queued"])}


def check_control(db, schema):
    """Check the schema-23 relations used by the release verifier and the ledger."""
    require(schema == 23)
    tables = {row[0] for row in db.execute("SELECT name FROM sqlite_schema WHERE type='table'")}
    require(CONTROL_TABLES <= tables)
    for table, expected in (
        ("events", {("session_id", "sessions", "id")}),
        ("requests", {("event_id", "events", "id")}),
        ("event_evidence", {("event_id", "events", "id"), ("node_id", "nodes", "id")}),
    ):
        links = {
            (column, parent, target)
            for column, parent, target in db.execute(
                'SELECT "from", "table", "to" FROM pragma_foreign_key_list(?)', (table,)
            )
        }
        require(expected <= links)
    require(db.execute("PRAGMA integrity_check").fetchall() == [("ok",)])
    require(db.execute("PRAGMA foreign_key_check").fetchone() is None)


def seed_inventory(db, receipts):
    """Bind all original events to their sessions, request hashes and sealed evidence."""
    expected = SESSIONS + len(receipts)
    counts = db.execute(
        "SELECT (SELECT count(*) FROM events), (SELECT count(*) FROM requests), "
        "(SELECT count(*) FROM event_evidence), (SELECT count(*) FROM sessions)"
    ).fetchone()
    require(counts[:3] == (expected, expected, expected))
    require(SESSIONS <= counts[3] <= expected)
    if not receipts:
        require(counts[3] == SESSIONS)
    sessions = set()
    inventory = hashlib.sha256()
    rows = db.execute("""
        SELECT e.id,e.session_id,r.fingerprint,
               CASE WHEN length(CAST(v.sealed AS BLOB)) <= 14336 THEN v.sealed END
        FROM events e
        JOIN requests r ON r.event_id=e.id
        JOIN event_evidence v ON v.event_id=e.id
        JOIN sessions s ON s.id=e.session_id
        ORDER BY e.id COLLATE BINARY
    """)
    previous = None
    matched = 0
    for event, session, fingerprint, sealed in rows:
        require(isinstance(event, str) and event and event != previous)
        previous = event
        if event in receipts:
            matched += 1
            continue
        require(isinstance(session, str) and session and session not in sessions)
        require(isinstance(fingerprint, str) and DIGEST.fullmatch(fingerprint))
        require(isinstance(sealed, str) and sealed)
        sessions.add(session)
        evidence_hash = hashlib.sha256(sealed.encode("utf-8")).hexdigest()
        line = json.dumps(
            [event, session, fingerprint, evidence_hash], ensure_ascii=False, separators=(",", ":")
        )
        inventory.update((line + "\n").encode("utf-8"))
    require(matched == len(receipts) and len(sessions) == SESSIONS)
    return inventory.hexdigest()


def check_verification(v):
    """Match the complete control-recovery-verify stdout for the current candidate."""
    require(set(v) == VERIFICATION_FIELDS and v["audit_key_exercised"] is True)
    for field in VERIFICATION_FIELDS - {"audit_key_exercised"}:
        integer(v[field])
    require(v["schema"] == 23 and v["audit_entries"] > 0)
    require(v["retained_events"] == v["encrypted_evidence"] >= SESSIONS)


def check_coverage(db, v):
    counts = db.execute("""
        SELECT (SELECT count(*) FROM events), (SELECT count(*) FROM event_evidence),
               (SELECT count(*) FROM audit), (SELECT count(*) FROM ssh_lifecycle),
               (SELECT count(*) FROM agent_events)
    """).fetchone()
    require(
        counts
        == (
            v["retained_events"],
            v["encrypted_evidence"],
            v["audit_entries"],
            v["ssh_lifecycle_evidence"],
            v["agent_evidence"],
        )
    )
    handoffs = db.execute("""
        SELECT count(*) FILTER (WHERE d.id IS NOT NULL),
               count(*) FILTER (WHERE h.redeemed_event<>'' AND d.id IS NULL),
               count(*) FILTER (WHERE h.redeemed_event='')
        FROM workflow_handoffs h
        JOIN events o ON o.id=h.origin_event JOIN sessions s ON s.id=o.session_id
        LEFT JOIN events d ON d.id=h.redeemed_event
    """).fetchone()
    require(
        handoffs
        == (
            v["verified_handoffs"],
            v["handoffs_missing_retained_destination"],
            v["unredeemed_handoffs"],
        )
    )


def check_snapshot(folder, m, available, result):
    receipts = None
    if "receipts.json" in available:
        ledger = folder / "receipts.json"
        version, scope, receipts, pending, ledger_hash = read_receipts(ledger)
        require(version == 2 and scope == "site" and ledger_hash == m["files"]["receipts.json"])
        require(all(row.get("evidence_sha256") for row in receipts.values()))
        if pending:
            result["pending"].append("external_receipt_sources")
    if "traffic.json" in available:
        result.update(check_traffic(decode(read(folder / "traffic.json", 32 << 20)), m, receipts))
    if receipts is not None and "control.db" in available:
        comparison = reconcile(ledger, folder / "control.db", require_content=True)
        require(comparison["ledger_sha256"] == ledger_hash)
        if comparison["status"] == "failed":
            result["violations"].extend(comparison["violations"])
    verification = None
    if "verification.json" in available:
        verification = decode(read(folder / "verification.json"))
        check_verification(verification)
        if receipts is not None:
            require(verification["retained_events"] == SESSIONS + len(receipts))
    if "control.db" in available:
        with center_snapshot(folder / "control.db") as (db, schema):
            check_control(db, schema)
            if receipts is not None:
                require(seed_inventory(db, receipts) == m["seed_inventory_sha256"])
            if verification is not None:
                check_coverage(db, verification)


def check_case(folder, identity, trust, result):
    require(not folder.is_symlink())
    if not present(folder / "manifest.json"):
        result["pending"].append("manifest.json")
        return None
    raw = read(folder / "manifest.json")
    result["manifest_sha256"] = hashlib.sha256(raw).hexdigest()
    verify_review(folder, raw, result, trust)
    m = decode(raw)
    check_manifest(m, identity, folder.name)
    result["rto_ms"] = m["reconciled_ms"] - m["fault_ms"]
    result["active_recovery_ms"] = m["reconciled_ms"] - m["restore_start_ms"]
    available = set()
    for filename, expected in m["files"].items():
        path = folder / filename
        if not present(path):
            result["pending"].append(filename)
        elif digest(path) != expected:
            result["violations"].append("digest_mismatch:" + filename)
        else:
            available.add(filename)
    if "fault.json" in available:
        check_fault(decode(read(folder / "fault.json")), m)
    check_snapshot(folder, m, available, result)
    return m


def evaluate(args):
    identity = {"site": args.site, "commit": args.commit, "binary_sha256": args.binary_sha256}
    require(
        alias(args.site) and COMMIT.fullmatch(args.commit) and DIGEST.fullmatch(args.binary_sha256)
    )
    require(not args.root.is_symlink() and (not args.root.exists() or args.root.is_dir()))
    trust = review_trust(args, identity)
    checks = {}
    registrations = {}
    for scenario in EXHIBITS:
        result = checks[scenario] = {"manifest_sha256": None, "pending": [], "violations": []}
        try:
            manifest = check_case(args.root / scenario, identity, trust, result)
            if manifest is not None:
                identifiers = (
                    manifest["run_id"],
                    manifest["files"]["receipts.json"],
                    manifest["files"]["control.db"],
                )
                for identifier in identifiers:
                    if identifier in registrations:
                        for case in (scenario, registrations[identifier]):
                            if "reused_run" not in checks[case]["violations"]:
                                checks[case]["violations"].append("reused_run")
                    registrations[identifier] = scenario
        except INVALID:
            result["violations"].append("invalid_field_evidence")
    for check in checks.values():
        check["status"] = (
            "failed" if check["violations"] else "pending" if check["pending"] else "verified"
        )
    statuses = {check["status"] for check in checks.values()}
    status = (
        "failed" if "failed" in statuses else "pending" if "pending" in statuses else "verified"
    )
    return {
        "version": 1,
        "scope": "site",
        **identity,
        "schema": 23,
        "status": status,
        "checks": checks,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--template", action="store_true", help="print empty field forms only")
    mode.add_argument(
        "--seed-snapshot", type=Path, help="digest a closed pre-traffic control backup"
    )
    parser.add_argument("--root", type=Path)
    parser.add_argument("--site")
    parser.add_argument("--commit")
    parser.add_argument("--binary-sha256")
    trust = parser.add_mutually_exclusive_group()
    trust.add_argument("--pins", type=Path, help="externally approved manifest digests")
    trust.add_argument("--review-key", type=Path, help="trusted Ed25519 reviewer public key in PEM")
    args = parser.parse_args()
    if args.template:
        print(json.dumps(template(), indent=2))
        return 0
    if args.seed_snapshot is not None:
        try:
            require(present(args.seed_snapshot))
            with center_snapshot(args.seed_snapshot) as (db, schema):
                check_control(db, schema)
                inventory = seed_inventory(db, {})
        except INVALID:
            print(json.dumps({"status": "failed", "violations": ["invalid_seed_snapshot"]}))
            return 1
        print(json.dumps({"seed_inventory_sha256": inventory}))
        return 0
    if not all((args.root, args.site, args.commit, args.binary_sha256)):
        parser.error("--root, --site, --commit and --binary-sha256 are required")
    try:
        report = evaluate(args)
    except INVALID:
        report = {"version": 1, "status": "failed", "violations": ["invalid_identity_or_trust"]}
    print(json.dumps(report, sort_keys=True))
    return {"verified": 0, "failed": 1, "pending": 2}[report["status"]]


if __name__ == "__main__":
    raise SystemExit(main())
