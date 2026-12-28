#!/usr/bin/env python3
"""Recheck every supplied 24-worker drill offline. Neither executable is run."""

import argparse
import hashlib
import json
import math
import runpy
import time
from pathlib import Path

# Load the exact sibling gate, independent of the working directory or PYTHONPATH.
RUNNER = runpy.run_path(str(Path(__file__).resolve().with_name("run-acceptance.py")))
count, metric, require = (RUNNER[k] for k in ("count", "metric", "require"))
INVALID = (OSError, ValueError, KeyError, TypeError, IndexError, OverflowError, RecursionError)
MIN_RUNS = 3
MS = 1_000_000
SECOND = 1_000 * MS
STAGES = ("dispatch_lag", "queue_wait", "prepare", "request_to_ack", "ack_to_ledger")
VOLUMES = ("primary", "replica")
CHECKPOINT_COUNTERS = (
    "background_runs",
    "background_nanoseconds",
    "background_timeouts",
    "tail_runs",
    "tail_nanoseconds",
    "tail_timeouts",
    "tail_skipped",
)
REQUIRED_COUNTERS = {
    "sahara_control_" + name + "_total"
    for name in (
        "checkpoint_errors",
        "replica_refusals",
        "ingest_items",
        "ingest_groups",
        "ingest_full_groups",
        "ingest_wait_nanoseconds",
        "write_starts",
        "write_mutex_nanoseconds",
        "write_begin_nanoseconds",
        "write_apply_nanoseconds",
        "write_manifest_nanoseconds",
        "write_commit_attempts",
        "write_commit_nanoseconds",
        "scheduler_samples",
        "scheduler_slow_samples",
        "gc_cycles",
    )
} | {
    f"sahara_control_checkpoint_{volume}_{counter}_total"
    for volume in VOLUMES
    for counter in CHECKPOINT_COUNTERS
}


def read(path, limit):
    require(not path.is_symlink() and path.is_file())
    with path.open("rb") as stream:
        raw = stream.read(limit + 1)
    require(0 < len(raw) <= limit)
    return raw


def decode(raw):
    value = json.loads(raw, object_pairs_hook=RUNNER["unique_keys"])
    require(isinstance(value, dict))
    return value


def check_samples(phase, elapsed_ms):
    metrics = phase["reads"]["metrics"]
    samples = metrics["samples"]
    require(isinstance(samples, list) and 2 <= len(samples) == metrics["latency"]["n"])
    previous = -1
    last = {}
    peak = {k: 0 for k in metrics["checkpoint_peak"]}
    for sample in samples:
        offset = metric(sample["offset_ms"])
        require(previous <= offset and offset + metric(sample["elapsed_ms"]) <= elapsed_ms + 1)
        previous = offset
        checkpoint = sample["checkpoint"]
        for k in peak:
            peak[k] = max(peak[k], count(checkpoint[k]))
        counters = sample["counters"]
        require(isinstance(counters, dict) and counters.keys() >= REQUIRED_COUNTERS)
        require(count(counters["sahara_control_checkpoint_errors_total"]) == 0)
        require(count(counters["sahara_control_replica_refusals_total"]) == 0)
        for key, value in counters.items():
            require(key.startswith("sahara_control_") and key.endswith("_total"))
            require(count(value) >= last.get(key, 0))
        last = counters
    require(peak == metrics["checkpoint_peak"])
    # Scrapes do not line up with arrival boundaries. Check for progress,
    # without comparing sampled item counts to the exact ACK ledger.
    for name in ("ingest_items", "ingest_groups", "write_commit_attempts"):
        key = "sahara_control_" + name + "_total"
        require(last[key] > samples[0]["counters"][key])


