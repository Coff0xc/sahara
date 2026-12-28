#!/usr/bin/env python3
"""Run one protected load profile, preserving the child's status and report."""

import argparse
import hashlib
import json
import math
import os
import signal
import subprocess
import sys
import time
from pathlib import Path

FAULT_MODES = ("private_acl_check_failed", "path_renamed")


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def unique_keys(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError("ambiguous report")
        result[key] = value
    return result


def require(condition):
    if not condition:
        raise ValueError("inconsistent capacity evidence")


def count(value):
    # JSON booleans compare equal to 0 and 1 in Python.
    require(type(value) is int and 0 <= value < 2**63)
    return value


def metric(value):
    require(type(value) in (int, float) and math.isfinite(value) and value >= 0)
    return value


def percentiles(samples, *, tail):
    fields = ("p50_ms", "p95_ms", "p99_ms")
    if tail:
        fields += ("p999_ms", "max_ms")
    values = [metric(samples[k]) for k in fields]
    require(values == sorted(values))
    return values


def check_phase(phase, name, rate, expected):
    size = rate * expected["phase_seconds"]
    require(phase["name"] == name and count(phase["offered_per_second"]) == rate)
    require(count(phase["offered"]) == count(phase["confirmed"]) == size)
    for key in ("client_queue_full", "retryable_rejections", "other_failures"):
        require(count(phase[key]) == 0)
    capacity = count(phase["client_queue_capacity"])
    peaks = phase["client_queue_peak_by_second"]
    require(capacity == expected["workers"] * 4)
    require(isinstance(peaks, list) and len(peaks) == expected["phase_seconds"])
    require(all(count(depth) <= capacity for depth in peaks))
    seconds = expected["phase_seconds"] + metric(phase["drain_ms"]) / 1000
    require(math.isclose(metric(phase["confirmed_per_second"]), size / seconds))

    for key in ("scheduled_to_ack", "scheduled_to_worker", "request_to_ack"):
        require(count(phase[key]["n"]) == size)
    end_to_end = percentiles(phase["scheduled_to_ack"], tail=True)
    for key in ("scheduled_to_worker", "request_to_ack"):
        component = percentiles(phase[key], tail=True)
        require(all(v <= total for v, total in zip(component, end_to_end, strict=True)))
    rejected = phase["scheduled_to_rejection"]
    require(count(rejected["n"]) == 0 and not any(percentiles(rejected, tail=True)))
    if name == "burst":
        require(phase["scheduled_to_ack"]["p99_ms"] <= expected["max_burst_p99_ms"])
    elif "max_steady_p99_ms" in expected:
        require(phase["scheduled_to_ack"]["p99_ms"] <= expected["max_steady_p99_ms"])

    for name in ("metrics", "overview", "workflow"):
        read = phase["reads"][name]
        require(count(read["errors"]) == 0 and count(read["latency"]["n"]) > 0)
        percentiles(read["latency"], tail=False)
    checkpoint = phase["reads"]["metrics"]["checkpoint_peak"]
    require(count(checkpoint["checkpoint_errors_total"]) == 0)
    for volume in ("primary", "replica"):
        require(
            count(checkpoint[volume + "_pending_frames"])
            <= count(checkpoint[volume + "_wal_frames"])
        )


def check_recovery(r, expected, confirmed):
    require(r["post_replay_replica_verified"] is True)
    require(count(r["ready_http_status_during_fault"]) == 503)
    require(count(r["ingest_http_status_during_fault"]) == 503)
    require(count(r["metrics_http_status_during_fault"]) == 200)
    require(isinstance(r["retry_after"], str) and r["retry_after"].strip())
    for key in (
        "lost_acknowledged",
        "lost_durable",
        "duplicate_rows",
        "unexpected_or_mismatched_rows",
    ):
        require(count(r[key]) == 0)

    # The last healthy marker is deliberately replayed. A boundary request
    # without an ACK can already be durable when the first restore runs.
    require(count(r["deliberate_duplicate_replays"]) == 1)
    boundary = count(r["in_flight_at_fault"])
    accepted = count(r["in_flight_confirmed"])
    require(boundary == 8 and accepted <= boundary)
    acknowledged = confirmed + 1 + accepted
    require(count(r["confirmed_before_recovery"]) == acknowledged)
    queued = expected["backlog"] + 2 + boundary - accepted
    for key in ("durably_queued", "durably_queued_after_restart", "replayed"):
        require(count(r[key]) == queued)
    minimum = expected["seed_encrypted_evidence"] + acknowledged
    require(minimum <= count(r["verified_evidence_before_replay"]) <= minimum + boundary - accepted)
    # One queued duplicate cancels the single live event after replay.
    require(count(r["verified_evidence_after_replay"]) == minimum + queued)
    require(
        count(r["verified_audit_entries_after_replay"]) >= count(r["verified_audit_entries"]) >= 2
    )

    held = count(r["outage_before_restore_ms"])
    active = count(r["restore_started_to_reconciled_ms"])
    rto = count(r["outage_to_reconciled_ms"])
    require(held >= expected["outage_seconds"] * 1000)
    require(held + active <= rto <= expected["max_recovery_time_ms"])
    replay = count(r["replay_ms"])
    require(
        count(r["restore_and_verify_ms"]) + count(r["reattach_and_ready_ms"]) + replay <= active
    )
    require(replay > 0 and count(r["post_replay_replica_verify_ms"]) > 0)
    speed = metric(r["replay_per_second"])
    # The Go report truncates elapsed time to whole milliseconds only after
    # computing the throughput from the underlying monotonic duration.
    require(speed > 0 and replay - 1e-6 <= queued * 1000 / speed < replay + 1)


def matches(report, expected):
    try:
        require(isinstance(report, dict) and "failure" not in report)
        for key, value in expected.items():
            require(type(report[key]) is type(value) and report[key] == value)
        require(report["passed"] is True and report["measurement_only"] is False)
        require(count(report["gomaxprocs"]) == 4)
        phases = report["phases"]
        profile = (("steady", 50), ("burst", 175), ("after_burst", 50))
        require(isinstance(phases, list) and len(phases) == len(profile))
        for phase, (name, rate) in zip(phases, profile, strict=True):
            check_phase(phase, name, rate, expected)
        if expected["workers"] == 16:
            return "recovery" not in report and "replica_fault_mode" not in report
        if "replica_fault_mode" in report:
            require(report["replica_fault_mode"] in FAULT_MODES)
        check_recovery(report["recovery"], expected, sum(p["confirmed"] for p in phases))
        return True
    except (KeyError, TypeError, ValueError, OverflowError):
        return False


def expected_profile(workers, binary_sha256):
    expected = {
        "binary_sha256": binary_sha256,
        "workers": workers,
        "seed_sessions": 100000,
        "seed_encrypted_evidence": 100000,
        "phase_seconds": 60,
        "max_burst_p99_ms": 500,
    }
    if workers == 16:
        expected["scope"] = "loopback_tls_load_only"
    else:
        expected.update(
            scope="loopback_tls_simulated_replica_loss",
            backlog=10000,
            outage_seconds=60,
            max_recovery_time_ms=900000,
        )
    return expected


def run(args):
    binary = args.binary.resolve(strict=True)
    capacity = args.capacity.resolve(strict=True)
    workers = 16 if args.compare_16 else 24
    expected = expected_profile(workers, digest(binary))
    command = [
        str(capacity),
        "-production-binary",
        str(binary),
        "-production-sessions",
        "100000",
        "-steady-eps",
        "50",
        "-burst-eps",
        "175",
        "-production-phase",
        "60s",
        "-production-workers",
        str(workers),
        "-max-burst-p99",
        "500ms",
    ]
    if args.all_phases:
        expected["max_steady_p99_ms"] = 500
        command.extend(["-max-steady-p99", "500ms"])
    if args.compare_16:
        command.append("-production-load-only")
    else:
        expected["replica_fault_mode"] = (
            "private_acl_check_failed" if os.name == "nt" else "path_renamed"
        )
        command.extend(
            [
                "-production-backlog",
                "10000",
                "-production-outage",
                "60s",
                "-max-recovery-time",
                "15m",
            ]
        )
    if args.primary_root:
        expected["disjoint_block_devices_verified"] = True
        command.extend(
            [
                "-primary-root",
                str(args.primary_root),
                "-replica-root",
                str(args.replica_root),
                "-require-distinct-devices",
            ]
        )

    # A fresh private directory prevents stale JSON from satisfying a failed run.
    args.output.mkdir(mode=0o700)
    raw = args.output / "report.json"
    status = {
        "workers": workers,
        "latency_scope": "all_phases" if args.all_phases else "burst",
        "capacity_sha256": digest(capacity),
        "binary_sha256": expected["binary_sha256"],
        "passed": False,
    }
    if not args.compare_16:
        status["replica_fault_mode"] = expected["replica_fault_mode"]
    with raw.open("xb") as out, (args.output / "progress.log").open("xb") as log:
        status["started_utc_ns"] = time.time_ns()
        with subprocess.Popen(  # noqa: S603 - local operator-selected executables
            command,
            stdout=out,
            stderr=log,
            env={**os.environ, "GOMAXPROCS": "4"},
        ) as child:

            def forward(signum, _frame):
                child.send_signal(signum)

            previous = {s: signal.signal(s, forward) for s in (signal.SIGINT, signal.SIGTERM)}
            try:
                if args.host_metrics:
                    from host_metrics import monitor

                    rc, status["host_metrics"] = monitor(
                        child, args.output / "host-metrics.jsonl", args.host_metrics
                    )
                else:
                    rc = child.wait()
            finally:
                for sig, handler in previous.items():
                    signal.signal(sig, handler)
    status["ended_utc_ns"] = time.time_ns()
    status["process_returncode"] = rc
    status["report_sha256"] = digest(raw)
    code = 128 - rc if rc < 0 else rc
    if rc:
        status["failure"] = "capacity_process_failed"
    else:
        try:
            with raw.open("rb") as source:
                report = json.load(source, object_pairs_hook=unique_keys)
            valid = matches(report, expected)
        except (ValueError, RecursionError):
            valid = False
        if valid:
            status["passed"] = True
        else:
            status["failure"] = "missing_failed_or_inconsistent_report"
            code = 1
    status["exit_code"] = code
    text = json.dumps(status, sort_keys=True) + "\n"
    temp = args.output / ".status.tmp"
    temp.write_text(text, encoding="utf-8")
    temp.replace(args.output / "status.json")
    sys.stdout.write(text)
    return code


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--capacity", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True, help="new private run directory")
    parser.add_argument("--compare-16", action="store_true", help="16-worker load-only comparison")
    parser.add_argument(
        "--all-phases", action="store_true",
        help="enforce a 500 ms scheduled-to-acknowledged P99 in all three phases",
    )
    parser.add_argument(
        "--host-metrics",
        metavar="DEVICE",
        help="Linux counters at 250 ms, e.g. vda (shared host, cgroup v2 and block device)",
    )
    parser.add_argument("--primary-root", type=Path)
    parser.add_argument("--replica-root", type=Path)
    args = parser.parse_args()
    if bool(args.primary_root) != bool(args.replica_root):
        parser.error("supply both device roots or neither")
    try:
        return run(args)
    except OSError as exc:
        print(f"capacity runner error: {exc.strerror}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    sys.exit(main())
