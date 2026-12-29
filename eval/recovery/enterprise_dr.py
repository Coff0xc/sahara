"""E48 offline capacity and failback decision. Never authorizes a transfer."""

import argparse
import json
import re
import runpy
import time
from pathlib import Path

if __package__:
    from . import enterprise_gates as gates
else:
    import enterprise_gates as gates

HOME = Path(__file__).resolve().parents[2]
HA = runpy.run_path(str(HOME / "scripts/verify_regional_ha.py"))
TIERS = runpy.run_path(str(HOME / "eval/capacity/enterprise_tiers.py"))
require, number, fields = gates.require, gates.number, gates.fields
PUBLIC = {
    "health": {"registered_nodes", "healthy_nodes", "queue_age_seconds"},
    "counts": {"requests", "rejected"},
    "versions": {"actual_revision", "target_revision"},
}
RESTRICTED = ("event_payload", "identity", "case_files", "credentials", "audit_keys")


def series(folder, limit):
    TIERS["local"](folder)
    files = list(folder.iterdir())
    require(
        len(files) <= limit and all(re.fullmatch(r"round-[0-9]+\.json", p.name) for p in files),
        "round_directory",
    )
    for path in files:
        gates.file_state(path)
    return sorted(files)


def load_evidence(root, now):
    evidence = root / "regional.ndjson"
    ha_pin = gates.checksum(evidence)
    local = HA["verify"](HA["read"](evidence))
    require(ha_pin == gates.checksum(evidence), "regional_changed")
    budget = root / "budget.json"
    gates.file_state(budget)
    policy, pin = TIERS["read"](budget, 1 << 20)
    runs = series(root / "capacity", 256)
    capacity = TIERS["evaluate"](budget, runs, now=now)
    require(capacity["budget_sha256"] == pin, "budget_changed")
    source = {
        "regional_sha256": ha_pin,
        "budget_sha256": pin,
        "capacity_sha256": [r["report_sha256"] for r in capacity["rounds"]],
    }
    return local, policy, capacity, source


def decision_plan(root, policy, capacity, source, now):
    raw = gates.read(root / "request.json")
    request = fields(
        gates.parse(raw),
        "format registered_utc origin tier forecast_eps required_outage destination",
    )
    require(
        request["format"] == "sahara-resilience-request-v1"
        and request["origin"] == policy["region"]
        and request["required_outage"] in ("instance", "region")
        and request["tier"] in policy["tiers"],
        "request",
    )
    registered = number(request["registered_utc"], policy["registered_at"] + 1, now)
    require(
        all(r.get("ended_utc_ns", 0) <= registered * 10**9 for r in capacity["rounds"]),
        "capacity_after_plan",
    )
    forecast = request["forecast_eps"]
    require(
        isinstance(forecast, dict)
        and forecast.keys() == policy["sites"].keys()
        and all(gates.identifier(k) and number(v, 1) for k, v in forecast.items()),
        "forecast",
    )
    ordered = TIERS["validate"](policy, now)
    tier = request["tier"]
    permitted = capacity["highest_contiguous_numeric_tier"]
    selected = next(row for row in capacity["tiers"] if row["tier"] == tier)
    if selected["missing_or_invalid"] or "invalid_round_input" in capacity["issues"]:
        scale = "complete_capacity_evidence"
    elif (
        not permitted
        or ordered.index(tier) > ordered.index(permitted)
        or any(forecast[key] > policy["tiers"][tier][key] for key in forecast)
    ):
        scale = "compare_independent_sites_or_partitions"
    else:
        scale = "within_measured_numeric_tier"
    destination = request["destination"]
    if request["required_outage"] == "instance":
        require(destination is None, "unnecessary_destination")
    elif destination is not None:
        validate_destination(request)
    source["request_sha256"] = gates.digest(raw)
    return request, scale, gates.digest(gates.canonical(source))


