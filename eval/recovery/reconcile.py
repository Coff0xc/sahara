#!/usr/bin/env python3
"""Reconcile independent receipts against an offline Sahara center backup."""

import argparse
import contextlib
import hashlib
import json
import re
import sqlite3
import sys
import uuid
from pathlib import Path

MAX_LEDGER_BYTES = 32 << 20
STATES = ("checkpointed", "queued", "acknowledged", "refused")
PENDING_SOURCE = re.compile(r"[a-z][a-z0-9_-]{0,47}", re.ASCII)
DIGEST = re.compile(r"[0-9a-f]{64}", re.ASCII)


def unique_object(pairs):
    value = {}
    for name, item in pairs:
        if name in value:
            raise ValueError("duplicate JSON object key")
        value[name] = item
    return value


def read_receipts(path):
    with path.open("rb") as stream:
        raw = stream.read(MAX_LEDGER_BYTES + 1)
    if len(raw) > MAX_LEDGER_BYTES:
        raise ValueError("receipt ledger exceeds 32 MiB")
    value = json.loads(raw, object_pairs_hook=unique_object)
    if (
        not isinstance(value, dict)
        or set(value) != {"version", "scope", "receipts", "pending_sources"}
        or type(value["version"]) is not int
        or value["version"] not in (1, 2)
        or value["scope"] not in ("lab", "site")
    ):
        raise ValueError("invalid receipt ledger header")
    pending = value["pending_sources"]
    if (
        not isinstance(pending, list)
        or len(pending) > 32
        or any(
            not isinstance(source, str) or not PENDING_SOURCE.fullmatch(source)
            for source in pending
        )
        or len(set(pending)) != len(pending)
        or "center_snapshot" in pending
    ):
        raise ValueError("invalid pending sources")
    receipts = value["receipts"]
    if not isinstance(receipts, list) or not 1 <= len(receipts) <= 100_000:
        raise ValueError("ledger must contain 1 to 100000 receipts")
    expected = {}
    for index, row in enumerate(receipts, 1):
        if not isinstance(row, dict) or row.get("state") not in STATES:
            raise ValueError(f"invalid receipt on row {index}")
        keys = {"event_id", "state"}
        if value["version"] == 2 and row["state"] != "refused":
            keys.update(("request_sha256", "evidence_sha256"))
            for key in ("request_sha256", "evidence_sha256"):
                digest = row.get(key)
                if key == "evidence_sha256" and digest is None:
                    continue
                if not isinstance(digest, str) or not DIGEST.fullmatch(digest):
                    raise ValueError(f"invalid {key} on row {index}")
        if set(row) != keys:
            raise ValueError(f"invalid receipt fields on row {index}")
        event = row["event_id"]
        if (
            not isinstance(event, str)
            or len(event) != 36
            or event != str(uuid.UUID(event))
            or event in expected
        ):
            raise ValueError(f"invalid or duplicate event ID on row {index}")
        expected[event] = row
    if all(row["state"] == "refused" for row in expected.values()):
        raise ValueError("ledger needs at least one admitted receipt")
    return (
        value["version"],
        value["scope"],
        expected,
        sorted(pending),
        hashlib.sha256(raw).hexdigest(),
    )


@contextlib.contextmanager
def center_snapshot(path):
    path = path.resolve(strict=True)
    if not path.is_file():
        raise ValueError("center snapshot must be a regular file")
    for suffix in ("-wal", "-shm", "-journal"):
        if path.with_name(path.name + suffix).exists():
            raise ValueError("use a standalone backup with no SQLite sidecars")
    uri = path.as_uri() + "?mode=ro&immutable=1"
    with contextlib.closing(sqlite3.connect(uri, uri=True)) as database:
        database.execute("PRAGMA trusted_schema=OFF")
        schema = database.execute("PRAGMA user_version").fetchone()[0]
        table = database.execute("SELECT type FROM sqlite_schema WHERE name='events'").fetchone()
        if schema < 1 or table != ("table",):
            raise ValueError("center snapshot has no supported events inventory")
        yield database, schema


