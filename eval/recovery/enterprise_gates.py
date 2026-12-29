"""Read-only candidate binding for E41. No probe, build, signature generation or deployment."""

import argparse
import base64
import csv
import hashlib
import importlib.util
import io
import json
import re
import sqlite3
import sys
import time
from pathlib import Path
from types import SimpleNamespace

from cryptography.exceptions import InvalidSignature
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PublicKey

# Load the repository's site.py without colliding with Python's standard site module.
HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
try:
    from enterprise_snapshot import Rejected, file_state
    from reconcile import center_snapshot, read_receipts, reconcile, unique_object

    spec = importlib.util.spec_from_file_location("sahara_field_site", HERE / "site.py")
    site = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(site)
finally:
    sys.path.pop(0)


class Invalid(ValueError):
    """Bounded local reason code, with no evidence or private paths."""


def require(value, code):
    if not value:
        raise Invalid(code)


def number(n, low=0, high=2**63 - 1):
    require(type(n) is int and low <= n <= high, "numeric_range")
    return n


def fields(obj, names):
    require(type(obj) is dict and set(obj) == set(names.split()), "schema_fields")
    return obj


def identifier(text):
    return isinstance(text, str) and re.fullmatch(r"[a-z][a-z0-9-]{0,47}", text)


def hexid(text, size=64):
    return (
        isinstance(text, str)
        and len(text) == size
        and text != "0" * size
        and re.fullmatch("[0-9a-f]+", text)
    )


def canonical(value):
    return json.dumps(
        value, ensure_ascii=False, sort_keys=True, allow_nan=False, separators=(",", ":")
    ).encode()


def digest(raw):
    return hashlib.sha256(raw).hexdigest()


def parse(raw):
    def reject(_):
        raise Invalid("non_integer_json")

    return json.loads(
        raw.decode("utf-8"),
        object_pairs_hook=unique_object,
        parse_float=reject,
        parse_constant=reject,
    )


def read(path, limit=2 << 20):
    before = file_state(path)
    require(0 < before[2] <= limit, "size")
    with path.open("rb") as f:
        raw = f.read(limit + 1)
    require(before == file_state(path) and len(raw) == before[2], "input_changed")
    return raw


def checksum(path):
    before = file_state(path)
    require(before[2] > 0, "empty_artifact")
    result = site.digest(path)
    require(before == file_state(path), "input_changed")
    return result


def decode64(text, size):
    require(isinstance(text, str), "key_format")
    data = base64.b64decode(text, validate=True)
    require(
        len(data) == size and base64.b64encode(data).decode() == text and any(data), "key_format"
    )
    return data


def envelope(raw, public=None):
    """Verify the exact compact body signed by internal/pilot, never normalized aliases."""
    value = fields(parse(raw), "body signature")
    body = value["body"]
    require(isinstance(body, dict) and list(value) == ["body", "signature"], "pilot_envelope")

    def compact(v):
        return json.dumps(v, ensure_ascii=False, separators=(",", ":")).encode()

    require(raw == compact(value), "pilot_encoding")
    if public is None:
        public = decode64(body["observer"], 32)
    Ed25519PublicKey.from_public_bytes(public).verify(
        decode64(value["signature"], 64), compact(body)
    )
    return body


CORE = set("E02 E03 E04 E18 E19 E23 E24 E26 E35 E39".split())
# All P0 items preceding the E41 freeze. The rollout checker shares this
# set, so no omitted precondition can surface only after field enrollment.
P0 = {f"E{i:02}" for i in range(1, 20)} | set("E21 E22 E23 E24 E25 E26 E32 E33 E34 E35 E39".split())
FULL = set("E20 E27 E28 E29 E30 E31 E36 E37 E38 E40".split())
DAY = 86400
REGIONAL = "regional-cluster"
LIMITS = {"collector_replay": 60000, "hub_restore": 900000, "version_rollback": 900000}
CELLS = {"cross-01": ("http", "http"), "cross-02": ("ssh", "exec"), "cross-07": ("mcp", "mcp")}


