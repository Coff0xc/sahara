#!/usr/bin/env python3
"""Recalculate E24 tier evidence offline. No deployment or approval is possible."""

import argparse
import json
import re
import runpy
import sys
import time
from collections import Counter
from itertools import pairwise
from pathlib import Path

E19 = runpy.run_path(str(Path(__file__).resolve().with_name("enterprise_reconcile.py")))
LEGACY = E19["LEGACY"]
count, require, digest = E19["count"], E19["require"], E19["digest"]
INVALID = E19["INVALID"]
MODES = ("original", "optimized", "regional")
PHASES = (("steady", 3600, 1), ("burst", 300, 2), ("recovery", 1800, 1))
DURATION = sum(length for _, length, _ in PHASES)
SERIES = ("sent", "durable", "acked", "pending", "peak", "readers", "reads")
BUDGET = "sahara-e24-budget-v1"
REPORT = "sahara-e24-round-v1"


def keys(obj, names):
    require(type(obj) is dict and obj.keys() == set(names))
    return obj


def identifier(value):
    require(type(value) is str and re.fullmatch("[a-z0-9][a-z0-9_-]{0,63}", value))
    return value


def local(path):
    path = Path(path)
    require(not str(path).startswith(("//", "\\\\")) and ".." not in path.parts)
    path = path.absolute()
    if sys.platform == "win32":
        import ctypes

        require(ctypes.windll.kernel32.GetDriveTypeW(path.anchor) in (3, 6))
    for part in (*reversed(path.parents), path):
        require(not part.is_symlink() and not getattr(part, "is_junction", lambda: False)())
    return path


def read(path, limit):
    raw = LEGACY["read"](local(path), limit)
    return E19["decode"](raw), digest(raw)


def positive(obj, names):
    for name in names:
        require(count(obj[name]) > 0)


def validate(plan, now):
    keys(
        plan,
        (
            "format",
            "kind",
            "region",
            "currency",
            "registered_at",
            "profiles",
            "affected_site",
            "sites",
            "tiers",
            "limits",
        ),
    )
    require(plan["format"] == BUDGET and plan["kind"] in ("synthetic", "lab"))
    identifier(plan["region"])
    require(re.fullmatch("[A-Z]{3}", plan["currency"]))
    require(0 < count(plan["registered_at"]) <= now)
    for profile in keys(plan["profiles"], MODES).values():
        for value in keys(profile, ("binary_sha256", "environment_sha256")).values():
            E19["require_digest"](value)
    fields = (
        "peak_eps",
        "queue_events",
        "storage_bytes",
        "reserve_bytes",
        "cost_limit_micros_per_million",
        "min_fallback_requests",
        "min_replay_requests",
    )
    limits = keys(plan["limits"], fields)
    positive(limits, fields)
    require(limits["storage_bytes"] > limits["reserve_bytes"])
    sites, tiers = plan["sites"], plan["tiers"]
    require(type(sites) is dict and 2 <= len(sites) <= 64)
    require(plan["affected_site"] in sites)
    require(type(tiers) is dict and 1 <= len(tiers) <= 16)
    fields = (
        "event_bytes",
        "retention_days",
        "readers",
        "reads_per_second",
        "queue_events",
        "p95_ms",
        "p99_ms",
        "read_p99_ms",
        "recovery_seconds",
        "cost_limit_micros_per_million",
    )
    for site, b in sites.items():
        identifier(site)
        keys(b, (*fields, "queue_id"))
        identifier(b["queue_id"])
        positive(b, fields)
        require(b["readers"] >= 5 and b["reads_per_second"] >= b["readers"])
        require(b["p95_ms"] <= 1000 and b["p95_ms"] <= b["p99_ms"] <= 3000)
        require(b["recovery_seconds"] <= 600)
    require(len({b["queue_id"] for b in sites.values()}) == len(sites))
    for tier, rates in tiers.items():
        identifier(tier)
        positive(keys(rates, sites), sites)
    ordered = sorted(tiers, key=lambda name: sum(tiers[name].values()))
    for low, high in pairwise(ordered):
        require(all(tiers[low][s] <= tiers[high][s] for s in sites) and tiers[low] != tiers[high])
    return ordered