def content_failures(database, event, receipt):
    requests = database.execute(
        "SELECT fingerprint FROM requests WHERE event_id=? LIMIT 2", (event,)
    ).fetchall()
    evidence = database.execute(
        "SELECT sealed FROM event_evidence WHERE event_id=? LIMIT 2", (event,)
    ).fetchall()
    if receipt["state"] == "refused":
        if requests or evidence:
            yield "refused_content_present"
        return
    if requests != [(receipt["request_sha256"],)]:
        yield "request_fingerprint_mismatch"
    digest = receipt["evidence_sha256"]
    if digest is None:
        if evidence:
            yield "unexpected_evidence"
    elif not evidence:
        yield "missing_evidence"
    elif (
        len(evidence) != 1
        or not isinstance(evidence[0][0], str)
        or not evidence[0][0]
        or hashlib.sha256(evidence[0][0].encode("utf-8")).hexdigest() != digest
    ):
        yield "evidence_digest_mismatch"


def reconcile(ledger, snapshot, *, require_content=False):
    version, scope, expected, pending, sha256 = read_receipts(ledger)
    if require_content and version != 2:
        raise ValueError("content verification requires a version 2 ledger")
    counts = {state: {"expected": 0, "present": 0, "missing": 0, "unknown": 0} for state in STATES}
    report = {
        "version": version,
        "verification": "content" if version == 2 else "ids_only",
        "scope": scope,
        "ledger_sha256": sha256,
        "status": "pending",
        "snapshot_schema": None,
        "counts": counts,
        "pending_sources": pending,
        "violations": [],
        "violation_counts": {},
        "anomalies": [],
    }
    for row in expected.values():
        counts[row["state"]]["expected"] += 1
    if snapshot is None or not snapshot.exists():
        pending.append("center_snapshot")
        for bucket in counts.values():
            bucket["unknown"] = bucket["expected"]
        return report

    violations = report["violation_counts"]
    with center_snapshot(snapshot) as (database, schema):
        report["snapshot_schema"] = schema
        if version == 2:
            tables = set(
                database.execute(
                    "SELECT name FROM sqlite_schema WHERE type='table' "
                    "AND name IN ('requests','event_evidence')"
                )
            )
            if tables != {("requests",), ("event_evidence",)}:
                raise ValueError("center snapshot lacks request or evidence inventory")
        for event, receipt in expected.items():
            state = receipt["state"]
            matching = len(
                database.execute("SELECT id FROM events WHERE id=? LIMIT 2", (event,)).fetchall()
            )
            bucket = counts[state]
            bucket["present" if matching else "missing"] += 1
            if matching > 1:
                failures = ["duplicate_snapshot_id"]
            elif matching and state == "refused":
                failures = ["refused_event_present"]
            elif not matching and state in ("checkpointed", "queued"):
                failures = ["durable_event_missing"]
            elif not matching and state == "acknowledged":
                failures = ["acknowledged_event_missing"]
            elif version == 2:
                failures = content_failures(database, event, receipt)
            else:
                continue
            for failure in failures:
                violations[failure] = violations.get(failure, 0) + 1
                if len(report["anomalies"]) < 20:
                    report["anomalies"].append(
                        {"event_id": event, "state": state, "reason": failure}
                    )
    report["violations"] = sorted(violations)
    report["status"] = "failed" if violations else ("pending" if pending else "verified")
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--receipts",
        type=Path,
        required=True,
        help="independent receipt ledger captured before recovery",
    )
    parser.add_argument(
        "--snapshot", type=Path, help="closed control database created with sahara backup"
    )
    parser.add_argument(
        "--require-content", action="store_true", help="reject legacy ID-only ledgers"
    )
    args = parser.parse_args()
    try:
        report = reconcile(args.receipts, args.snapshot, require_content=args.require_content)
    except (OSError, ValueError, RecursionError, sqlite3.Error) as err:
        print(f"invalid recovery evidence: {err}", file=sys.stderr)
        return 2
    print(json.dumps(report, sort_keys=True))
    return {"verified": 0, "failed": 1, "pending": 2}[report["status"]]


if __name__ == "__main__":
    raise SystemExit(main())