def study(plan, build, alias):
    fields(plan, "version build scenario environment seed limit_seconds limit_actions cells")
    require(
        number(plan["version"]) == 1
        and plan["build"] == build
        and plan["environment"] == alias
        and isinstance(plan["scenario"], str)
        and re.fullmatch("[a-z0-9][a-z0-9-]{0,47}", plan["scenario"]),
        "plan_binding",
    )
    number(plan["seed"], 1)
    number(plan["limit_seconds"], 30, 3600)
    number(plan["limit_actions"], 1, 200)
    cells = {}
    require(isinstance(plan["cells"], list) and 1 <= len(plan["cells"]) <= 300, "study_cells")
    for row in plan["cells"]:
        fields(row, "id arm entry client cohort language target")
        key = row["id"]
        require(
            isinstance(key, str)
            and re.fullmatch("[a-z0-9][a-z0-9-]{0,47}", key)
            and key not in cells
            and row["arm"] in ("static", "single", "cross")
            and row["entry"] in ("http", "ssh", "mcp")
            and row["client"] in ("http", "exec", "pty", "mcp", "combined")
            and row["language"] in ("zh-CN", "en")
            and re.fullmatch(
                r"ordinary_script|adaptive_script|human|human_assisted|model-family-[abc]-framework-[12]",
                row["cohort"],
            ),
            "study_cell",
        )
        number(row["target"], 30, 10000)
        cells[key] = row
    for key, pair in CELLS.items():
        require(
            key in cells
            and cells[key]["arm"] == "cross"
            and (cells[key]["entry"], cells[key]["client"]) == pair,
            "missing_normal_cell",
        )
    return digest(canonical(plan)), cells


def allocation(raw, build, minimum, participants):
    rows = csv.reader(io.StringIO(raw.decode("utf-8"), newline=""), strict=True)
    require(
        next(rows, None) == "commit locale slot participant first_file second_file".split(),
        "allocation_header",
    )
    slots = {"en": set(), "zh-CN": set()}
    for row in rows:
        require(len(row) == 6, "allocation_row")
        commit, lang, slot, person, first, second = row
        require(
            commit == build
            and lang in slots
            and re.fullmatch("[1-9][0-9]{0,4}", slot)
            and int(slot) <= 10000
            and slot not in slots[lang]
            and hexid(person, 32)
            and person not in participants,
            "allocation_binding",
        )
        prefix = f"{lang}/{int(slot):02d}-"
        require(first == prefix + "1.html" and second == prefix + "2.html", "allocation_packet")
        slots[lang].add(slot)
        participants.add(person)
    require(all(len(v) >= minimum for v in slots.values()), "allocation_short")


def policy(doc, topology, binary, plan_pin, cells, allocation_pin):
    fields(
        doc,
        "binary_sha256 analyst_allocation_sha256 version topology study_plan_digest "
        "normal_risk analyst_pairs_per_locale recovery",
    )
    require(
        number(doc["version"]) == (2 if topology == REGIONAL else 1)
        and doc["topology"] == topology,
        "legacy_topology",
    )
    require(
        (doc["binary_sha256"], doc["study_plan_digest"], doc["analyst_allocation_sha256"])
        == (binary, plan_pin, allocation_pin),
        "policy_pin",
    )
    budget = fields(doc["normal_risk"], "cells minimum_tasks_per_cell max_high_alert_basis_points")
    names = budget["cells"]
    require(
        isinstance(names, list)
        and len(names) == len(set(names))
        and CELLS.keys() <= set(names) <= cells.keys(),
        "normal_cells",
    )
    minimum = number(budget["minimum_tasks_per_cell"], 400, 100000)
    bps = number(budget["max_high_alert_basis_points"], 1, 100)
    z2 = 1.959963984540054**2
    require(z2 / (minimum + z2) <= bps / 10000, "unreachable_budget")
    number(doc["analyst_pairs_per_locale"], 30, 10000)
    fields(doc["recovery"], " ".join(LIMITS))
    for name, ceiling in LIMITS.items():
        goal = fields(
            doc["recovery"][name], "max_rto_ms max_checkpoint_age_ms max_lost_acknowledged"
        )
        number(goal["max_rto_ms"], 1, ceiling)
        number(goal["max_lost_acknowledged"], 0, 0)
        if name == "collector_replay":
            require(goal["max_checkpoint_age_ms"] is None, "replay_checkpoint")
        else:
            number(goal["max_checkpoint_age_ms"], 0, 300000)