def quotas(plan, tier):
    quotas = {}
    for name, b in plan["sites"].items():
        rate = plan["tiers"][tier][name]
        # Lower bound only. No WAL, indexes, backups or compression assumed.
        payload = (rate * (86400 * b["retention_days"] + 300) + b["queue_events"]) * b[
            "event_bytes"
        ]
        quotas[name] = dict(
            steady_eps=rate,
            peak_eps=2 * rate,
            queue_id=b["queue_id"],
            queue_events=b["queue_events"],
            payload_floor_bytes=payload,
        )
    limits, issues = plan["limits"], []
    for key in ("peak_eps", "queue_events"):
        if sum(q[key] for q in quotas.values()) > limits[key]:
            issues.append("overcommitted_" + key)
    if (
        sum(q["payload_floor_bytes"] for q in quotas.values()) + limits["reserve_bytes"]
        > limits["storage_bytes"]
    ):
        issues.append("insufficient_retention_space")
    return quotas, issues


def histogram(points, expected):
    # Exact integer millisecond bins, never averaged percentiles.
    require(type(points) is list and len(points) <= 100000)
    hist, previous = Counter(), -1
    for ms, number in points:
        require(count(ms) > previous and count(number) > 0)
        hist[ms], previous = number, ms
    require(sum(hist.values()) == expected)
    return hist


def percentile(hist, p):
    rank = (sum(hist.values()) * p + 99) // 100
    for ms in sorted(hist):
        rank -= hist[ms]
        if rank <= 0:
            return ms
    return None


def unit_cost(micros, n):
    return (micros * 1000000 + n - 1) // n if n else None


def phase(data, name, seconds, factor, rate, budget, initial, failures, affected):
    keys(
        data,
        (
            *SERIES,
            "event_bytes",
            "rejected",
            "failed",
            "read_errors",
            "enqueue_ack_ms",
            "read_ms",
            "cost_micros",
        ),
    )
    target = factor * rate

    def flag(problem):
        failures.add(name + "." + problem)

    for key in SERIES:
        series = data[key]
        require(type(series) is list and len(series) == seconds)
        for n in series:
            count(n)
    sent, durable, acked, pending, peak, readers, reads = (data[key] for key in SERIES)
    total, admitted, confirmed = sum(sent), sum(durable), sum(acked)
    shortfall = sum(max(0, target - n) for n in sent)
    if shortfall:
        flag("underfed")
    if max(sent) > target:
        flag("different_rate")
    if count(data["event_bytes"]) < total * budget["event_bytes"]:
        flag("event_bytes_underfed")
    if min(readers) < budget["readers"] or min(reads) < budget["reads_per_second"]:
        flag("query_underfed")
    if count(data["rejected"]) or count(data["failed"]) or count(data["read_errors"]):
        flag("refusal_or_failure")
    previous = initial
    for offered, written, accepted, depth, high in zip(
        sent, durable, acked, pending, peak, strict=True
    ):
        if written != offered or previous + written != accepted + depth:
            flag("queue_conservation")
        if not max(previous, depth, int(written > 0)) <= high <= previous + written:
            flag("inconsistent_peak")
        previous = depth
    if max(peak) > budget["queue_events"]:
        flag("queue_quota_exceeded")
    ack_hist = histogram(data["enqueue_ack_ms"], admitted)
    read_hist = histogram(data["read_ms"], sum(reads))
    p95, p99, r99 = percentile(ack_hist, 95), percentile(ack_hist, 99), percentile(read_hist, 99)
    if (name == "steady" or not affected) and (
        not ack_hist or p95 > budget["p95_ms"] or p99 > budget["p99_ms"]
    ):
        flag("ack_latency")
    if r99 is None or r99 > budget["read_p99_ms"]:
        flag("read_latency")
    if count(data["cost_micros"]) == 0:
        flag("cost_missing")
    return dict(
        target_eps=target,
        seconds=seconds,
        sent=total,
        durable=admitted,
        confirmed=confirmed,
        actual_eps=total / seconds,
        target_shortfall=shortfall,
        p95_ms=p95,
        p99_ms=p99,
        read_p99_ms=r99,
        max_pending=max(peak),
        final_pending=previous,
        cost_micros=data["cost_micros"],
    ), ack_hist


