#!/usr/bin/env python3
"""Reconcile independent receipt IDs against an offline Sahara center backup."""

import argparse
import contextlib
import hashlib
import json
import re
import sqlite3
import sys
import uuid
from pathlib import Path

MAX_LEDGER_BYTES = 16 << 20
STATES = ("checkpointed", "queued", "acknowledged", "refused")
PENDING_SOURCE = re.compile(r"[a-z][a-z0-9_-]{0,47}", re.ASCII)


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
        raise ValueError("receipt ledger exceeds 16 MiB")
    value = json.loads(raw, object_pairs_hook=unique_object)
    if (
        not isinstance(value, dict)
        or set(value) != {"version", "scope", "receipts", "pending_sources"}
        or type(value["version"]) is not int
        or value["version"] != 1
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
        if (
            not isinstance(row, dict)
            or set(row) != {"event_id", "state"}
            or row["state"] not in STATES
        ):
            raise ValueError(f"invalid receipt on row {index}")
        event = row["event_id"]
        if (
            not isinstance(event, str)
            or len(event) != 36
            or event != str(uuid.UUID(event))
            or event in expected
        ):
            raise ValueError(f"invalid or duplicate event ID on row {index}")
        expected[event] = row["state"]
    if all(state == "refused" for state in expected.values()):
        raise ValueError("ledger needs at least one admitted receipt")
    return value["scope"], expected, sorted(pending), hashlib.sha256(raw).hexdigest()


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


def reconcile(ledger, snapshot):
    scope, expected, pending, sha256 = read_receipts(ledger)
    counts = {state: {"expected": 0, "present": 0, "missing": 0, "unknown": 0} for state in STATES}
    report = {
        "version": 1,
        "scope": scope,
        "ledger_sha256": sha256,
        "status": "pending",
        "snapshot_schema": None,
        "counts": counts,
        "pending_sources": pending,
        "violations": [],
        "anomalies": [],
    }
    for state in expected.values():
        counts[state]["expected"] += 1
    if snapshot is None or not snapshot.exists():
        pending.append("center_snapshot")
        for bucket in counts.values():
            bucket["unknown"] = bucket["expected"]
        return report

    violations = set()
    with center_snapshot(snapshot) as (database, schema):
        report["snapshot_schema"] = schema
        for event, state in expected.items():
            matching = len(
                database.execute("SELECT id FROM events WHERE id=? LIMIT 2", (event,)).fetchall()
            )
            bucket = counts[state]
            bucket["present" if matching else "missing"] += 1
            if matching > 1:
                failure = "duplicate_snapshot_id"
            elif matching and state == "refused":
                failure = "refused_event_present"
            elif not matching and state in ("checkpointed", "queued"):
                failure = "durable_event_missing"
            elif not matching and state == "acknowledged":
                failure = "acknowledged_event_missing"
            else:
                continue
            violations.add(failure)
            if len(report["anomalies"]) < 20:
                report["anomalies"].append({"event_id": event, "state": state, "reason": failure})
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
    args = parser.parse_args()
    try:
        report = reconcile(args.receipts, args.snapshot)
    except (OSError, ValueError, RecursionError, sqlite3.Error) as err:
        print(f"invalid recovery evidence: {err}", file=sys.stderr)
        return 2
    print(json.dumps(report, sort_keys=True))
    return {"verified": 0, "failed": 1, "pending": 2}[report["status"]]


if __name__ == "__main__":
    raise SystemExit(main())