def deployment(folder, doc, alias, binary):
    fields(doc, "format site topology components receivers")
    topology = doc["topology"]
    require(
        doc["format"] == "sahara-enterprise-deployment-v2"
        and doc["site"] == alias
        and topology in ("single", "split", REGIONAL),
        "topology",
    )
    require(
        isinstance(doc["components"], list) and 1 <= len(doc["components"]) <= 256, "components"
    )
    by_role = {}
    ids = set()
    for item in doc["components"]:
        fields(item, "id role domain generation key_generation binary_sha256 config_sha256")
        role, name = item["role"], item["id"]
        require(
            identifier(name)
            and name not in ids
            and identifier(item["domain"])
            and role in ("node", "hub", "database", "replica", "gateway", "worker"),
            "component",
        )
        number(item["generation"], 1)
        number(item["key_generation"], 1)
        ids.add(name)
        by_role.setdefault(role, []).append(item)
        base = folder / "components"
        require(
            checksum(base / (name + ".bin")) == item["binary_sha256"]
            and checksum(base / (name + ".config")) == item["config_sha256"],
            "component_artifact",
        )
        if role in ("node", "hub", "worker"):
            require(item["binary_sha256"] == binary, "deployed_candidate")
    nodes = by_role.get("node", [])
    require(nodes, "no_nodes")
    if topology == REGIONAL:
        require(
            {"hub", "database", "replica", "gateway", "worker"} <= by_role.keys(),
            "cluster_components",
        )
        for role in ("hub", "worker"):
            require(len({row["domain"] for row in by_role[role]}) >= 2, "coincident_domain")
        require(
            len(by_role["database"]) == 1
            and all(r["domain"] != by_role["database"][0]["domain"] for r in by_role["replica"]),
            "coincident_domain",
        )
    else:
        require(
            set(by_role) == {"node", "hub"}
            and len(by_role["hub"]) == 1
            and len(nodes) <= (1 if topology == "single" else 20),
            "legacy_topology",
        )
    receivers = doc["receivers"]
    require(
        isinstance(receivers, list)
        and len(set(receivers)) == len(receivers)
        and all(hexid(v) for v in receivers),
        "receivers",
    )
    return len(nodes)


def pilot(raw, metadata, binary, deployed, authority, topology, nodes, now):
    p = envelope(raw)
    order = (
        "format spec created_utc observer_version observer_schema source_binding observer reviewer"
    ).split()
    require(list(p) == order, "pilot_fields")
    spec = p["spec"]
    names = (
        "format site scope topology nodes start_utc slot_seconds max_unplanned_slots "
        "max_unknown_slots max_capacity_refusals maintenance candidate_sha256 "
        "deployment_manifest_sha256 authorization_sha256"
    ).split()
    # A cluster has its own version. No implicit fallback to split or a v1 pilot.
    prefix = "sahara-enterprise-cluster" if topology == REGIONAL else "sahara-pilot"
    version = "v2" if topology == REGIONAL else "v1"
    require(
        p["format"] == f"{prefix}-plan-{version}"
        and list(spec) == names
        and spec["format"] == f"{prefix}-spec-{version}"
        and spec["topology"] == topology,
        "pilot_topology",
    )
    require(
        hexid(spec["site"], 32)
        and spec["scope"] == metadata["scope"]
        and number(spec["nodes"]) == nodes
        and spec["candidate_sha256"] == binary
        and spec["deployment_manifest_sha256"] == deployed
        and spec["authorization_sha256"] == authority
        and hexid(p["source_binding"]),
        "pilot_binding",
    )
    require(
        isinstance(p["observer_version"], str)
        and 1 <= len(p["observer_version"]) <= 64
        and number(p["observer_schema"], 1)
        and decode64(p["reviewer"], 32) != decode64(p["observer"], 32),
        "pilot_identity",
    )
    start = number(spec["start_utc"], 1, 4102444800)
    created = number(p["created_utc"], 1, now)
    require(
        start % DAY == 0
        and created < start <= created + 90 * DAY
        and number(spec["slot_seconds"]) in (300, 900),
        "pilot_time",
    )
    total = 30 * DAY // spec["slot_seconds"]
    number(spec["max_capacity_refusals"], 0, 2**52)
    last, left = 0, total
    require(
        isinstance(spec["maintenance"], list) and len(spec["maintenance"]) <= 120,
        "pilot_maintenance",
    )
    for m in spec["maintenance"]:
        require(list(m) == ["first_slot", "end_slot_exclusive"], "pilot_maintenance")
        first = number(m["first_slot"], last)
        last = number(m["end_slot_exclusive"], first + 1, total)
        left -= last - first
    require(
        number(spec["max_unplanned_slots"]) + number(spec["max_unknown_slots"]) < left,
        "pilot_budgets",
    )
    return p