def check_ledgers(ledgers, sent):
    # Each ledger exports sorted, unmerged or merged inclusive intervals of
    # unique test sequence IDs plus its independently computed content digest.
    hashes = set()
    for ledger in keys(ledgers, ("sent", "durable", "confirmed", "committed")).values():
        keys(ledger, ("ranges", "content_sha256"))
        hashes.add(E19["require_digest"](ledger["content_sha256"]))
        expected = 1
        require(type(ledger["ranges"]) is list)
        for start, end in ledger["ranges"]:
            require(count(start) == expected <= count(end))
            expected = end + 1
        require(expected == sent + 1)
    require(len(hashes) == 1 and sent > 0)
    return hashes.pop()


def site_result(data, budget, rate, histograms, affected):
    issues = set()
    result = {"phases": {}}
    stage = "registration"
    try:
        keys(
            data,
            (
                "queue_id",
                "queue_events",
                "seed_sessions",
                "seed_encrypted_evidence",
                "phases",
                "ledgers",
            ),
        )
        require(
            data["queue_id"] == budget["queue_id"]
            and count(data["queue_events"]) == budget["queue_events"]
        )
        if min(count(data["seed_sessions"]), count(data["seed_encrypted_evidence"])) < 100000:
            issues.add("insufficient_seed_history")
        pending = 0
        phases = keys(data["phases"], (name for name, _, _ in PHASES))
        for name, seconds, factor in PHASES:
            stage = name
            summary, hist = phase(
                phases[name], name, seconds, factor, rate, budget, pending, issues, affected
            )
            result["phases"][name] = summary
            histograms[name].update(hist)
            pending = summary["final_pending"]
        baseline = phases["steady"]["pending"][-1]
        depths = [phases["burst"]["pending"][-1], *phases["recovery"]["pending"]]
        # A transient dip followed by a new backlog is not sustained recovery.
        restored = max((i + 1 for i, n in enumerate(depths) if n > baseline), default=0)
        result["baseline_pending"] = baseline
        result["recovered_after_seconds"] = restored if restored < len(depths) else None
        if restored > budget["recovery_seconds"]:
            issues.add("recovery_over_budget")
        rows = result["phases"].values()
        sent = sum(r["sent"] for r in rows)
        confirmed = sum(r["confirmed"] for r in rows)
        if pending or confirmed != sent:
            issues.add("final_gap")
        cost = sum(r["cost_micros"] for r in rows)
        result.update(
            sent=sent,
            confirmed=confirmed,
            cost_micros=cost,
            cost_micros_per_million=unit_cost(cost, confirmed),
        )
        if cost * 1000000 > confirmed * budget["cost_limit_micros_per_million"]:
            issues.add("cost_over_budget")
        try:
            result["content_sha256"] = check_ledgers(data["ledgers"], sent)
        except INVALID:
            issues.add("ledger_gaps_duplicates_or_content_mismatch")
    except INVALID:
        issues.add("missing_or_invalid_site_evidence")
        result["invalid_stage"] = stage
    return dict(result, issues=sorted(issues))


def check_overlay(data, mode, plan):
    fields = (
        "affected_site",
        "fallback_requests",
        "fallback_completed",
        "replay_requests",
        "replay_confirmed",
        "expired_writes",
        "duplicate_effects",
    )
    keys(data, (*fields, "exit") if mode == "regional" else fields)
    require(data["affected_site"] == plan["affected_site"])
    require(
        count(data["fallback_requests"])
        == count(data["fallback_completed"])
        >= plan["limits"]["min_fallback_requests"]
    )
    require(
        count(data["replay_requests"])
        == count(data["replay_confirmed"])
        >= plan["limits"]["min_replay_requests"]
    )
    require(count(data["expired_writes"]) == count(data["duplicate_effects"]) == 0)
    if mode == "regional":
        event = keys(data["exit"], ("apis", "workers", "instance", "exit_s", "ready_s"))
        for role in ("apis", "workers"):
            ids = event[role]
            require(
                type(ids) is list and len(ids) >= 2 and len(set(map(identifier, ids))) == len(ids)
            )
        require(set(event["apis"]).isdisjoint(event["workers"]))
        require(event["instance"] in event["apis"] + event["workers"])
        require(3600 <= count(event["exit_s"]) < 3900)
        require(0 < count(event["ready_s"]) - event["exit_s"] <= 120)


