#!/usr/bin/env python3
"""Read the same two JSON lines as value_audit.py and run synthetic regressions."""

import contextlib
import copy
import io
import json
import sys
from time import perf_counter

if __package__:
    from . import value_audit
else:
    import value_audit


def exercise(stream):
    batch, report = [
        json.loads(stream.readline((1 << 20) + 1), object_pairs_hook=value_audit.unique)
        for _ in range(2)
    ]
    value_audit.require(stream.read(1) == b"")
    passed = []

    def check(name, expected, original=batch, result=report):
        payload = "\n".join(json.dumps(x, separators=(",", ":")) for x in (original, result))
        buf = io.StringIO()
        with contextlib.redirect_stdout(buf):
            code = value_audit.main(io.BytesIO(payload.encode()))
        if code != expected or "event_id" in buf.getvalue() or "synthetic-" in buf.getvalue():
            raise AssertionError(name)
        passed.append(name)
        return json.loads(buf.getvalue())

    started = perf_counter()
    clean = check("original", 0)
    elapsed = (perf_counter() - started) * 1000
    if any(clean["differences"].values()):
        raise AssertionError("baseline")
    shuffled = copy.deepcopy(batch)
    shuffled["events"].reverse()
    if check("arrival_order", 0, shuffled) != clean:
        raise AssertionError("arrival order changed totals")
    changed = copy.deepcopy(report)
    for group in changed["groups"]:
        group["withdrawn"] += 1
        group["incorrect_closed"] -= 1
        group["unresolved_tasks"] += 1
        group["until"] = batch["known_at"]
    drift = check("state_and_window_drift", 1, result=changed)["differences"]
    if drift["states"] != 24 or drift["windows"] != 8:
        raise AssertionError("incomplete drift detection")
    for key in (
        "independent_tasks",
        "correct_closed",
        "estimated_sessions",
        "unidentified_observations",
    ):
        changed = copy.deepcopy(report)
        changed["groups"][0][key] += 1
        check(key, 1, result=changed)
    changed = copy.deepcopy(report)
    changed["groups"][0]["verified_task_costs"]["known_costs"]["review_minutes"] += 1
    check("cost", 1, result=changed)
    changed = copy.deepcopy(report)
    changed["groups"][0]["estimated_sessions"] = True
    check("boolean_count", 2, result=changed)

    # Both windows incur the fees. The estimated session is counted just once
    # in the first window regardless of which observation arrives first.
    shared = copy.deepcopy(batch)
    shared_report = copy.deepcopy(report)
    first = next(e for e in shared["events"] if e["kind"] == "estimate")
    for event in shared["events"]:
        if (
            event["kind"] == "estimate"
            and event["origin"] == first["origin"]
            and event["template"] == first["template"]
        ):
            event["estimated_session"] = first["estimated_session"]
    current = next(
        g
        for g in shared_report["groups"]
        if g["region"] == first["origin"]["region_id"]
        and g["template"] == first["template"]
        and g["period"] == "current"
    )
    current["estimated_sessions"] -= 1
    shared["events"].reverse()
    check("shared_estimate", 0, shared, shared_report)
    check("double_counted_estimate", 1, shared)

    for name in (
        "invalid_transition",
        "invalid_slot",
        "time_reversal",
        "unknown_identity",
        "conflicting_retry",
    ):
        damaged = copy.deepcopy(batch)
        rows = damaged["events"]
        decision = next(e for e in rows if e["kind"] == "case" and e["status"] == "incorrect")
        if name == "invalid_transition":
            decision["status"] = "reopened"
        elif name == "invalid_slot":
            decision["review_slot"] = 0
        elif name == "time_reversal":
            root = next(
                e
                for e in rows
                if e["kind"] == "root"
                and e["origin"] == decision["origin"]
                and e["root"] == decision["root"]
            )
            decision["observed_at"] = root["observed_at"]
        elif name == "unknown_identity":
            decision["external_account"] = "synthetic"
        else:
            duplicate = copy.deepcopy(rows[0])
            duplicate["cost"]["retention_millicny"] += 1
            rows.append(duplicate)
        check(name, 2, damaged)
    check("restored_input", 0)
    return {
        "passed": len(passed),
        "drift": drift,
        "first_run_ms": round(elapsed, 3),
        "field_authorized": False,
    }


if __name__ == "__main__":
    try:
        print(json.dumps(exercise(sys.stdin.buffer), sort_keys=True))
    except (TypeError, KeyError, ValueError, OverflowError, RecursionError):
        print('{"status":"invalid_synthetic_fixture"}')
        sys.exit(2)