def authorization(folder, auth, alias, start):
    fields(
        auth,
        "format site operator observer reviewer retention_days stop_rule_sha256 "
        "withdrawal_sha256 coverage",
    )
    require(
        auth["format"] == "sahara-enterprise-authorization-v1" and auth["site"] == alias,
        "authorization",
    )
    roles = [auth[k] for k in ("operator", "observer", "reviewer")]
    require(all(identifier(r) for r in roles) and len(set(roles)) == 3, "independent_roles")
    number(auth["retention_days"], 1)
    for name in ("stop_rule", "withdrawal"):
        require(auth[name + "_sha256"] == checksum(folder / (name + ".txt")), "boundary_policy")
    for span in fields(auth["coverage"], "authorization clock certificate monitor").values():
        require(
            isinstance(span, list)
            and len(span) == 2
            and number(span[0], 1) <= start
            and number(span[1]) >= start + 30 * DAY,
            "coverage_gap",
        )


def identify(root, now):
    raw = read(root / "candidate.json")
    m = fields(parse(raw), "format build sites scope profile enabled")
    require(
        m["format"] == "sahara-enterprise-candidate-v2"
        and hexid(m["build"], 40)
        and m["scope"] in ("synthetic", "field")
        and m["profile"] in ("scoped", "full_enterprise"),
        "candidate",
    )
    aliases = m["sites"]
    require(
        isinstance(aliases, list)
        and 1 <= len(aliases) <= 256
        and all(identifier(a) for a in aliases)
        and len(set(aliases)) == len(aliases),
        "sites",
    )
    enabled = m["enabled"]
    require(
        isinstance(enabled, list)
        and len(set(enabled)) == len(enabled)
        and all(re.fullmatch(r"E(?:0[1-9]|[1-3]\d|40|47|48)", k) for k in enabled),
        "enabled",
    )
    required = CORE | set(enabled)
    if m["profile"] == "full_enterprise":
        required |= P0 | FULL
    binary = checksum(root / "sahara.bin")
    index = {
        "format": "sahara-enterprise-identity-v2",
        "manifest_sha256": digest(raw),
        "build": m["build"],
        "binary_sha256": binary,
        "scope": m["scope"],
        "sites": {},
    }
    local, participants, codes = {}, set(), set()
    for alias in aliases:
        folder = root / alias

        def doc(name, folder=folder):
            return read(folder / (name + ".json"))

        deployed, auth, plan, pilot_raw, policy_raw = map(
            doc, ("deployment", "authorization", "plan", "pilot", "policy")
        )
        layout = parse(deployed)
        nodes = deployment(folder, layout, alias, binary)
        if layout["topology"] == REGIONAL:
            required.add("E22")
        if layout["receivers"]:
            required.add("E37")
        signed = pilot(
            pilot_raw, m, binary, digest(deployed), digest(auth), layout["topology"], nodes, now
        )
        p = signed["spec"]
        require(p["site"] not in codes, "pilot_site_reuse")
        codes.add(p["site"])
        a = parse(auth)
        authorization(folder, a, alias, p["start_utc"])
        pin, cells = study(parse(plan), m["build"], alias)
        csv_bytes = read(folder / "allocation.csv", 8 << 20)
        cutover = parse(policy_raw)
        policy(cutover, layout["topology"], binary, pin, cells, digest(csv_bytes))
        allocation(csv_bytes, m["build"], cutover["analyst_pairs_per_locale"], participants)
        index["sites"][alias] = {
            "study_plan_digest": pin,
            "policy_sha256": digest(policy_raw),
            "analyst_allocation_sha256": digest(csv_bytes),
            "pilot_plan_sha256": digest(pilot_raw),
            "deployment_manifest_sha256": digest(deployed),
            "authorization_sha256": digest(auth),
        }
        local[alias] = (layout, signed, cutover, a)
    index["required_reports"] = sorted(required)
    return index, local