def validate_destination(request):
    dest = fields(
        request["destination"],
        "region site source_members primary_writer alternate_writer until_utc max_takeover_ms "
        "max_return_ms transient_loss_limit duration_s other_regions permitted_fields",
    )
    require(
        gates.identifier(dest["region"])
        and dest["region"] != request["origin"]
        and gates.identifier(dest["site"])
        and dest["site"] not in request["forecast_eps"],
        "destination",
    )
    members = dest["source_members"]
    require(
        isinstance(members, list)
        and 2 <= len(members) <= 256
        and len(set(members)) == len(members)
        and all(gates.identifier(x) for x in members)
        and dest["primary_writer"] in members
        and gates.identifier(dest["alternate_writer"])
        and dest["alternate_writer"] not in members,
        "owner_roster",
    )
    number(dest["until_utc"], request["registered_utc"] + 1)
    for field in ("max_takeover_ms", "max_return_ms", "duration_s"):
        number(dest[field], 1)
    number(dest["duration_s"], 1, 86400)
    number(dest["transient_loss_limit"])
    require(
        isinstance(dest["other_regions"], dict) and dest["other_regions"], "comparison_required"
    )
    for region, budget in dest["other_regions"].items():
        require(
            gates.identifier(region) and region not in (request["origin"], dest["region"]),
            "comparison_region",
        )
        fields(budget, "eps p99_ms")
        number(budget["eps"], 1)
        number(budget["p99_ms"], 1)
    approved = dest["permitted_fields"]
    require(isinstance(approved, dict) and approved.keys() == PUBLIC.keys(), "state_classes")
    for name, allowed in PUBLIC.items():
        chosen = approved[name]
        require(
            isinstance(chosen, list) and len(chosen) == len(set(chosen)) and set(chosen) <= allowed,
            "restricted_field",
        )
    require(any(approved.values()), "no_approved_fields")


def release_checks(root, trust, index, pins, request, plan_pin):
    # The operator supplies hashes independently, after strict release
    # recomputation. A signed plan in the rehearsal directory is not trust.
    dest = request["destination"]
    required = set(request["forecast_eps"])
    if dest:
        required.add(dest["site"])
    require(set(pins) <= required, "unknown_site_pin")
    if not trust or not index or set(pins) != required:
        return ["independent_E46_receipts_required"]
    require(
        gates.hexid(index)
        and all(gates.hexid(x) for x in pins.values())
        and len(set(pins.values())) == len(pins),
        "release_pins",
    )
    TIERS["local"](trust)
    require(not trust.resolve().is_relative_to(root.resolve()), "trust_inside_evidence")
    registered = request["registered_utc"]
    latest = 0
    rollout_keys = set()
    try:
        for alias in sorted(required):
            key = gates.reviewer(root, trust, alias + "-rollout")
            rollout_keys.add(key.public_bytes_raw())
            reviewed = gates.decision(
                trust / alias, key, "E46", alias, index, pins[alias], 1, registered
            )
            latest = max(latest, reviewed["reviewed_utc"])
    except FileNotFoundError:
        return ["independent_E46_receipts_required"]
    if dest:
        try:
            key = gates.reviewer(root, trust, "dr-authority")
            require(key.public_bytes_raw() not in rollout_keys, "independent_destination_review")
            gates.decision(
                trust, key, "E48", request["origin"], index, plan_pin, latest, registered
            )
        except FileNotFoundError:
            return ["destination_approval_required"]
    return []


def verify_copies(copies, request):
    dest = request["destination"]
    expected = [(request["origin"], dest["region"]), (dest["region"], request["origin"])]
    require(isinstance(copies, list) and len(copies) == 2, "copy_count")
    for data, (source, target) in zip(copies, expected, strict=True):
        fields(data, "source destination classes")
        require((data["source"], data["destination"]) == (source, target), "wrong_destination")
        states = fields(data["classes"], " ".join(PUBLIC))
        for name, items in states.items():
            require(
                type(items) is dict and set(items) == set(dest["permitted_fields"][name]),
                "restricted_field",
            )
            for value in items.values():
                number(value)
        for category, high, low in (
            ("health", "registered_nodes", "healthy_nodes"),
            ("counts", "requests", "rejected"),
        ):
            values = states[category]
            if high in values and low in values:
                require(values[low] <= values[high], "impossible_counts")


