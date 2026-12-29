#!/usr/bin/env python3
"""Reconcile one or more local productionReport JSON files for E19.

Use report.json or its containing folder as each argument. Preserve the
original report, status.json and optional shell-exit together. The output is
a diagnostic, including all failed rounds. No binary or load runner starts.

Exit 1 identifies incomplete measurements, 2 malformed reports. The existing
generator has one shared duration (at most five minutes) and no continuous
arrivals during recovery, so its reports cannot certify the E19 workload.
E24 approval remains a separate process.
"""

import argparse
import hashlib
import json
import math
import re
import runpy
import sys
import time
from pathlib import Path

# Reuse the frozen, read-only single-drill and multi-round evidence checks.
# They are Python modules executed under a non-__main__ name. No CLI starts.
LEGACY = runpy.run_path(str(Path(__file__).resolve().with_name("summarize-acceptance.py")))
RUNNER = LEGACY["RUNNER"]
count, metric, require = (LEGACY[k] for k in ("count", "metric", "require"))
INVALID = LEGACY["INVALID"] + (AttributeError, ZeroDivisionError)
PROFILES = {"steady": (50, 1800), "burst": (175, 30), "after_burst": (50, 600)}
OUTCOMES = ("confirmed", "client_queue_full", "retryable_rejections", "other_failures")
COUNTERS = (
    "ingest_items",
    "ingest_groups",
    "ingest_wait_nanoseconds",
    "write_starts",
    "write_mutex_nanoseconds",
    "write_begin_nanoseconds",
    "write_apply_nanoseconds",
    "write_manifest_nanoseconds",
    "write_commit_attempts",
    "write_commit_nanoseconds",
    "replica_refusals",
    "checkpoint_errors",
)
RECOVERY_COUNTS = (
    "confirmed_before_recovery",
    "in_flight_at_fault",
    "in_flight_confirmed",
    "durably_queued",
    "durably_queued_after_restart",
    "replayed",
    "deliberate_duplicate_replays",
    "lost_acknowledged",
    "lost_durable",
    "duplicate_rows",
    "unexpected_or_mismatched_rows",
    "outage_before_restore_ms",
    "restore_started_to_reconciled_ms",
    "outage_to_reconciled_ms",
    "replay_ms",
)
# productionReport has no fields proving these. A client queue, three poll
# loops or an acknowledged request are not substitutes for these boundaries.
UNOBSERVED = (
    "hardware_and_network_profile",
    "event_size_distribution",
    "five_investigator_workload",
    "durable_enqueue_to_ack_p95_p99",
    "server_visibility",
    "triage_completion",
    "receiver_completion",
    "pre_burst_and_recovery_durable_backlog",
    "continuous_input_during_replay",
    "cost_per_million",
    "individual_latency_samples",
)


def decode(raw):
    def reject(_):
        raise ValueError("nonfinite number")

    result = json.loads(raw, object_pairs_hook=RUNNER["unique_keys"], parse_constant=reject)
    require(isinstance(result, dict))
    return result


def digest(value):
    return hashlib.sha256(value).hexdigest()


def require_digest(value):
    require(isinstance(value, str) and re.fullmatch("[0-9a-f]{64}", value))
    return value