def freeze(root, now, *, reports=True):
    index, local = identify(root, now)
    candidate = digest(canonical(index))
    frozen = {
        "format": "sahara-enterprise-freeze-v2" if reports else "sahara-enterprise-candidate-id-v2",
        "field_authorized": False,
        "status": "index_only",
        "candidate_sha256": candidate,
        "identity": index,
    }
    if not reports:
        return frozen, local
    evidence = {}
    for task in index["required_reports"]:
        raw = read(root / "reports" / (task + ".json"))
        result = fields(parse(raw), "format task candidate_sha256 artifact_sha256 exit_code")
        actual = checksum(root / "reports" / (task + ".evidence"))
        require(
            result["format"] == "sahara-candidate-check-v1"
            and result["task"] == task
            and result["candidate_sha256"] == candidate
            and result["artifact_sha256"] == actual
            and number(result["exit_code"]) == 0,
            "candidate_report",
        )
        require(actual not in {v["artifact_sha256"] for v in evidence.values()}, "report_reuse")
        evidence[task] = {"check_sha256": digest(raw), "artifact_sha256": actual}
    frozen["reports"] = evidence
    return frozen, local


def reviewer(root, trust, name):
    # Same detached public key and independent location rules as site.py.
    key_path = trust / (name + ".pem")
    read(key_path, 65536)
    _, key = site.review_trust(SimpleNamespace(root=root, pins=None, review_key=key_path), {})
    require(key is not None, "review_key")
    return key


def decision(directory, key, phase, alias, frozen, evidence, after, before, reviewer_id=None):
    raw = read(directory / (phase + ".json"), 65536)
    key.verify(read(directory / (phase + ".sig"), 64), raw)
    doc = fields(
        parse(raw), "format phase site index_sha256 evidence_sha256 decision reviewer reviewed_utc"
    )
    require(
        doc["format"] == "sahara-enterprise-approval-v2"
        and doc["phase"] == phase
        and doc["site"] == alias
        and doc["index_sha256"] == frozen
        and doc["evidence_sha256"] == evidence
        and doc["decision"] == "approve"
        and identifier(doc["reviewer"])
        and (reviewer_id is None or doc["reviewer"] == reviewer_id),
        "approval_binding",
    )
    number(doc["reviewed_utc"], after, before)
    return doc


def witness(folder, plan, pin, earliest, latest):
    data = read(folder / "day0.json", 24 << 10)
    body = envelope(data, decode64(plan["reviewer"], 32))
    require(
        list(body) == "format plan_sha256 day count head reviewed_utc".split()
        and body["format"] == "sahara-pilot-witness-v1"
        and body["plan_sha256"] == pin
        and body["head"] == pin
        and number(body["day"]) == 0
        and number(body["count"]) == 0,
        "day_zero_binding",
    )
    number(
        body["reviewed_utc"],
        max(earliest, plan["created_utc"]),
        min(latest, plan["spec"]["start_utc"] - 1),
    )
    return digest(data)


def exercises(layout):
    nodes = [c for c in layout["components"] if c["role"] == "node"]
    for node in nodes:
        yield "collector_replay", node, "collector_replay-" + node["id"]
    hub = next(c for c in layout["components"] if c["role"] == "hub")
    for scenario in ("hub_restore", "version_rollback", "replica_only"):
        yield scenario, hub, scenario
    if layout["topology"] == REGIONAL:
        yield (
            "writer_fence",
            next(c for c in layout["components"] if c["role"] == "database"),
            "writer_fence",
        )
        yield "application_takeover", hub, "application_takeover"


def check_extra(scenario, row, target, layout, elapsed):
    extra = row["extra"]
    if scenario == "replica_only":
        fields(extra, "replica_domain write_rejected_ms repaired_ms replica_verified_ms")
        require(
            identifier(extra["replica_domain"])
            and extra["replica_domain"] != target["domain"]
            and 0
            < number(extra["write_rejected_ms"])
            < number(extra["repaired_ms"])
            <= number(extra["replica_verified_ms"])
            <= elapsed,
            "replica_drill",
        )
    elif scenario in ("writer_fence", "application_takeover"):
        fields(extra, "successor prior_epoch accepted_epoch stale_epoch_rejected_ms accepted_ms")
        replacement = "replica" if scenario == "writer_fence" else "hub"
        require(
            any(
                c["id"] == extra["successor"]
                and c["role"] == replacement
                and c["domain"] != target["domain"]
                for c in layout["components"]
            )
            and number(extra["prior_epoch"], 1) < number(extra["accepted_epoch"])
            and 0
            < number(extra["stale_epoch_rejected_ms"])
            <= number(extra["accepted_ms"])
            <= elapsed,
            "ownership_fence",
        )
    else:
        fields(extra, "")


