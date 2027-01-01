#!/usr/bin/env python3
"""Compare two independent, closed Sahara SQLite v23 snapshots. No restore or delivery."""
import hashlib
import json
import math
import os
import sqlite3
import stat
import struct
import sys
from pathlib import Path

if __package__:
    from .reconcile import DIGEST, center_snapshot
else:
    from reconcile import DIGEST, center_snapshot


# Same catalog columns and order as store.CheckControlUpgradeLayout. The test uses
# a fresh store.Open database, never either input, as the source of the core pin.
CATALOG = "SELECT type,name,tbl_name,coalesce(sql,'') FROM sqlite_schema ORDER BY type,name"
# Exact v23 catalogs, including the lookup-only successors produced by
# 140cf698, b9b1eaa5 and a757cae1. Partial or modified index sets remain invalid.
CORE = "244f2e651146b4a1f1fe67ee9286439324605dd5d1199c010ba76fb439041a94"
CORE_BEFORE_AUDIT_FILTER_INDEXES = "4331b816015a15550ec8bc8a266e3be3fce70d2ec75aa6571ad554a413277487"
CORE_BEFORE_SCENE_INDEX = "b5d7c2446daca7f997881005c2ab5ee9c575105e1c24a5472bccacd3483de483"
CORE_BEFORE_CASE_QUEUE_INDEXES = "dea2febad97ca80c67a0fdaba101b28c4cdd03358f0c3298b147bce535cfb3ea"
CORE_BEFORE_INVESTIGATION_SCOPE = "1a76c4a568c9cccac72c6080b9855958113e616ed853e79478635e0377bd6911"
CORE_BEFORE_WORKFLOW_INDEXES = "00461b711a969e6c2c63ba0a998d23fabc1eba1bf953c9a89c6a9bc58f19baac"
CORE_BEFORE_RISK_FIX = "85444e5ddb31d3ee681cb662e9a38bd38c4ce6739f3067555ae7cb6553d841ba"
CORE_BEFORE_REPLACE_FIX = "4558bdefe0c41c71b5612f4bc784a0e96d3e90d13a05839a0a209b232b4a8079"
# Lazy groups from internal/store and internal/control. Group by owning table so
# a missing trigger, an extra index, or a partially restored group fails closed.
OPTIONAL = {
    ("ingress_batches",): "c598edf74c3e26ca5315105a7612eb200154314508ee161c8d78b758e69e3304",
    ("defense_regressions",): "8171a39fd5c58d863ce8b60e12f23cf06de9e5e0fbcbee386ab9969bde9dd5fa",
    ("management_updates",): "ead829251fdb007e84cf8bf08e53ea92120d4f033373c0252ea0f1b6ca2ff60d",
    ("enterprise_inventory",): "ba7b07aa89f6f44e0076565efd4cfc3899c7a3ced05c82510eae64e139081406",
    ("enterprise_inventory_receipts",): "69ae7aee7128d502cc79c9f923a5b1725b50c431f423bcf28ae005aeec33e0cf",
    ("enterprise_holds",): "064a4034e133806e4ca7a614cfbd9da3d8b0340b511926a05051be40a38adb66",
    ("enterprise_release_reviews",): "3061bd88e46748c3b6f124e3290d4430364afdb4c9557de8ef0d6d368d2fdd01",
    ("enterprise_case_duties",): "da4f4f76597ac006f0dbf040fb35965a9dd786c2b290cc1f66c1070a1fa4c946",
    ("review_feedback", "review_rules", "review_runs", "review_skips"): "ecdf5c25aabbd1e26398d14958206a335c0dd7fde8b628f7c4fcc3b340f53dcd",
    ("review_readonly_claims",): "41e1bbff39ea2f2e414f5d5313cec0ed43ce1dbdbc7caee22b0db61db7e854aa",
    ("review_budget",): "d8eddae2bbe3c8974e5b127e58ab4e0feebaa8785d1ff6b2ab6e858df54c5b67",
    ("swarm_plans",): "c4e8584f37aff94985df614e7978e2d8c607e097475f9dd961c044abbe9b19c5",
    ("review_usage",): "40cc29bf4694aca7a0f02c257801fc2c39aa0eeaf12351d1c380b41e330a3753",
    ("swarm_drafts", "swarm_releases"): "d8398f101f6365fbb5d2e3f5f32d64e43894e0eca3feb1225a1c1475d655bee6",
    ("chain_hits", "chain_study"): "1189859f8616fa764dbe4d7ca1d043d3bc9db8676efc801d6834333eb2e7dafb",
    ("intelligence_versions",): "66406cfd786cf3a582ae2052e0faa200088ac8ba8ab7ec5d5326634ca06843bf",
    ("indicator_library",): "92aa1da02f388a1b12bed8b59c7b56fab3fdfdcdf2e37fcb229084807282f967",
    ("advisory_checks",): "c01fe5461ed235101dd40a7b6f7a82645d0579c2724e6f9b58da330a85ad8718",
    ("swarm_validation",): "1983abfc3d84435e456a57caa29a9abfdc5a9201dd23b4e848ecac2f34d58874",
    ("decoy_effort",): "cb5633614eee4052015cf46820613c3ac3a6cd296600b43637b42a725fad6a62",
    ("capacity_latest", "capacity_samples"): "d491a81553f3bb4d5ea2b41765ea46b33831a1252164827959fdf0730d4f625f",
    ("workflow_investigation_revisions",): "2feb462f06dfa914658ecdb304e3c4cbe832c9eb4efef01b8c89788c08ac2b30",
}
GROUP = {name: group for group in OPTIONAL for name in group}
REQUIRED_BY_ACTION = {
    "ingress_ledger_enabled": "ingress_batches",
    "regression_ledger_enabled": "defense_regressions",
    "swarm_published": "swarm_plans",
    "review_rule_updated": "review_rules",
    "review_claim_acquired": "review_readonly_claims",
    "review_claim_released": "review_readonly_claims",
    "enterprise_inventory_updated": "enterprise_inventory",
    "enterprise_inventory_confirmed": "enterprise_inventory_receipts",
    "enterprise_hold_set": "enterprise_holds",
    "enterprise_release_reviewed": "enterprise_release_reviews",
    "enterprise_duty_assigned": "enterprise_case_duties",
    "workflow_investigation_recorded": "workflow_investigation_revisions",
    "workflow_investigation_retired": "workflow_investigation_revisions",
}