def transitions(rows, dest, probes):
    home, peer = dest["primary_writer"], dest["alternate_writer"]
    members = dest["source_members"]
    require(isinstance(rows, list) and len(rows) == 6, "cut_count")
    epoch = number(rows[0]["writers"][home], 1)
    expected = (
        ("home", members, {home: epoch}),
        ("outage", [], {}),
        ("takeover", [], {peer: epoch + 1}),
        ("rejoin", members, {peer: epoch + 1}),
        ("fence", members, {}),
        ("return", members, {home: epoch + 2}),
    )
    starts = []
    for row, (name, live, owners) in zip(rows, expected, strict=True):
        fields(row, "phase at_ms online_source writers")
        require(
            row["phase"] == name
            and row["online_source"] == live
            and gates.canonical(row["writers"]) == gates.canonical(owners),
            "writer_conflict",
        )
        at = number(row["at_ms"], 0, dest["duration_s"] * 1000 - 1)
        require(at > starts[-1] if starts else at == 0, "cut_order")
        starts.append(at)
    starts.append(dest["duration_s"] * 1000)
    require(isinstance(probes, list) and len(probes) == 2, "stale_probe")
    for probe, expected_epoch, phase in zip(probes, (epoch, epoch + 1), (3, 5), strict=True):
        fields(probe, "at_ms epoch result")
        require(
            probe["result"] == "rejected"
            and number(probe["epoch"]) == expected_epoch
            and number(probe["at_ms"]) in range(starts[phase], starts[phase + 1]),
            "stale_write",
        )
    return starts