def exercise(folder, alias, scenario, target, layout, frozen, source, goals, after, until, unique):
    raw = read(folder / "drill.json")
    row = fields(
        parse(raw),
        "format site scenario index_sha256 run_id component generation key_generation domain "
        "fault_utc_ms checkpoint_utc_ms resume_ms audit_ms drained_ms new_ack_ms new_ack_id "
        "queue_start queue_end extra",
    )
    require(
        row["format"] == "sahara-enterprise-drill-v2"
        and row["index_sha256"] == frozen
        and row["site"] == alias
        and row["scenario"] == scenario
        and site.canonical_id(row["run_id"])
        and row["component"] == target["id"]
        and number(row["generation"]) == target["generation"]
        and number(row["key_generation"]) == target["key_generation"]
        and row["domain"] == target["domain"],
        "drill_binding",
    )
    fault = number(row["fault_utc_ms"], after * 1000, until * 1000)
    resume, audit, drained, elapsed = [
        number(row[k], 1) for k in ("resume_ms", "audit_ms", "drained_ms", "new_ack_ms")
    ]
    require(
        resume <= min(audit, drained)
        and max(audit, drained) < elapsed
        and fault + elapsed <= until * 1000,
        "recovery_order",
    )
    checkpoint = row["checkpoint_utc_ms"]
    if scenario in ("hub_restore", "version_rollback"):
        age = fault - number(checkpoint, 1, fault)
        require(age <= goals[scenario]["max_checkpoint_age_ms"], "checkpoint_over")
    else:
        age = None
        require(checkpoint is None, "checkpoint_extra")
    if scenario in goals:
        require(elapsed <= goals[scenario]["max_rto_ms"], "rto_over")
    check_extra(scenario, row, target, layout, elapsed)
    ledger, snapshot = folder / "receipts.json", folder / "control.db"
    ledger_pin, snapshot_pin = checksum(ledger), checksum(snapshot)
    version, scope, entries, pending, receipt_pin = read_receipts(ledger)
    require(
        version == 2 and scope == source and not pending and ledger_pin == receipt_pin,
        "receipt_scope",
    )
    pins = {
        "drill_sha256": digest(raw),
        "snapshot_sha256": snapshot_pin,
        "ledger_sha256": ledger_pin,
    }
    for key in (row["run_id"], snapshot_pin, ledger_pin, *entries):
        require(key not in unique, "run_reuse")
        unique.add(key)
    report = reconcile(ledger, snapshot, require_content=True)
    counts = report["counts"]
    require(
        report["status"] == "verified"
        and not report["violations"]
        and number(row["queue_start"], 1) == counts["queued"]["expected"]
        and number(row["queue_end"]) == 0
        and counts["acknowledged"]["expected"] >= 2
        and counts["refused"]["expected"] == 0
        and entries.get(row["new_ack_id"], {}).get("state") == "acknowledged"
        and (age is None or counts["checkpointed"]["expected"] > 0)
        and all(hexid(r.get("evidence_sha256")) for r in entries.values()),
        "receipt_mismatch",
    )
    verification = read(folder / "verification.json")
    pins["verification_sha256"] = digest(verification)
    ver = parse(verification)
    with center_snapshot(snapshot) as (db, schema):
        require(
            schema == 23
            and db.execute("PRAGMA quick_check").fetchone() == ("ok",)
            and not db.execute("PRAGMA foreign_key_check").fetchone(),
            "snapshot_integrity",
        )
        if source == "site":
            site.check_control(db, schema)
            site.check_verification(ver)
            site.check_coverage(db, ver)
        else:
            fields(ver, "format audit_entries retained_events encrypted_evidence")
            require(ver["format"] == "sahara-synthetic-inventory-v1", "lab_inventory")
            for field, query in (
                ("audit_entries", "SELECT count(*) FROM audit"),
                ("retained_events", "SELECT count(*) FROM events"),
                ("encrypted_evidence", "SELECT count(*) FROM event_evidence"),
            ):
                require(
                    number(ver[field], 1) == db.execute(query).fetchone()[0],
                    "inventory_count",
                )
    require(checksum(snapshot) == snapshot_pin and checksum(ledger) == ledger_pin, "drill_changed")
    return (
        {
            "rto_ms": elapsed,
            "checkpoint_age_ms": age,
            "lost_acknowledged": 0,
            "lost_durable": 0,
            "duplicate_rows": 0,
            "verified": True,
        },
        pins,
        (fault + elapsed + 999) // 1000,
    )