def check_timeline(phase):
    seconds, rate = phase["by_second"], count(phase["offered_per_second"])
    require(isinstance(seconds, list) and len(seconds) == 60)
    elapsed = 60_000 + metric(phase["drain_ms"])
    for i, row in enumerate(seconds):
        require(count(row["second"]) == i)
        require(count(row["offered"]) == count(row["confirmed"]) == rate)
        require(count(row["queue_peak"]) == phase["client_queue_peak_by_second"][i])
        for key in (
            "client_queue_full",
            "retryable_rejections",
            "other_failures",
            "not_dispatched",
        ):
            require(count(row[key]) == 0)
        slow = row["slowest_ack"]
        scheduled = metric(slow["scheduled_ms"])
        require(1000 * i <= scheduled < 1000 * (i + 1))
        for stage in (*STAGES, "scheduled_to_ack"):
            point = row[stage]
            require(count(point["n"]) == rate)
            require(metric(point["p99_ms"]) <= metric(point["max_ms"]))
        cost = 0
        for stage in STAGES:
            value = metric(slow[stage + "_ms"])
            require(value <= row[stage]["max_ms"])
            cost += value
        require(math.isclose(cost, metric(slow["total_ms"]), abs_tol=1e-6))
        require(slow["total_ms"] == row["scheduled_to_ack"]["max_ms"])
        require(scheduled + cost <= elapsed + 1e-6)
    for stage in ("scheduled_to_ack", "request_to_ack"):
        peak = max(row[stage]["max_ms"] for row in seconds)
        require(peak == phase[stage]["max_ms"])
    completed = phase["acks_by_second"]
    require(isinstance(completed, list) and 60 <= len(completed) <= int(elapsed // 1000) + 1)
    cumulative = 0
    for i, amount in enumerate(completed):
        cumulative += count(amount)
        require(cumulative <= (i + 1) * rate)
    require(cumulative == phase["confirmed"])
    check_samples(phase, elapsed)
    # The phase throughput denominator is floored at 60s. On an empty queue
    # the last ACK can arrive nearly one schedule tick before that boundary.
    duration = elapsed if phase["drain_ms"] else elapsed - 1000 / rate
    return count(phase["started_utc_ns"]), round(duration * MS)


def window(report, status):
    intervals = [check_timeline(phase) for phase in report["phases"]]
    # The same control process serves all three phases. A counter reset at
    # a phase boundary would invalidate first-to-last timeout deltas.
    last = None
    for phase in report["phases"]:
        samples = phase["reads"]["metrics"]["samples"]
        first = samples[0]["counters"]
        if last is not None:
            require(all(first[k] >= last[k] for k in REQUIRED_COUNTERS))
        last = samples[-1]["counters"]
    start = end = intervals[0][0]
    for at, duration in intervals:
        require(at >= end)
        end = at + duration
    recovery = report["recovery"]
    end += (
        count(recovery["outage_to_reconciled_ms"])
        + count(recovery["post_replay_replica_verify_ms"])
    ) * MS
    if "started_utc_ns" in status or "ended_utc_ns" in status:
        before, after = count(status["started_utc_ns"]), count(status["ended_utc_ns"])
        require(before <= start and end <= after)
        start, end = before, after
    require(1_600_000_000 * SECOND <= start < end <= time.time_ns())
    return start, end


def host_summary(folder, status):
    host = status.get("host_metrics")
    if host is None:
        return "disabled"
    require(host["status"] in ("complete", "partial", "unavailable"))
    require(host["interval_ms"] == 250)
    if host["sha256"] is None:
        require(host["status"] == "unavailable")
    else:
        raw = read(folder / "host-metrics.jsonl", 16 << 20)
        require(hashlib.sha256(raw).hexdigest() == host["sha256"])
        samples = raw.splitlines()
        require(count(host["samples"]) == len(samples))
        previous = -1
        for raw_row in samples:
            row = decode(raw_row)
            require(count(row["monotonic_ns"]) > previous and count(row["utc_ns"]) > 0)
            previous = row["monotonic_ns"]
    return host["status"]


def readings(report):
    steady, burst, after = report["phases"]
    ack = burst["scheduled_to_ack"]
    recovery = report["recovery"]
    first = steady["reads"]["metrics"]["samples"][0]["counters"]
    last = after["reads"]["metrics"]["samples"][-1]["counters"]
    timeouts = {}
    for volume in VOLUMES:
        for mode in ("background", "tail"):
            name = f"checkpoint_{volume}_{mode}_timeouts"
            key = "sahara_control_" + name + "_total"
            timeouts[name] = count(count(last[key]) - count(first[key]))
    return {
        **timeouts,
        "steady_p99_ms": metric(steady["scheduled_to_ack"]["p99_ms"]),
        "after_burst_p99_ms": metric(after["scheduled_to_ack"]["p99_ms"]),
        "steady_queue_peak": max(count(n) for n in steady["client_queue_peak_by_second"]),
        "after_burst_queue_peak": max(count(n) for n in after["client_queue_peak_by_second"]),
        "burst_confirmed": count(burst["confirmed"]),
        "burst_confirmed_per_second": metric(burst["confirmed_per_second"]),
        "burst_p99_ms": metric(ack["p99_ms"]),
        "burst_p999_ms": metric(ack["p999_ms"]),
        "burst_max_ms": metric(ack["max_ms"]),
        "worker_wait_p99_ms": metric(burst["scheduled_to_worker"]["p99_ms"]),
        "queue_peak": max(count(n) for n in burst["client_queue_peak_by_second"]),
        "dropped": sum(count(p["client_queue_full"]) for p in report["phases"]),
        "replayed": count(recovery["replayed"]),
        "replay_per_second": metric(recovery["replay_per_second"]),
        "rto_ms": count(recovery["outage_to_reconciled_ms"]),
        "active_recovery_ms": count(recovery["restore_started_to_reconciled_ms"]),
    }


def inspect_run(folder, expected, capacity_digest, result, *, all_phases):
    issues = result["failures"]
    require(not folder.is_symlink() and folder.is_dir())
    raw = read(folder / "report.json", 8 << 20)
    result["report_sha256"] = hashlib.sha256(raw).hexdigest()
    status = decode(read(folder / "status.json", 64 << 10))
    if status["report_sha256"] != result["report_sha256"]:
        issues.append("report_digest_mismatch")
    if (
        status["capacity_sha256"] != capacity_digest
        or status["binary_sha256"] != expected["binary_sha256"]
    ):
        issues.append("executable_digest_mismatch")
    if (
        status["passed"] is not True
        or "failure" in status
        or count(status["workers"]) != 24
        or count(status["process_returncode"])
        or count(status["exit_code"])
    ):
        issues.append("runner_failed")
    outer = folder / "shell-exit"
    if (outer.exists() or outer.is_symlink()) and read(outer, 32).strip() != b"0":
        issues.append("outer_shell_failed")
    report = decode(raw)
    mode = report.get("replica_fault_mode")
    result["replica_fault_mode"] = mode if mode in RUNNER["FAULT_MODES"] else None
    if "replica_fault_mode" in status and (
        mode not in RUNNER["FAULT_MODES"] or mode != status["replica_fault_mode"]
    ):
        issues.append("replica_fault_mode_mismatch")
    # A fresh strict runner receipt must also match the actual child gate.
    # Historical burst-only receipts are independently rechecked below.
    if "latency_scope" in status:
        if status["latency_scope"] not in ("burst", "all_phases"):
            issues.append("invalid_latency_scope")
        elif status["latency_scope"] == "all_phases":
            expected = {**expected, "max_steady_p99_ms": 500}
        if "replica_fault_mode" not in status:
            issues.append("missing_replica_fault_mode")
    if not RUNNER["matches"](report, expected):
        issues.append("inconsistent_or_failed_drill")
        try:
            for phase in report["phases"]:
                if any(
                    count(phase[k])
                    for k in ("client_queue_full", "retryable_rejections", "other_failures")
                ):
                    issues.append("arrival_loss_or_refusal")
                    break
            # Client drops fail capacity but never enter the accepted ledger.
            confirmed = sum(count(phase["confirmed"]) for phase in report["phases"])
            RUNNER["check_recovery"](report["recovery"], expected, confirmed)
        except INVALID:
            issues.append("recovery_evidence_invalid")

    try:
        metrics = result["metrics"] = readings(report)
        # Apply the additional release criterion to the original measurements,
        # including reports whose single-run gate only enforced burst latency.
        over = result["over_budget_phases"] = [
            name
            for name in ("steady", "burst", "after_burst")
            if metrics[name + "_p99_ms"] > expected["max_burst_p99_ms"]
        ]
        for name in over:
            if all_phases or name == "burst":
                issues.append(name + "_latency_exceeded")
        if metrics["dropped"] or metrics["burst_confirmed"] != 10500:
            issues.append("unconfirmed_arrivals")
        if metrics["rto_ms"] > expected["max_recovery_time_ms"]:
            issues.append("recovery_time_exceeded")
    except INVALID:
        issues.append("missing_or_invalid_measurements")
    try:
        result["started_utc_ns"], result["ended_utc_ns"] = window(report, status)
        # Copies with only new wall-clock timestamps or a different JSON layout
        # are still the very same per-arrival measurements.
        buckets = [p["by_second"] for p in report["phases"]]
        normalized = json.dumps(buckets, sort_keys=True, allow_nan=False).encode()
        result["_timeline"] = hashlib.sha256(normalized).hexdigest()
    except INVALID:
        issues.append("invalid_timeline")
    try:
        result["host_metrics"] = host_summary(folder, status)
    except INVALID:
        issues.append("inconsistent_host_record")


def independence(runs):
    by_digest = {}
    intervals = []
    for run in runs:
        if run["report_sha256"]:
            signature = run.pop("_timeline", run["report_sha256"])
            by_digest.setdefault(signature, []).append(run)
        if "started_utc_ns" in run:
            intervals.append(run)
    for group in by_digest.values():
        if len(group) > 1:
            for item in group:
                item["failures"].append("duplicate_report")
    latest = None
    for run in sorted(intervals, key=lambda r: r["started_utc_ns"]):
        if latest is not None and run["started_utc_ns"] < latest["ended_utc_ns"]:
            for item in (run, latest):
                if "overlapping_runs" not in item["failures"]:
                    item["failures"].append("overlapping_runs")
        if latest is None or latest["ended_utc_ns"] < run["ended_utc_ns"]:
            latest = run


def summarize(args):
    failures = []
    all_phases = args.all_phases
    if len(args.runs) < MIN_RUNS:
        failures.append("at_least_three_runs_required")
    binaries = {}
    for name, path in (("capacity_sha256", args.capacity), ("binary_sha256", args.binary)):
        try:
            require(path.is_file() and path.stat().st_size > 0)
            binaries[name] = RUNNER["digest"](path)
        except INVALID:
            failures.append("missing_" + name)
            binaries[name] = None
    expected = RUNNER["expected_profile"](24, binaries["binary_sha256"])
    runs = []
    for index, folder in enumerate(args.runs, 1):
        item = {"index": index, "report_sha256": None, "failures": []}
        runs.append(item)
        try:
            inspect_run(
                folder, expected, binaries["capacity_sha256"], item, all_phases=all_phases
            )
        except INVALID:
            item["failures"].append("invalid_or_missing_evidence")
    independence(runs)
    modes = {item.get("replica_fault_mode") for item in runs}
    if len(modes) > 1:
        failures.append("inconsistent_replica_fault_modes")
    for item in runs:
        item["passed"] = not item["failures"]
    if not all(item["passed"] for item in runs):
        failures.append("one_or_more_runs_failed")
    worst = None
    if runs and all("metrics" in item for item in runs):
        lower_is_worse = {"burst_confirmed", "burst_confirmed_per_second", "replay_per_second"}
        worst = {
            key: (min if key in lower_is_worse else max)(item["metrics"][key] for item in runs)
            for key in runs[0]["metrics"]
            if key != "replayed"
        }
    return {
        "version": 1,
        "passed": not failures,
        "scope": expected["scope"],
        "replica_fault_mode": next(iter(modes)) if len(modes) == 1 else None,
        "latency_scope": "all_phases" if all_phases else "burst",
        "p99_budget_ms": expected["max_burst_p99_ms"],
        **binaries,
        "run_count": len(runs),
        "required_runs": MIN_RUNS,
        "failures": failures,
        "runs": runs,
        "worst": worst,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--capacity", type=Path, required=True)
    parser.add_argument(
        "--all-phases",
        action="store_true",
        help="also enforce the 500 ms P99 budget before and after the burst in every run",
    )
    parser.add_argument("runs", type=Path, nargs="*")
    result = summarize(parser.parse_args())
    print(json.dumps(result, sort_keys=True, allow_nan=False))
    return 0 if result["passed"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