def aggregate(sites, histograms):
    # Site failures are always reported separately. A fast site cannot cancel
    # a slow one by lowering the pooled percentile.
    curve = {}
    for name, seconds, _ in PHASES:
        rows = [r["phases"][name] for r in sites.values()]
        hist = histograms[name]
        sent = sum(r["sent"] for r in rows)
        curve[name] = dict(
            sent=sent,
            seconds=seconds,
            actual_eps=sent / seconds,
            p95_ms=percentile(hist, 95),
            p99_ms=percentile(hist, 99),
        )
    confirmed = sum(r["confirmed"] for r in sites.values())
    cost = sum(r["cost_micros"] for r in sites.values())
    return dict(
        curve=curve,
        confirmed=confirmed,
        cost_micros=cost,
        cost_micros_per_million=unit_cost(cost, confirmed),
    )


def inspect_round(path, index, plan, plan_hash, now):
    out = dict(index=index, report_sha256=None, failures=[], sites={})
    problems = out["failures"]
    try:
        row, out["report_sha256"] = read(path, 64 << 20)
        keys(
            row,
            (
                "format",
                "kind",
                "budget_sha256",
                "tier",
                "mode",
                "run_id",
                "profile",
                "started_at",
                "ended_at",
                "sites",
                "overlay",
                "free_bytes",
            ),
        )
        require(row["format"] == REPORT and row["kind"] == plan["kind"])
        tier, mode = row["tier"], row["mode"]
        require(tier in plan["tiers"] and mode in MODES)
        out.update(tier=tier, mode=mode, run_id=identifier(row["run_id"]))
        if row["budget_sha256"] != plan_hash or row["profile"] != plan["profiles"][mode]:
            problems.append("unbound_budget_or_profile")
        start, end = count(row["started_at"]), count(row["ended_at"])
        if not plan["registered_at"] < start < end <= now or end - start != DURATION:
            problems.append("invalid_interval")
        else:
            out.update(started_utc_ns=start * 10**9, ended_utc_ns=end * 10**9)
        try:
            check_overlay(row["overlay"], mode, plan)
            out["overlay"] = row["overlay"]
        except INVALID:
            problems.append("missing_or_failed_overlay")
        free = row["free_bytes"]
        require(type(free) is list and len(free) == DURATION)
        out["min_free_bytes"] = min(map(count, free))
        if max(free) > plan["limits"]["storage_bytes"]:
            problems.append("invalid_storage_reading")
        if out["min_free_bytes"] < plan["limits"]["reserve_bytes"]:
            problems.append("storage_below_reserve")
        supplied = row["sites"]
        require(type(supplied) is dict)
        if set(supplied) != set(plan["sites"]):
            problems.append("site_set_mismatch")
        hist = {name: Counter() for name, _, _ in PHASES}
        for site, b in plan["sites"].items():
            result = site_result(
                supplied.get(site),
                b,
                plan["tiers"][tier][site],
                hist,
                site == plan["affected_site"],
            )
            out["sites"][site] = result
        if all("confirmed" in s for s in out["sites"].values()):
            out.update(aggregate(out["sites"], hist))
            if (
                out["cost_micros"] * 1000000
                > out["confirmed"] * plan["limits"]["cost_limit_micros_per_million"]
            ):
                problems.append("regional_cost_over_budget")
            # Ignore renamed files, changed IDs, cost and timestamps when
            # detecting a copied per-second trace.
            traces = {
                site: [{k: supplied[site]["phases"][n][k] for k in SERIES} for n, _, _ in PHASES]
                for site in plan["sites"]
            }
            out["_timeline"] = digest(json.dumps(traces, sort_keys=True).encode())
            out["max_sampled_backlog"] = max(
                sum(depths)
                for n, _, _ in PHASES
                for depths in zip(
                    *(supplied[s]["phases"][n]["pending"] for s in plan["sites"]), strict=True
                )
            )
    except INVALID:
        problems.append("missing_or_invalid_round")
    return out