def inspect_timeline(phase, seconds, result):
    rate = count(phase["offered_per_second"])
    history = phase["by_second"]
    peaks = phase["client_queue_peak_by_second"]
    require(isinstance(history, list) and len(history) == (phase["offered"] + rate - 1) // rate)
    require(isinstance(peaks, list) and len(peaks) == len(history))
    totals = dict.fromkeys((*OUTCOMES, "not_dispatched"), 0)
    max_bucket_p99 = dict.fromkeys(LEGACY["STAGES"], 0)
    offered = 0
    for i, row in enumerate(history):
        n = count(row["offered"])
        require(count(row["second"]) == i and n == min(rate, phase["offered"] - offered))
        require(
            count(row["queue_peak"]) == count(peaks[i]) <= count(phase["client_queue_capacity"])
        )
        require(sum(count(row[key]) for key in totals) == n)
        for key in totals:
            totals[key] += row[key]
        offered += n
        dispatch = n - row["not_dispatched"]
        for key in (*LEGACY["STAGES"], "scheduled_to_ack"):
            expected = row["confirmed"]
            if key == "dispatch_lag":
                expected = dispatch
            elif key == "queue_wait":
                expected = dispatch - row["client_queue_full"]
            point = row[key]
            require(count(point["n"]) == expected)
            require(metric(point["p99_ms"]) <= metric(point["max_ms"]))
            if expected == 0:
                require(point["max_ms"] == 0)
            elif key in max_bucket_p99:
                max_bucket_p99[key] = max(point["p99_ms"], max_bucket_p99[key])
    require(offered == phase["offered"] and all(totals[k] == phase[k] for k in OUTCOMES))
    result["not_dispatched"] = totals["not_dispatched"]
    result["generator_unsent"] = totals["not_dispatched"] + totals["client_queue_full"]
    result["worker_started"] = offered - result["generator_unsent"]
    result["client_queue_peak"] = max(peaks)
    # Never average per-second percentiles or present them as global P99.
    result["worst_bucket_p99_ms"] = {
        k: v for k, v in max_bucket_p99.items() if any(row[k]["n"] for row in history)
    }
    acks = phase["acks_by_second"]
    elapsed = seconds + metric(phase["drain_ms"]) / 1000
    require(isinstance(acks, list) and len(history) <= len(acks) <= int(elapsed) + 1)
    cumulative = eligible = 0
    for i, value in enumerate(acks):
        if i < len(history):
            eligible += history[i]["confirmed"]
        cumulative += count(value)
        require(cumulative <= eligible)
    require(cumulative == phase["confirmed"])
    result["acknowledged_after_scheduled_buckets"] = sum(acks[len(history) :])


def inspect_counters(phase, seconds):
    # These are lifetime counter deltas between actual scrapes. They are not
    # a transaction count for the entire load phase or an ACK ledger.
    LEGACY["check_samples"](phase, seconds * 1000 + metric(phase["drain_ms"]))
    points = phase["reads"]["metrics"]["samples"]
    first, last = points[0], points[-1]
    result = {
        "first_offset_ms": first["offset_ms"],
        "last_offset_ms": last["offset_ms"],
        "samples": len(points),
        "deltas": {},
    }
    for name in COUNTERS:
        key = "sahara_control_" + name + "_total"
        result["deltas"][name] = count(last["counters"][key] - first["counters"][key])
    return result


def inspect_phase(phase, seconds, workers):
    name = phase["name"]
    target_rate, target_seconds = PROFILES[name]
    required = target_rate * target_seconds
    rate, offered = count(phase["offered_per_second"]), count(phase["offered"])
    require(rate > 0 and offered > 0 and offered == round(seconds * 10**9) * rate // 10**9)
    counts = {k: count(phase[k]) for k in OUTCOMES}
    known = sum(counts.values())
    require(known <= offered)
    # A failed item may have failed before send, on transport, or after HTTP
    # completion during ledger recording. Do not label it definitely sent.
    minimum_sent = counts["confirmed"] + counts["retryable_rejections"]
    ack = counts["confirmed"]
    result = {
        "name": name,
        "target_eps": target_rate,
        "target_seconds": target_seconds,
        "target_events": required,
        "scheduled_eps": rate,
        "scheduled_seconds": seconds,
        "scheduled": offered,
        **counts,
        "unclassified_by_phase_totals": offered - known,
        "not_dispatched": None,
        "generator_unsent": None,
        "worker_started": None,
        "reported_send_lower_bound": minimum_sent,
        "unconfirmed": offered - ack,
        "target_input_shortfall_at_lower_bound": max(0, required - minimum_sent),
        "target_confirmation_shortfall": max(0, required - ack),
        "issues": [],
    }
    issues = result["issues"]
    if rate != target_rate or seconds != target_seconds:
        issues.append("different_load_profile")
    if (
        rate < target_rate
        or seconds < target_seconds
        or offered < required
        or minimum_sent < required
    ):
        issues.append("insufficient_proven_input")
    if counts["client_queue_full"]:
        issues.append("client_queue_overflow")
    if counts["retryable_rejections"]:
        issues.append("server_retryable_refusals")
    if counts["other_failures"]:
        issues.append("failed_with_unknown_delivery")
    if ack < offered:
        issues.append("unconfirmed_arrivals")
    try:
        inspect_timeline(phase, seconds, result)
        if result["not_dispatched"]:
            issues.append("not_dispatched")
        require(count(phase["client_queue_capacity"]) == workers * 4)
        result["timeline_reconciled"] = True
    except INVALID:
        result["timeline_reconciled"] = False
        issues.append("missing_or_invalid_arrival_timeline")
    try:
        drain = metric(phase["drain_ms"])
        observed = metric(phase["confirmed_per_second"])
        require(math.isclose(observed, ack / (seconds + drain / 1000)))
        result.update(client_drain_ms=drain, confirmed_eps_including_drain=observed)
    except INVALID:
        issues.append("invalid_ack_rate")
    for stage, expected in (
        ("scheduled_to_worker", minimum_sent + counts["other_failures"]),
        ("scheduled_to_ack", ack),
        ("request_to_ack", ack),
        ("scheduled_to_rejection", counts["retryable_rejections"]),
    ):
        try:
            sample = phase[stage]
            n = count(sample["n"])
            values = RUNNER["percentiles"](sample, tail=True)
            require(expected is not None and n == expected)
            if not n:
                require(not any(values))
                result[stage] = {"n": 0}
            else:
                result[stage] = {
                    "n": n,
                    "p95_ms": values[1],
                    "p99_ms": values[2],
                    "p999_ms": values[3],
                    "max_ms": values[4],
                }
        except INVALID:
            issues.append(stage + "_samples_invalid")
    if name == "steady":
        # This is the legacy *scheduled* clock. Preserve its result separately
        # from the unmeasured durable enqueue-to-ACK budget.
        proxy = result.get("scheduled_to_ack", {})
        if proxy.get("n"):
            result["scheduled_clock_exceeds_steady_limits"] = (
                proxy["p95_ms"] > 1000 or proxy["p99_ms"] > 3000
            )
            if result["scheduled_clock_exceeds_steady_limits"]:
                issues.append("scheduled_clock_over_steady_limits")
    try:
        result["sampled_control_counters"] = inspect_counters(phase, seconds)
    except INVALID:
        issues.append("missing_or_invalid_counter_samples")
    try:
        reads = {}
        for endpoint in ("metrics", "overview", "workflow"):
            sample = phase["reads"][endpoint]
            n = count(sample["latency"]["n"])
            require(n > 0 and count(sample["errors"]) == 0)
            values = RUNNER["percentiles"](sample["latency"], tail=False)
            reads[endpoint] = {"n": n, "p95_ms": values[1], "p99_ms": values[2]}
        result["management_reads"] = reads
    except INVALID:
        issues.append("incomplete_management_reads")
    result["status"] = (
        "underfed"
        if "insufficient_proven_input" in issues
        else "review_required"
        if issues
        else "reported_counts_reconciled"
    )
    return result


def inspect_recovery(report, confirmed):
    raw = report["recovery"]
    result = {k: count(raw[k]) for k in RECOVERY_COUNTS}
    held = result["outage_before_restore_ms"]
    backlog = count(report["backlog"])
    planned_hold = metric(report["outage_seconds"])
    long_outage = held >= 1_800_000 or planned_hold >= 1800
    short_drill = not long_outage and planned_hold <= 60
    active = result["restore_started_to_reconciled_ms"]
    waiting = result["durably_queued_after_restart"] - result["replayed"]
    issues = result["issues"] = []
    result.update(
        profile="long_outage" if long_outage else "short_drill" if short_drill else "other_drill",
        planned_backlog=backlog,
        remaining_after_replay=waiting,
    )
    if long_outage:
        if held < 1_800_000:
            issues.append("insufficient_offline_duration")
        result["planned_backlog_shortfall"] = max(0, 90000 - backlog)
        if backlog < 90000:
            issues.append("insufficient_offline_backlog")
        if active > 1_800_000:
            issues.append("long_drain_time_exceeded")
        issues.append("no_continuous_arrival_measurement")
    elif not short_drill:
        issues.append("outage_profile_not_comparable")
    elif result["outage_to_reconciled_ms"] > 60000:
        issues.append("short_replay_over_60s")
    if waiting != 0 or result["durably_queued"] != result["durably_queued_after_restart"]:
        issues.append("durable_queue_not_reconciled")
    if any(
        result[k]
        for k in (
            "lost_acknowledged",
            "lost_durable",
            "duplicate_rows",
            "unexpected_or_mismatched_rows",
        )
    ):
        issues.append("ledger_loss_or_duplicate")
    if raw.get("post_replay_replica_verified") is not True:
        issues.append("post_replay_replica_unverified")
    try:
        require(metric(report["max_recovery_time_ms"]) > 0)
        RUNNER["check_recovery"](raw, report, confirmed)
        result["legacy_recovery_reconciled"] = True
    except INVALID:
        result["legacy_recovery_reconciled"] = False
        issues.append("missing_budget_or_invalid_legacy_recovery")
    return result


def inspect_run(path, index):
    result = {"index": index, "report_sha256": None, "failures": [], "phases": []}
    problems = result["failures"]
    invalid = "invalid_report"
    try:
        # Reject Windows network shares before any stat or read.
        require(not path.drive.startswith("\\\\") and not path.is_symlink())
        folder = path if path.is_dir() else path.parent
        raw = LEGACY["read"](path / "report.json" if path.is_dir() else path, 64 << 20)
        result["report_sha256"] = digest(raw)
        report = decode(raw)
        workers, seconds = count(report["workers"]), metric(report["phase_seconds"])
        require(workers > 0 and seconds > 0)
        scope = report["scope"]
        require(scope in ("loopback_tls_load_only", "loopback_tls_simulated_replica_loss"))
        result.update(
            scope=scope,
            workers=workers,
            phase_seconds=seconds,
            binary_sha256=require_digest(report["binary_sha256"]),
            seed_sessions=count(report["seed_sessions"]),
            seed_encrypted_evidence=count(report["seed_encrypted_evidence"]),
        )
        if result["seed_sessions"] < 100000 or result["seed_encrypted_evidence"] < 100000:
            problems.append("insufficient_seed_history")
        if report.get("measurement_only") is not False:
            problems.append("exploratory_or_unclassified")
        if report.get("passed") is not True or "failure" in report:
            problems.append("original_drill_failed_or_unknown")
        phases = report["phases"]
        require(isinstance(phases, list) and len(phases) <= 3)
        for phase, name in zip(phases, tuple(PROFILES)[: len(phases)], strict=True):
            require(phase["name"] == name)
            result["phases"].append(inspect_phase(phase, seconds, workers))
        if len(phases) != 3:
            problems.append("missing_load_phases")
        if any(item["issues"] for item in result["phases"]):
            problems.append("phase_gaps")
        if report.get("recovery") is not None:
            invalid = "invalid_recovery"
            recovery = inspect_recovery(report, sum(item["confirmed"] for item in result["phases"]))
            result["recovery"] = recovery
            if recovery["issues"]:
                problems.append("recovery_gaps")
        else:
            problems.append("recovery_not_measured")
        invalid = "missing_or_invalid_receipt"
        receipt = decode(LEGACY["read"](folder / "status.json", 64 << 10))
        require(receipt["report_sha256"] == result["report_sha256"])
        require(receipt["binary_sha256"] == result["binary_sha256"])
        result["capacity_sha256"] = require_digest(receipt["capacity_sha256"])
        if (
            receipt.get("passed") is not True
            or "failure" in receipt
            or any(count(receipt[k]) for k in ("process_returncode", "exit_code"))
            or count(receipt["workers"]) != workers
        ):
            problems.append("runner_failed")
        outer = folder / "shell-exit"
        if (outer.exists() or outer.is_symlink()) and LEGACY["read"](outer, 32).strip() != b"0":
            problems.append("outer_shell_failed")
        invalid = "invalid_round_intervals"
        start, end = count(receipt["started_utc_ns"]), count(receipt["ended_utc_ns"])
        require(0 < start < end <= time.time_ns())
        boundary = start
        for phase in phases:
            phase_start = count(phase["started_utc_ns"])
            require(phase_start >= boundary)
            elapsed = seconds * 1000 + metric(phase["drain_ms"])
            if not phase["drain_ms"]:
                elapsed -= 1000 / count(phase["offered_per_second"])
            boundary = phase_start + round(elapsed * LEGACY["MS"])
        if result.get("recovery"):
            boundary += (
                result["recovery"]["outage_to_reconciled_ms"]
                + count(report["recovery"]["post_replay_replica_verify_ms"])
            ) * LEGACY["MS"]
        require(boundary <= end)
        result.update(started_utc_ns=start, ended_utc_ns=end)
        if phases and all(p["timeline_reconciled"] for p in result["phases"]):
            result["_timeline"] = digest(
                json.dumps(
                    [p["by_second"] for p in phases], sort_keys=True, allow_nan=False
                ).encode()
            )
        if workers in (16, 24) and seconds == 60:
            expected = RUNNER["expected_profile"](workers, result["binary_sha256"])
            expected["max_steady_p99_ms"] = 500
            result["legacy_all_phases_match"] = RUNNER["matches"](report, expected)
            try:
                for phase in phases:
                    LEGACY["check_timeline"](phase)
            except INVALID:
                result["legacy_all_phases_match"] = False
            if not result["legacy_all_phases_match"]:
                problems.append("legacy_all_phases_gate_not_met")
    except INVALID:
        problems.append(invalid)
    return result


def reconcile(paths):
    runs = [inspect_run(Path(path), index) for index, path in enumerate(paths, 1)]
    LEGACY["independence"](runs)
    issues = []
    if len(runs) < LEGACY["MIN_RUNS"]:
        issues.append("fewer_than_three_rounds")
    if any(
        not r.get("started_utc_ns")
        or "duplicate_report" in r["failures"]
        or "overlapping_runs" in r["failures"]
        for r in runs
    ):
        issues.append("independent_rounds_unverified")
    if (
        len({(r.get("binary_sha256"), r.get("capacity_sha256"), r.get("workers")) for r in runs})
        != 1
    ):
        issues.append("mixed_builds_or_worker_counts")
    if not any(r.get("recovery", {}).get("profile") == "long_outage" for r in runs):
        issues.append("long_outage_missing")
    if not any(r.get("recovery", {}).get("profile") == "short_drill" for r in runs):
        issues.append("short_replay_missing")
    if any(r["failures"] for r in runs):
        issues.append("run_failures_or_gaps")
    coverage = {}
    for name in PROFILES:
        matched = sum(
            1
            for r in runs
            if r.get("started_utc_ns")
            and not (set(r["failures"]) - {"phase_gaps", "recovery_gaps", "recovery_not_measured"})
            and any(p["name"] == name and not p["issues"] for p in r["phases"])
        )
        coverage[name] = {
            "required_rounds": LEGACY["MIN_RUNS"],
            "rounds_with_matching_recorded_counts": matched,
        }
        if matched < LEGACY["MIN_RUNS"]:
            issues.append(name + "_rounds_insufficient")
    return {
        "format": "sahara-e19-production-reconciliation-v1",
        "status": "development",
        "measurement_complete": not (issues or UNOBSERVED),
        "capacity_approved": False,
        "issues": issues,
        "profile_coverage": coverage,
        "unobserved_in_production_report": list(UNOBSERVED),
        "rounds": runs,
    }


def main(argv=None):
    parser = argparse.ArgumentParser(
        description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter
    )
    parser.add_argument("reports", type=Path, nargs="+", help="report.json or drill directory")
    args = parser.parse_args(argv)
    result = reconcile(args.reports)
    json.dump(result, sys.stdout, ensure_ascii=False, allow_nan=False, indent=2)
    print()
    if any("invalid_report" in r["failures"] for r in result["rounds"]):
        return 2
    return 0 if result["measurement_complete"] else 1


if __name__ == "__main__":
    sys.exit(main())