def drills(folder, alias, plan, frozen, source, after, until, unique):
    layout, _, policy_doc, _ = plan
    recovery_raw = read(folder / "site-recovery.json")
    recovery = fields(parse(recovery_raw), "version build environment topology source runs")
    require(
        number(recovery["version"]) == (2 if layout["topology"] == REGIONAL else 1)
        and recovery["build"] == frozen["identity"]["build"]
        and recovery["environment"] == alias
        and recovery["topology"] == layout["topology"]
        and recovery["source"] == source,
        "recovery_binding",
    )
    runs, evidence, last = {}, {}, after
    pin = digest(canonical(frozen))
    for name, target, subdir in exercises(layout):
        actual, evidence[subdir], finished = exercise(
            folder / "drills" / subdir,
            alias,
            name,
            target,
            layout,
            pin,
            source,
            policy_doc["recovery"],
            after,
            until,
            unique,
        )
        last = max(last, finished)
        if name in LIMITS and (name not in runs or actual["rto_ms"] > runs[name]["rto_ms"]):
            runs[name] = actual
    require(canonical(runs) == canonical(recovery["runs"]), "recovery_summary_differs")
    return {"recovery_sha256": digest(recovery_raw), "drills": evidence}, last


ERRORS = (
    ValueError,
    TypeError,
    KeyError,
    IndexError,
    OSError,
    InvalidSignature,
    Rejected,
    RecursionError,
    sqlite3.Error,
    csv.Error,
    OverflowError,
)


def issue(err):
    if isinstance(err, Invalid):
        return str(err)
    if isinstance(err, InvalidSignature):
        return "invalid_signature"
    return "invalid_material"


