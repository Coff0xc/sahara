"""Read-only E36 audit for a pinned, full-length synthetic monotonic exercise.

The operator supplies an independently retained SHA-256 of the original
monotonic JSON. A second pin is required to check a closed synthetic SQLite
copy. Do not point the auditor at a live queue. Only the fixed, fully serviced
1,020-event exercise has the schedule checked here. Reported monotonic lag
and exact drain time are not persisted event by event in the queue.

Exit 0 means the synthetic profile met its limits, 1 means a reconciled
report missed a limit, 2 means the evidence is invalid or inconsistent.
"""

import argparse
import hashlib
import json
import os
import re
import sqlite3
import stat
import sys
from bisect import bisect_left, bisect_right
from contextlib import closing
from pathlib import Path

BASE = 1700000040000
OFFSETS = tuple(sec * 1000 for sec in range(1920) if sec % 2 == 0 or 1200 <= sec < 1320)
LIMITS = {"jobs": 48, "selector_calls": 48, "round_ms": 1000, "timeout_ms": 200}
STAGES = {"steady": 120, "burst": 132, "end": 192}
SCOPE = {
    "tenant_id": "synthetic",
    "region_id": "asia",
    "site_id": "site-a",
    "owner_region": "local",
    "site_lineage": "synthetic-initial",
}
# Exact fairSchema, including the indexes and admission trigger, for both
# rollback journaling and WAL. The file's DDL is never executed by the auditor.
CATALOG = "c9dfd8cdcadb612e6d140b50ed1c1b1f2e9ea108ba72cad19bf82a9ac2246f7f"


class Invalid(ValueError):
    """Only fixed non-sensitive diagnostic codes may leave the checker."""


def check(condition, code):
    if not condition:
        raise Invalid(code)


def integer(value, minimum=0, maximum=2**63 - 1):
    check(type(value) is int and minimum <= value <= maximum, "integer_range")
    return value


def wire(value):
    return json.dumps(value, separators=(",", ":"), allow_nan=False).encode()


def digest(data):
    return hashlib.sha256(data).hexdigest()


def unique(pairs):
    out = {}
    for key, value in pairs:
        check(key not in out, "duplicate_key")
        out[key] = value
    return out


def fields(obj, names):
    check(type(obj) is dict and obj.keys() == set(names.split()), "report_schema")


def exact(value, expected, reason):
    # In JSON true and 1 must never be interchangeable.
    check(
        json.dumps(value, sort_keys=True, allow_nan=False) == json.dumps(expected, sort_keys=True),
        reason,
    )