def check_site(data, rate, states, starts, seen):
    fields(data, "sent ledgers commits transient_before transient_after")
    sent = data["sent"]
    require(
        isinstance(sent, list)
        and len(sent) == starts[-1] // 1000
        and all(number(x) == rate for x in sent),
        "load_shortfall",
    )
    pin = TIERS["check_ledgers"](data["ledgers"], sum(sent))
    require(pin not in seen, "ledger_reuse")
    seen.add(pin)
    # Ordered intervals cover every acknowledged ID exactly once, at a
    # writer and generation live at the observed commit time.
    first = {}
    cursor, last = 1, 0
    total = sum(sent)
    require(isinstance(data["commits"], list), "commits")
    for row in data["commits"]:
        fields(row, "first last at_ms writer epoch readback_sha256")
        at = number(row["at_ms"], last, starts[-1] - 1)
        end = number(row["last"], cursor, min(total, rate * (at // 1000 + 1)))
        phase = max(i for i, t in enumerate(starts) if t <= at)
        require(
            number(row["first"]) == cursor
            and states[phase]["writers"].get(row["writer"]) == number(row["epoch"], 1),
            "write_outside_term",
        )
        require(
            gates.hexid(row["readback_sha256"]) and row["readback_sha256"] not in seen,
            "missing_readback",
        )
        seen.add(row["readback_sha256"])
        first.setdefault(phase, at)
        cursor, last = end + 1, at
    require(cursor == sum(sent) + 1 and {0, 2, 5} <= first.keys(), "incomplete_write_history")
    before, after = (data[name] for name in ("transient_before", "transient_after"))
    for values in (before, after):
        require(
            isinstance(values, list)
            and len(values) == len(set(values))
            and all(gates.hexid(v) for v in values),
            "transient_inventory",
        )
    require(set(after) <= set(before) and not seen.intersection(before), "transient_reuse")
    seen.update(before)
    return first[2] - starts[1], first[5] - starts[4], len(before) - len(after)


def check_others(rows, dest):
    require(
        isinstance(rows, dict) and rows.keys() == dest["other_regions"].keys(), "comparison_missing"
    )
    for name, data in rows.items():
        fields(data, "offered confirmed errors latency_ms")
        limit = dest["other_regions"][name]
        expected = [limit["eps"]] * dest["duration_s"]
        require(
            all(
                gates.canonical(data[key]) == gates.canonical(expected)
                for key in ("offered", "confirmed")
            )
            and number(data["errors"]) == 0,
            "peer_impact",
        )
        hist = TIERS["histogram"](data["latency_ms"], sum(expected))
        require(TIERS["percentile"](hist, 99) <= limit["p99_ms"], "peer_latency")


def trial(row, request, plan_pin, now, seen):
    fields(
        row, "format plan_sha256 run_id started_ms states stale_probes sites other_regions copies"
    )
    require(
        row["format"] == "sahara-region-loss-rehearsal-v1"
        and row["plan_sha256"] == plan_pin
        and gates.site.canonical_id(row["run_id"])
        and row["run_id"] not in seen,
        "trial_binding",
    )
    seen.add(row["run_id"])
    dest = request["destination"]
    started = number(row["started_ms"], request["registered_utc"] * 1000 + 1)
    ended = started + dest["duration_s"] * 1000
    require(ended <= min(now, dest["until_utc"]) * 1000, "trial_window")
    starts = transitions(row["states"], dest, row["stale_probes"])
    verify_copies(row["copies"], request)
    check_others(row["other_regions"], dest)
    require(
        isinstance(row["sites"], dict) and row["sites"].keys() == request["forecast_eps"].keys(),
        "site_missing",
    )
    observations = [
        check_site(row["sites"][site], eps, row["states"], starts, seen)
        for site, eps in request["forecast_eps"].items()
    ]
    takeover = max(r[0] for r in observations)
    restored = max(r[1] for r in observations)
    loss = sum(r[2] for r in observations)
    require(takeover <= dest["max_takeover_ms"] and restored <= dest["max_return_ms"], "rto_over")
    require(loss <= dest["transient_loss_limit"], "transient_loss_over")
    return {
        "started_ms": started,
        "ended_ms": ended,
        "takeover_ms": takeover,
        "return_ms": restored,
        "transient_missing": loss,
        "first_epoch": next(iter(row["states"][0]["writers"].values())),
    }


def evaluate(root, trust=None, index=None, pins=None, now=None):
    now = int(time.time()) if now is None else now
    root = TIERS["local"](root)
    ha, policy, capacity, source = load_evidence(root, now)
    request, scale, plan_pin = decision_plan(root, policy, capacity, source, now)
    result = {
        "format": "sahara-dr-decision-v1",
        "source_kind": policy["kind"],
        "plan_sha256": plan_pin,
        "regional_rehearsal": ha,
        "numeric_tier": capacity["highest_contiguous_numeric_tier"],
        "tier_results": capacity["tiers"],
        "scale_action": scale,
        "rounds": [],
        "local_recovery_only": True,
        "field_authorized": False,
        "transfer_enabled": False,
        "evidence_limits": sorted(
            set(capacity["issues"])
            | {
                "E23_loopback_only",
                "E46_strict_recomputation_not_performed",
                "no_cross_region_authorization",
            }
        ),
        "excluded_classes": list(RESTRICTED),
    }
    pending = release_checks(root, trust, index, pins or {}, request, plan_pin)
    if not ha["within_120s"]:
        pending.append("local_recovery_over_budget")
    if scale != "within_measured_numeric_tier":
        pending.append(scale)
    destination = request["destination"]
    if request["required_outage"] == "instance":
        result["recommendation"] = "defer_no_regional_requirement"
    elif destination is None:
        result["recommendation"] = "defer_no_authorized_destination"
        pending.append("destination_absent")
    else:
        result["recommendation"] = "local_recovery_only"
        if now >= destination["until_utc"]:
            pending.append("destination_approval_expired")
        rounds = result["rounds"]
        seen = set()
        for path in series(root / "trials", 64):
            data = gates.read(path, 32 << 20)
            reading = trial(gates.parse(data), request, plan_pin, now, seen)
            reading["input_sha256"] = gates.digest(data)
            rounds.append(reading)
        rounds.sort(key=lambda v: v["started_ms"])
        for first, second in zip(rounds, rounds[1:], strict=False):
            require(
                first["ended_ms"] <= second["started_ms"]
                and first["first_epoch"] + 2 <= second["first_epoch"],
                "overlap_or_epoch_regression",
            )
        if len(rounds) < 3:
            pending.append("three_independent_rounds_required")
        if not pending:
            result["recommendation"] = "independent_review_of_local_rehearsal_only"
    result["pending"] = pending
    result["status"] = "blocked" if pending else "deferred" if destination is None else "lab_only"
    return result


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--root", required=True, type=Path)
    parser.add_argument("--trust", type=Path)
    parser.add_argument("--index-sha256")
    parser.add_argument("--site-evidence", action="append", default=[], metavar="SITE=SHA256")
    args = parser.parse_args(argv)
    try:
        pins = {}
        for value in args.site_evidence:
            alias, sep, sha = value.partition("=")
            require(
                sep and gates.identifier(alias) and alias not in pins and gates.hexid(sha),
                "site_pin",
            )
            pins[alias] = sha
        result = evaluate(args.root, args.trust, args.index_sha256, pins)
        code = 2 if result["pending"] else 0
    except FileNotFoundError:
        result = {"status": "blocked", "pending": ["required_file_missing"]}
        code = 2
    except (*gates.ERRORS, AttributeError) as error:
        result = {"status": "failed", "violations": [gates.issue(error)]}
        code = 1
    result.update(field_authorized=False, transfer_enabled=False, local_recovery_only=True)
    print(json.dumps(result, sort_keys=True))
    return code


if __name__ == "__main__":
    raise SystemExit(main())