def verify_batch(root, index_file, trust, now):
    # Always recompute the frozen candidate. Signatures are over detached,
    # independently held decisions, never over a caller's "passed" flag.
    frozen, local = freeze(root, now)
    require(canonical(parse(read(index_file, 4 << 20))) == canonical(frozen), "freeze_changed")
    require(not trust.resolve().is_relative_to(root.resolve()), "trust_inside_evidence")
    pin = digest(canonical(frozen))
    lab = frozen["identity"]["scope"] == "synthetic"
    summary = {
        "format": "sahara-field-check-v2",
        "index_sha256": pin,
        "field_authorized": False,
        "sites": {},
        "pending": [],
        "violations": [],
    }
    release_at = 0
    try:
        key = reviewer(root, trust, "release")
        first = min(p["spec"]["start_utc"] for _, p, _, _ in local.values())
        created = max(p["created_utc"] for _, p, _, _ in local.values())
        review = decision(
            trust,
            key,
            "E41",
            "batch",
            pin,
            frozen["candidate_sha256"],
            created,
            min(first - 1, now),
        )
        public = key.public_bytes_raw()
        for _, p, _, auth in local.values():
            require(
                public not in (decode64(p["observer"], 32), decode64(p["reviewer"], 32))
                and review["reviewer"] not in (auth["operator"], auth["observer"]),
                "release_independence",
            )
        release_at = review["reviewed_utc"]
        summary["e41_approval_sha256"] = checksum(trust / "E41.json")
    except FileNotFoundError:
        summary["pending"].append("E41_approval_missing")
    if lab:
        summary["pending"].append("synthetic_only")
    unique = set()
    for alias, plan in local.items():
        folder = root / alias
        layout, p, _, auth = plan
        result = {"pending": [], "violations": []}
        summary["sites"][alias] = result
        pending, failed = result["pending"], result["violations"]
        try:
            until = min(now, p["spec"]["start_utc"] - 1)
            evidence, last = drills(
                folder,
                alias,
                plan,
                frozen,
                "lab" if lab else "site",
                release_at or p["created_utc"],
                until,
                unique,
            )
            result["exercise_count"] = len(evidence["drills"])
            if layout["receivers"]:
                pending.append("E37_field_receipts_required")
            if layout["topology"] == REGIONAL:
                pending.append("regional_pilot_and_site_verifier_required")
            elif not lab:
                # The existing site verifier checks the raw physical loss,
                # power loss and WAN evidence. Reject unsafe paths first.
                field = folder / "field"
                for scenario, names in site.EXHIBITS.items():
                    for name in (*site.COMMON, *names, "manifest.json", "approval.sig"):
                        file_state(field / scenario / name)
                read(trust / "witness.pem", 65536)
                identity = frozen["identity"]
                outcome = site.evaluate(
                    SimpleNamespace(
                        root=field,
                        site=alias,
                        commit=identity["build"],
                        binary_sha256=identity["binary_sha256"],
                        pins=None,
                        review_key=trust / "witness.pem",
                    )
                )
                require(outcome["status"] != "failed", "site_verifier_failed")
                if outcome["status"] != "verified":
                    pending.append("site_verifier_pending")
                for name in site.EXHIBITS:
                    manifest = parse(read(field / name / "manifest.json"))
                    require(
                        manifest["reviewer"] == auth["reviewer"]
                        and manifest["operator"] == auth["operator"]
                        and manifest["fault_ms"] >= (release_at or p["created_utc"]) * 1000,
                        "physical_review",
                    )
                    for ref in (
                        manifest["run_id"],
                        manifest["files"]["receipts.json"],
                        manifest["files"]["control.db"],
                    ):
                        require(ref not in unique, "physical_run_reuse")
                        unique.add(ref)
                    last = max(last, (manifest["reviewed_ms"] + 999) // 1000)
                evidence["site"] = digest(canonical(outcome))
            result["evidence_sha256"] = digest(canonical(evidence))
            if not release_at:
                pending.append("E41_required")
            else:
                try:
                    signer = reviewer(root, trust, "witness")
                    require(
                        signer.public_bytes_raw() not in (public, decode64(p["observer"], 32)),
                        "witness_independence",
                    )
                    rec = decision(
                        trust / alias,
                        signer,
                        "E42",
                        alias,
                        pin,
                        result["evidence_sha256"],
                        last,
                        until,
                        auth["reviewer"],
                    )
                    result["e42_approval_sha256"] = checksum(trust / alias / "E42.json")
                    last = rec["reviewed_utc"]
                except FileNotFoundError:
                    pending.append("E42_approval_missing")
            if layout["topology"] != REGIONAL:
                plan_pin = frozen["identity"]["sites"][alias]["pilot_plan_sha256"]
                try:
                    result["day0_sha256"] = witness(folder, p, plan_pin, last, until)
                except FileNotFoundError:
                    pending.append("day_zero_missing")
        except FileNotFoundError:
            pending.append("site_evidence_missing")
        except ERRORS as err:
            failed.append(issue(err))
        result["status"] = (
            "failed"
            if failed
            else "pending"
            if pending or summary["pending"]
            else "records_verified"
        )
    statuses = {row["status"] for row in summary["sites"].values()}
    require(canonical(freeze(root, now)[0]) == canonical(frozen), "freeze_changed")
    summary["status"] = (
        "failed"
        if "failed" in statuses
        else "pending"
        if "pending" in statuses
        else "records_verified"
    )
    return summary


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="mode", required=True)
    for mode in ("identify", "freeze", "check"):
        cmd = sub.add_parser(mode)
        cmd.add_argument("--root", required=True, type=Path)
        if mode == "check":
            cmd.add_argument("--index", required=True, type=Path)
            cmd.add_argument("--trust", required=True, type=Path)
    args = parser.parse_args(argv)
    now = int(time.time())
    try:
        if args.mode == "check":
            result = verify_batch(args.root, args.index, args.trust, now)
            rc = {"failed": 1, "pending": 2, "records_verified": 0}[result["status"]]
        else:
            reports = args.mode == "freeze"
            result = freeze(args.root, now, reports=reports)[0]
            require(result == freeze(args.root, now, reports=reports)[0], "freeze_changed")
            rc = 0
    except FileNotFoundError:
        result = {
            "field_authorized": False,
            "status": "pending",
            "pending": ["required_file_missing"],
        }
        rc = 2
    except ERRORS as err:
        result = {"field_authorized": False, "status": "failed", "violations": [issue(err)]}
        rc = 1
    print(canonical(result).decode())
    return rc


if __name__ == "__main__":
    sys.exit(main())