def state(path, database):
    check(not str(path).startswith(("//", "\\\\")), "local_only")
    if os.name == "nt":
        check(":" not in str(path)[len(path.drive) :], "local_only")
    for p in (*reversed(path.parents), path):
        info = p.lstat()
        check(
            not stat.S_ISLNK(info.st_mode)
            and not getattr(info, "st_file_attributes", 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT,
            "linked_input",
        )
    check(
        stat.S_ISREG(info.st_mode) and info.st_size <= (16 << 20 if database else 1 << 20),
        "input_size",
    )
    if database:
        check(
            path.name == "sahara-review-lab.db" and info.st_nlink == 1, "closed_snapshot_required"
        )
        for suffix in ("-wal", "-shm", "-journal"):
            try:
                path.with_name(path.name + suffix).lstat()
            except FileNotFoundError:
                continue
            raise Invalid("sqlite_sidecar")
    return (info.st_dev, info.st_ino, info.st_size, info.st_mtime_ns, info.st_ctime_ns)


def pinned(path, pin, database=False):
    check(type(pin) is str and re.fullmatch("[0-9a-f]{64}", pin), "external_digest_required")
    before = state(path, database)
    with path.open("rb") as stream:
        data = stream.read(before[2] + 1)
    check(len(data) == before[2] and digest(data) == pin, "digest_mismatch")
    check(before == state(path, database), "input_changed")
    return data, before


def schedule():
    # A tick claims at most six ordered items in each of the eight lanes.
    rounds = []
    stages = {}
    drain = None
    for tick in range(1, 193):
        count = bisect_left(OFFSETS, tick * 10000)
        rounds.extend([tick] * min(6, count - len(rounds)))
        stages[tick] = (count, len(rounds))
        if tick >= 132 and drain is None and len(rounds) == count:
            drain = tick
    check(len(rounds) == len(OFFSETS) == 1020 and drain is not None, "exercise_definition")
    return rounds, stages, drain


def pacing(x):
    p = x["pacing"]
    fields(
        p,
        "admissions admissions_at_least_1s max_start_lag_us max_enqueue_us slowest_admission "
        "ticks slowest_tick max_tick_us ticks_at_least_round_budget slowest_post_tick "
        "max_post_tick_us selector_timeouts",
    )
    peak = p["slowest_admission"]
    fields(peak, "planned_offset_ms start_lag_us enqueue_us total_us")
    elapsed = integer(x["wall_elapsed_ms"], 1920000)
    lag = integer(x["max_admission_lag_ms"], 0, elapsed)
    integer(p["admissions"], 1020, 1020)
    integer(p["ticks"], 192, 192)
    integer(p["selector_timeouts"], 0, 0)
    late = integer(p["admissions_at_least_1s"], 0, 1020)
    start_lag = integer(p["max_start_lag_us"])
    enqueue = integer(p["max_enqueue_us"], 1)
    offset = integer(peak["planned_offset_ms"])
    check(offset in OFFSETS, "unknown_arrival")
    start = integer(peak["start_lag_us"], 0, start_lag)
    commit = integer(peak["enqueue_us"], 0, enqueue)
    total = integer(peak["total_us"], max(start_lag, enqueue))
    # Each sub-duration is truncated separately to microseconds by Go.
    check(
        total in (start + commit, start + commit + 1) and total // 1000 == lag,
        "admission_components",
    )
    check(offset + lag <= elapsed and (late > 0) == (lag >= 1000), "admission_overrun")
    # A single producer admits one event at a time. A long transaction
    # imposes lower bounds on both the following start lag and the number
    # of overdue arrivals, independently of the totals in the report.
    index = bisect_left(OFFSETS, offset)
    if index + 1 < len(OFFSETS):
        check(start_lag >= total - (OFFSETS[index + 1] - offset) * 1000, "next_start_lag")
    if late:
        overdue = bisect_right(OFFSETS, offset + lag - 1000) - index
        check(late >= overdue, "late_count")
    if late == 1:
        # A second, different maximum already at the threshold proves
        # there was more than one late admission.
        check(
            (start_lag < 1000000 or start == start_lag)
            and (enqueue < 1000000 or commit == enqueue),
            "late_count",
        )
    tick = integer(p["slowest_tick"], 1, 192)
    post = integer(p["slowest_post_tick"], 1, 192)
    runtime = integer(p["max_tick_us"], 1)
    accounting = integer(p["max_post_tick_us"])
    over = integer(p["ticks_at_least_round_budget"], 0, 192)
    check((over > 0) == (runtime >= LIMITS["round_ms"] * 1000), "tick_overrun")
    durations = {tick: runtime}
    durations[post] = durations.get(post, 0) + accounting
    for number, duration in durations.items():
        # The next scheduled event follows the preceding tick and its checks
        # at exactly the same nominal instant. Last tick has no next event.
        ceiling = start_lag if number < 192 else (elapsed - 1920000) * 1000 + 999
        check(duration <= ceiling, "tick_duration")
    return p


def rule_template(slot, count, done, p95, oldest):
    return dict(
        slot=slot,
        version=1,
        category="access",
        quota=6,
        daily_selector_limit=1200,
        active=True,
        mode="resume",
        scan_through=count,
        completed_through=done,
        input=count,
        completed=done,
        failed=0,
        waiting=count - done,
        running=0,
        skipped=0,
        transferred=0,
        unreviewed=count - done,
        selector_reservations=done,
        completed_wait_p95_ms=p95,
        oldest_wait_ms=oldest,
        skip_reasons={},
        failure_history={},
        local_fallback={},
        decisions={"review_automation": done},
        manually_resolved=0,
    )


def waits(clock, rounds, tick, count, done):
    delays = sorted(clock[rounds[i]] - OFFSETS[i] for i in range(done))
    return delays[(95 * done - 1) // 100], clock[tick] - OFFSETS[done] if count > done else 0


def stages_check(x, rounds, stages, times=None):
    # Without a closed snapshot the report contains a percentile, not its
    # samples. Bound it by the earliest schedule and latest measured starts.
    earliest = {n: n * 10000 for n in stages}
    latest = {n: v + x["pacing"]["max_start_lag_us"] // 1000 for n, v in earliest.items()}
    latest[192] = x["wall_elapsed_ms"]
    low, high = (times, times) if times is not None else (earliest, latest)
    output = {}
    for name, tick in STAGES.items():
        r = x[name]
        fields(r, "limits round events manual_queue_first_100 rules")
        count, done = stages[tick]
        integer(r["events"], count, count)
        integer(r["round"], tick, tick)
        exact(r["limits"], LIMITS, "budget")
        exact(r["manual_queue_first_100"], [], "manual_queue")
        check(type(r["rules"]) is list and len(r["rules"]) == 8, "rule_count")

        pmin, omin = waits(low, rounds, tick, count, done)
        pmax, omax = waits(high, rounds, tick, count, done)
        p95 = integer(r["rules"][0]["completed_wait_p95_ms"], pmin, pmax)
        oldest = integer(r["rules"][0]["oldest_wait_ms"], omin, omax)
        for slot, rule in enumerate(r["rules"], 1):
            exact(rule, rule_template(slot, count, done, p95, oldest), "rule_totals")
        output[name] = dict(
            events=count,
            completed=done * 8,
            reserved=done * 8,
            waiting=(count - done) * 8,
            wait_p95_ms=p95,
            oldest_wait_ms=oldest,
        )
    return output


def work_clock(rows, rounds, x):
    # The queue stores one claim time for all lanes in a given tick.
    times = {}
    n = 0
    for slot, seq, tick, started in rows:
        lane, offset = divmod(n, len(OFFSETS))
        check(slot == lane + 1 and seq == offset + 1 and tick == rounds[offset], "claim_order")
        ms = integer(started) - BASE
        upper = tick * 10000 + x["pacing"]["max_start_lag_us"] // 1000
        if tick == 192:
            upper = x["wall_elapsed_ms"]
        check(tick * 10000 <= ms <= upper and times.setdefault(tick, ms) == ms, "claim_clock")
        n += 1
    check(
        n == 8160 and len(times) == 192 and list(times.values()) == sorted(times.values()), "claims"
    )
    p = x["pacing"]
    peak = p["slowest_admission"]
    offset = peak["planned_offset_ms"]
    check(times[offset // 10000 + 1] >= offset + peak["total_us"] // 1000, "claim_before_admission")
    for tick, ms in times.items():
        # The claim clock is sampled before Tick, followed by reporting
        # and then the first admission of the next ten-second interval.
        spent = (ms - tick * 10000) * 1000
        if tick == p["slowest_tick"]:
            spent += p["max_tick_us"]
        if tick == p["slowest_post_tick"]:
            spent += p["max_post_tick_us"]
        upper = p["max_start_lag_us"]
        if tick == 192:
            upper = (x["wall_elapsed_ms"] - 1920000) * 1000 + 999
        elif offset == tick * 10000:
            upper = peak["start_lag_us"]
        check(spent <= upper, "elapsed_tick")
    return times


def read_claims(db, rounds, x):
    db.execute("PRAGMA query_only=ON")
    db.execute("PRAGMA trusted_schema=OFF")
    db.execute("PRAGMA temp_store=MEMORY")
    catalog = db.execute(
        "SELECT type,name,tbl_name,sql FROM sqlite_schema ORDER BY type,name LIMIT 16"
    ).fetchall()
    check(digest(wire(catalog)) == CATALOG, "sqlite_schema")
    totals = db.execute("""SELECT (SELECT count(*) FROM fair_home),
        (SELECT count(*) FROM fair_rules), (SELECT count(*) FROM fair_events),
        (SELECT count(*) FROM fair_work)""").fetchone()
    check(totals == (1, 8, 1020, 8160), "sqlite_totals")
    rules = db.execute("""SELECT slot FROM fair_rules WHERE version=1 AND active=1
        AND category='access' AND quota=6 AND daily=1200 AND scan=1020
        AND mode='resume' AND note='' AND input=1020 ORDER BY slot""")
    check(list(rules) == [(slot,) for slot in range(1, 9)], "sqlite_rules")
    events = db.execute("""SELECT seq,received FROM fair_events WHERE revision=1
        AND category='access' AND event=printf('50000000-0000-4000-8000-%012x',seq)
        ORDER BY seq""")
    check(list(events) == [(i + 1, BASE + t) for i, t in enumerate(OFFSETS)], "sqlite_events")
    rows = db.execute("""SELECT w.slot,w.seq,w.round,w.started FROM fair_work w
        JOIN fair_events e ON e.seq=w.seq AND e.task=w.task AND e.revision=w.revision
        WHERE w.version=1 AND w.state='done' AND w.reserved=1 AND w.deadline=0
        AND w.reason='' AND w.failure='' AND w.decision='review_automation'
        AND w.day=w.started/86400000 ORDER BY w.slot,w.seq""")
    times = work_clock(rows, rounds, x)
    home = db.execute(
        """SELECT count(*) FROM fair_home WHERE scope=? AND limits=?
        AND next_slot=1 AND next_call=1 AND round=192 AND clock=?""",
        (digest(wire(SCOPE)), wire(LIMITS), BASE + times[192]),
    ).fetchone()
    check(home == (1,), "sqlite_home")
    return times


def closed_clock(path, pin, rounds, x):
    _, before = pinned(path, pin, True)
    with closing(sqlite3.connect(path.as_uri() + "?mode=ro&immutable=1", uri=True)) as db:
        times = read_claims(db, rounds, x)
    check(state(path, True) == before, "snapshot_changed")
    return times


def audit(path, pin, closed_db=None, db_pin=None):
    check((closed_db is None) == (db_pin is None), "snapshot_pin_pair")
    data, _ = pinned(Path(path).absolute(), pin)
    doc = json.loads(data.decode("utf-8-sig"), object_pairs_hook=unique)
    fields(doc, "external_model field_authorized format human_acceptance result")
    check(
        doc["format"] == "sahara-fairness-lab-v1"
        and doc["external_model"] is False
        and doc["field_authorized"] is False
        and doc["human_acceptance"] is False,
        "scope",
    )
    x = doc["result"]
    fields(
        x,
        "clock steady burst end drain_seconds local_invocations wall_elapsed_ms "
        "max_admission_lag_ms pacing synthetic_profile_met",
    )
    check(x["clock"] == "synthetic_monotonic_10s", "monotonic_required")
    integer(x["local_invocations"], 8160, 8160)
    p = pacing(x)
    rounds, stages, drain_tick = schedule()
    times = None
    if closed_db is not None:
        times = closed_clock(Path(closed_db).absolute(), db_pin, rounds, x)
    metrics = stages_check(x, rounds, stages, times)
    # The persisted claim timestamp precedes the drain query. Its exact
    # completion time is only known through the report's ceiling in seconds.
    earliest = times[drain_tick] if times else drain_tick * 10000
    latest = min(x["wall_elapsed_ms"], drain_tick * 10000 + p["max_start_lag_us"] // 1000)
    drain = integer(
        x["drain_seconds"], (earliest - 1320000) // 1000 + 1, (latest - 1320000) // 1000 + 1
    )
    failures = []
    if p["admissions_at_least_1s"] > 0 or x["max_admission_lag_ms"] >= 1000:
        failures.append("admission_lag")
    if drain > 600:
        failures.append("drain_time")
    if metrics["steady"]["wait_p95_ms"] > 30000:
        failures.append("steady_p95")
    check(x["synthetic_profile_met"] is (not failures), "reported_verdict")
    return dict(
        format="sahara-fairness-audit-v1",
        report_sha256=pin,
        sqlite_sha256=db_pin,
        status="over_limit" if failures else "lab_pass",
        violations=failures,
        sqlite_reconciled=times is not None,
        field_verified=False,
        timing_source="pinned_report",
        max_claim_lag_ms=max(t - n * 10000 for n, t in times.items()) if times else None,
        wait_basis="closed_claim_timestamps" if times else "report_with_schedule_bounds",
        limitations=["synthetic_only", "no_per_arrival_monotonic_trace", "no_field_authority"],
        rules=8,
        admissions=p["admissions"],
        ticks=p["ticks"],
        stages=metrics,
        wall_elapsed_ms=x["wall_elapsed_ms"],
        drain_seconds=drain,
        max_admission_lag_ms=x["max_admission_lag_ms"],
        admissions_at_least_1s=p["admissions_at_least_1s"],
        slowest_admission=p["slowest_admission"],
        max_start_lag_us=p["max_start_lag_us"],
        max_enqueue_us=p["max_enqueue_us"],
        slowest_tick=p["slowest_tick"],
        max_tick_us=p["max_tick_us"],
        ticks_at_least_round_budget=p["ticks_at_least_round_budget"],
        selector_timeouts=p["selector_timeouts"],
    )


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("report", type=Path)
    parser.add_argument("--sha256", required=True, help="independently retained report SHA-256")
    parser.add_argument(
        "--closed-db", type=Path, help="only a closed, standalone synthetic lab copy"
    )
    parser.add_argument("--db-sha256", help="independently retained SHA-256 of that closed copy")
    args = parser.parse_args(argv)
    try:
        result = audit(args.report, args.sha256, args.closed_db, args.db_sha256)
    except (
        OSError,
        ValueError,
        TypeError,
        KeyError,
        IndexError,
        RecursionError,
        sqlite3.Error,
        OverflowError,
    ) as exc:
        result = {
            "status": "invalid",
            "reason": str(exc) if isinstance(exc, Invalid) else "unreadable_or_invalid",
            "field_verified": False,
        }
    print(json.dumps(result, sort_keys=True))
    return {"lab_pass": 0, "over_limit": 1, "invalid": 2}[result["status"]]


if __name__ == "__main__":
    sys.exit(main())