def independence(rounds):
    LEGACY["independence"](rounds)
    seen = {}
    for run in rounds:
        if not run.get("run_id"):
            continue
        identities = [("reused_run_id", run["run_id"])]
        identities += [
            ("reused_ledger", s["content_sha256"])
            for s in run["sites"].values()
            if s.get("content_sha256")
        ]
        for key in identities:
            if key in seen:
                for entry in (seen[key], run):
                    if key[0] not in entry["failures"]:
                        entry["failures"].append(key[0])
            seen[key] = run


def evaluate_tier(plan, tier, rounds):
    proposed, quota_issues = quotas(plan, tier)
    limits = {
        "cost_over_budget",
        "read_latency",
        "ack_latency",
        "queue_quota_exceeded",
        "recovery_over_budget",
        "regional_cost_over_budget",
        "storage_below_reserve",
    }
    gaps, triggers = set(), set(quota_issues)
    comparison = {}
    for mode in MODES:
        selected = [r for r in rounds if r.get("tier") == tier and r.get("mode") == mode]
        if len(selected) < LEGACY["MIN_RUNS"]:
            gaps.add(mode + ".insufficient_rounds")
        comparison[mode] = [r["index"] for r in selected]
        for run in selected:
            items = [(None, k) for k in run["failures"]]
            items.extend((s, k) for s, result in run["sites"].items() for k in result["issues"])
            for site, issue in items:
                reason = ".".join(x for x in (mode, site, issue) if x)
                if issue.split(".")[-1] not in limits:
                    gaps.add(reason)
                elif mode == "regional":
                    triggers.add(reason)
    return dict(
        tier=tier,
        proposed_quotas=proposed,
        comparison_rounds=comparison,
        missing_or_invalid=sorted(gaps),
        scale_triggers=sorted(triggers),
        action="complete_evidence_and_retest"
        if gaps
        else "reduce_or_isolate_and_retest"
        if triggers
        else "independent_review_only",
    )


def evaluate(plan_path, reports, e19=(), now=None):
    now = int(time.time()) if now is None else now
    plan, plan_hash = read(plan_path, 1 << 20)
    order = validate(plan, now)
    require(len(reports) <= 256)
    rounds = [inspect_round(path, i, plan, plan_hash, now) for i, path in enumerate(reports, 1)]
    independence(rounds)
    tiers = [evaluate_tier(plan, name, rounds) for name in order]
    issues = ["E22_multi_instance_evidence_not_verified", "E23_failover_evidence_not_verified"]
    if plan["kind"] == "synthetic":
        issues.append("synthetic_only")
    if any("missing_or_invalid_round" in r["failures"] for r in rounds):
        issues.append("invalid_round_input")
    previous = None
    if e19:
        previous = E19["reconcile"]([local(path) for path in e19])
    if not previous or not previous["measurement_complete"]:
        issues.append("E19_measurement_incomplete")
    candidate = None
    if "invalid_round_input" not in issues:
        for item in tiers:
            if item["action"] != "independent_review_only":
                break
            candidate = item["tier"]
    return dict(
        format="sahara-e24-recalculation-v1",
        status="development",
        kind=plan["kind"],
        region=plan["region"],
        currency=plan["currency"],
        budget_sha256=plan_hash,
        capacity_approved=False,
        specification_tiers=[],
        issues=issues,
        highest_contiguous_numeric_tier=candidate,
        tiers=tiers,
        rounds=rounds,
        e19=previous,
    )


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("budget", type=Path)
    parser.add_argument("rounds", type=Path, nargs="*")
    parser.add_argument(
        "--e19", type=Path, action="append", default=[], help="local legacy report or folder"
    )
    args = parser.parse_args(argv)
    try:
        result = evaluate(args.budget, args.rounds, args.e19)
    except INVALID:
        result = dict(
            status="invalid_input", capacity_approved=False, issues=["invalid_budget_or_input"]
        )
    json.dump(result, sys.stdout, ensure_ascii=False, allow_nan=False, indent=2)
    print()
    # An arithmetically consistent curve is not a capacity acceptance.
    return (
        2 if result["status"] == "invalid_input" or "invalid_round_input" in result["issues"] else 1
    )


if __name__ == "__main__":
    sys.exit(main())