class Rejected(Exception):
    """Only fixed, local reason codes may be included in a report."""


def file_state(path):
    # Refuse aliases and interrupted transactions before opening immutable=1.
    raw = str(path)
    if raw.startswith(("//", "\\\\")) or (os.name == "nt" and ":" in raw[len(path.drive):]):
        raise Rejected("nonlocal_path")
    path = path.absolute()
    for part in (*reversed(path.parents), path):
        info = part.lstat()
        if stat.S_ISLNK(info.st_mode) or getattr(info, "st_file_attributes", 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT:
            raise Rejected("linked_path")
    if not stat.S_ISREG(info.st_mode) or info.st_nlink != 1:
        raise Rejected("not_standalone")
    for suffix in ("-wal", "-shm", "-journal"):
        try:
            path.with_name(path.name + suffix).lstat()
        except FileNotFoundError:
            continue
        raise Rejected("sqlite_sidecar")
    return info.st_dev, info.st_ino, info.st_size, info.st_mtime_ns, info.st_ctime_ns


def catalog_digest(objects):
    wire = json.dumps(objects, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
    return hashlib.sha256(wire).hexdigest()


def inventory(db):
    objects = db.execute(CATALOG + " LIMIT 513").fetchall()
    if len(objects) > 512:
        raise Rejected("schema")
    parts = {}
    for obj in objects:
        parts.setdefault(GROUP.get(obj[2]), []).append(obj)
    if catalog_digest(parts.pop(None, [])) not in (
            CORE, CORE_BEFORE_AUDIT_FILTER_INDEXES, CORE_BEFORE_SCENE_INDEX,
            CORE_BEFORE_CASE_QUEUE_INDEXES, CORE_BEFORE_INVESTIGATION_SCOPE,
            CORE_BEFORE_WORKFLOW_INDEXES, CORE_BEFORE_RISK_FIX, CORE_BEFORE_REPLACE_FIX):
        raise Rejected("schema")
    for group, rows in parts.items():
        if catalog_digest(rows) != OPTIONAL[group]:
            raise Rejected("optional_schema")
    tables = {name for kind, name, _, _ in objects if kind == "table"}
    for child, parent in (
        ("swarm_releases", "swarm_plans"),
        ("advisory_checks", "review_runs"),
        ("review_readonly_claims", "review_rules"),
        ("enterprise_inventory_receipts", "enterprise_inventory"),
    ):
        if child in tables and parent not in tables:
            raise Rejected("optional_dependency")
    return tables, catalog_digest(objects)


def check_audit(db, tables):
    # Linkage only. The separate Go verification with the custodian's key is
    # still required. Never load an audit key into the comparison process.
    previous = "0" * 64
    rows = db.execute("SELECT id,previous,hash,action,detail FROM audit ORDER BY id")
    for sequence, (key, prior, signature, action, detail) in enumerate(rows, 1):
        if (key != sequence or prior != previous or not isinstance(signature, str)
                or not DIGEST.fullmatch(signature)):
            raise Rejected("audit_chain")
        previous = signature
        required = REQUIRED_BY_ACTION.get(action)
        if required and required not in tables:
            raise Rejected("missing_ledger")
        if action == "swarm_published" and "swarm_releases" not in tables:
            # Legacy plans alone are accepted by restoreManagementSchema.
            decoded = json.loads(detail)
            if isinstance(decoded, dict) and "trial_node" in decoded:
                raise Rejected("missing_ledger")


def encode(value):
    # Fixed-width numbers and length-prefixed bytes avoid ambiguous concatenation.
    if value is None:
        return b"N"
    if isinstance(value, int):
        return b"I" + struct.pack(">q", value)
    if isinstance(value, float):
        if not math.isfinite(value):
            raise Rejected("nonfinite")
        return b"R" + struct.pack(">d", value)
    if isinstance(value, str):
        value, kind = value.encode("utf-8"), b"T"
    else:
        kind = b"B"
    return kind + struct.pack(">Q", len(value)) + value


def table_summary(db, table):
    # All identifiers have already passed the catalog check. SQLite supplies
    # values in their actual storage classes without declared-type converters.
    fields = db.execute("SELECT name,pk FROM pragma_table_xinfo(?) ORDER BY cid", (table,)).fetchall()
    keys = [i for _, i in sorted((pk, i) for i, (_, pk) in enumerate(fields) if pk)]
    if table == "sqlite_sequence":
        keys = [0]  # unique generator name, not a physical rowid
    # The learning ledger deliberately has no PK. All five event references
    # and the pattern are TEXT. Preserve NULLs and legitimate repeated rows.
    bag = table == "chain_hits"
    if bag:
        keys = list(range(len(fields)))
    if not keys:
        raise Rejected("missing_key")
    columns = [f'"{name}"' for name, _ in fields]
    order = ",".join(columns[i] + " COLLATE BINARY" for i in keys)
    sql = f'SELECT {",".join(columns)} FROM "{table}" ORDER BY {order}'
    digest = hashlib.sha256(b"sahara-sqlite-v23-table-v1\0")
    digest.update(encode(table))
    for name, _ in fields:
        digest.update(encode(name))
    count, previous = 0, None
    for row in db.execute(sql):
        key = tuple(row[i] for i in keys)
        if not bag and (None in key or key == previous):
            raise Rejected("ambiguous_key")
        previous = key
        digest.update(b"\xff")
        for value in row:
            digest.update(encode(value))
        count += 1
    return {"rows": count, "sha256": digest.hexdigest()}


def summarize(path):
    with center_snapshot(path) as (db, version):
        if version != 23:
            raise Rejected("version")
        db.execute("PRAGMA query_only=ON")
        db.execute("PRAGMA temp_store=MEMORY")
        tables, schema = inventory(db)
        if db.execute("PRAGMA integrity_check(1)").fetchone() != ("ok",):
            raise Rejected("integrity")
        if db.execute("PRAGMA foreign_key_check").fetchone() is not None:
            raise Rejected("foreign_key")
        check_audit(db, tables)
        return {
            "schema_sha256": schema,
            "tables": {table: table_summary(db, table) for table in sorted(tables)},
        }


def pin_closed(path):
    """Pin a single closed v23 source for an independently verified history import."""
    before = file_state(path)
    manifest = summarize(path)
    if file_state(path) != before:
        raise Rejected("snapshot_changed")
    return manifest


def differences(source, candidate):
    result = {}
    for name in sorted(source.keys() | candidate.keys()):
        if name not in source:
            result[name] = ["added"]
        elif name not in candidate:
            result[name] = ["missing"]
        elif source[name] != candidate[name]:
            result[name] = [k for k in ("rows", "sha256") if source[name][k] != candidate[name][k]]
    return result


def compare(argv):
    report = {"format": "sahara-snapshot-compare-v1", "backend": "sqlite",
              "required_user_version": 23, "status": "invalid", "audit_mac_verified": False}
    side = "input"
    try:
        if len(argv) != 2:
            raise Rejected("expected_source_and_candidate")
        paths = {"source": Path(argv[0]), "candidate": Path(argv[1])}
        before, snapshots = {}, {}
        for side, path in paths.items():
            before[side] = file_state(path)
        if before["source"][:2] == before["candidate"][:2]:
            raise Rejected("same_file")
        for side, path in paths.items():
            snapshots[side] = summarize(path)
        for side, path in paths.items():
            if file_state(path) != before[side]:
                raise Rejected("snapshot_changed")
    except Rejected as exc:
        code = str(exc)
    except (sqlite3.Error, OSError, ValueError, TypeError, OverflowError, RecursionError, MemoryError):
        # Driver exceptions may include SQL, raw fields, or file system paths.
        code = "unreadable_or_invalid"
    else:
        changes = differences(snapshots["source"]["tables"], snapshots["candidate"]["tables"])
        report.update(snapshots, status="different" if changes else "same", differences=changes)
        return int(bool(changes)), report
    report["error"] = {"side": side, "code": code}
    return 2, report


def main(argv):
    code, report = compare(argv)
    print(json.dumps(report, sort_keys=True, separators=(",", ":")))
    return code


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
