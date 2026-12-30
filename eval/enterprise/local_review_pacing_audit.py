"""Independently reconcile a normal control review pacing trace.

The producing test verifies the database audit MAC chain. This checker
recomputes the actual schedule, coverage, delays, and burst drain from
the exported monotonic timestamps and observed receipt bindings.
"""

import argparse
import hashlib
import json
import re
import sys
from pathlib import Path


def require(condition, reason):
    if not condition:
        raise ValueError(reason)


def reconcile(trace):
    require(trace["format"] == "sahara-local-review-pacing-v1", "format")
    profiles = {"1": (30, 12, 0), "full": (600, 120, 300)}
    steady, burst, recovery = profiles[trace["mode"]]
    require((trace["steady"], trace["burst"], trace["recovery"]) ==
            (steady, burst, recovery), "profile")
    total = steady + burst + recovery

    def offset(index):
        if index < steady:
            return 2 * index
        if index < steady + burst:
            return 2 * steady + index - steady
        return 2 * steady + burst + 2 * (index - steady - burst)

    inputs = {}
    max_delay = 0
    late = 0
    require(len(trace["arrivals"]) == total, "arrival_count")
    last_sequence = 0
    for index, item in enumerate(trace["arrivals"]):
        sequence = item["sequence"]
        planned = offset(index) * 1_000_000
        accepted = item["accepted_us"]
        require(type(sequence) is int and sequence > last_sequence and
                type(accepted) is int and accepted >= planned and
                item["planned_ms"] * 1000 == planned, "arrival_order_or_schedule")
        last_sequence = sequence
        inputs[sequence] = (index, accepted)
        delay = accepted - planned
        max_delay = max(max_delay, delay)
        late += delay >= 1_000_000

    require(trace["audit_verified"] is True and trace["model_reservations"] == 0
            and trace["unexpected_omissions"] == 0, "producer_audit_or_omissions")
    completions = {}
    waits = {slot: [] for slot in range(1, 9)}
    last_audit = 0
    elapsed = trace["elapsed_us"]
    for item in trace["completions"]:
        slot, sequence = item["slot"], item["sequence"]
        key = (slot, sequence)
        observed = item["observed_us"]
        require(slot in waits and sequence in inputs and key not in completions and
                type(item["audit_id"]) is int and item["audit_id"] > last_audit and
                type(observed) is int and inputs[sequence][1] <= observed <= elapsed and
                re.fullmatch(r"[0-9a-f]{64}", item["record_sha256"]), "completion_binding")
        last_audit = item["audit_id"]
        completions[key] = observed
        if inputs[sequence][0] < steady:
            waits[slot].append(observed - inputs[sequence][1])
    require(len(completions) == 8 * total and all(len(w) == steady for w in waits.values()),
            "completion_coverage")
    p95 = {slot: sorted(values)[(95 * steady + 99) // 100 - 1] for slot, values in waits.items()}

    drain = trace["burst_drain_us"]
    if trace["mode"] == "full":
        require(type(drain) is int and drain >= 0, "missing_burst_drain")
        drain_at = offset(steady + burst) * 1_000_000 + drain
        require(drain_at <= elapsed and all(
            completions[(slot, seq)] <= drain_at
            for seq, (_, accepted) in inputs.items() if accepted <= drain_at
            for slot in waits), "drain_with_outstanding_work")
        profile_met = elapsed >= offset(total) * 1_000_000 and drain <= 600_000_000 and late == 0
    else:
        profile_met = elapsed - max(accepted for _, accepted in inputs.values()) <= 30_000_000
    profile_met &= max(p95.values()) <= 30_000_000
    return {
        "mode": trace["mode"], "profile_met": profile_met,
        "elapsed_us": elapsed, "arrivals": total, "completions": len(completions),
        "steady_p95_us": p95, "burst_drain_us": drain,
        "late_admissions": late, "max_admission_delay_us": max_delay,
        "producer_audit_verified": True,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("trace", type=Path)
    parser.add_argument("--sha256", required=True)
    args = parser.parse_args()
    try:
        data = args.trace.read_bytes()
        require(hashlib.sha256(data).hexdigest() == args.sha256, "trace_digest")
        report = reconcile(json.loads(data))
    except (OSError, ValueError, TypeError, KeyError) as exc:
        print(json.dumps({"status": "invalid", "reason": str(exc)}))
        return 2
    report["trace_sha256"] = args.sha256
    report["status"] = "within_limits" if report["profile_met"] else "over_limit"
    print(json.dumps(report, sort_keys=True))
    return 0 if report["profile_met"] else 1


if __name__ == "__main__":
    sys.exit(main())
