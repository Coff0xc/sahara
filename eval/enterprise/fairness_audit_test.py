"""Offline E36 contract fixtures only. No benchmark run or database creation."""

import io
import json
import tempfile
import unittest
from contextlib import redirect_stdout
from pathlib import Path
from unittest.mock import patch

if __package__:
    from . import fairness_audit as audit
else:
    import fairness_audit as audit


def fixture():
    # Test-only input. Counts and nearest-rank waits are explicit here, not
    # copied from an actual customer or derived by the auditor under test.
    def stage(tick, count, done, wait, oldest):
        rules = []
        for slot in range(1, 9):
            rules.append(
                dict(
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
                    completed_wait_p95_ms=wait,
                    oldest_wait_ms=oldest,
                    skip_reasons={},
                    failure_history={},
                    local_fallback={},
                    decisions={"review_automation": done},
                    manually_resolved=0,
                )
            )
        return dict(
            limits=dict(jobs=48, selector_calls=48, round_ms=1000, timeout_ms=200),
            round=tick,
            events=count,
            rules=rules,
            manual_queue_first_100=[],
        )

    return dict(
        format="sahara-fairness-lab-v1",
        human_acceptance=False,
        external_model=False,
        field_authorized=False,
        result=dict(
            clock="synthetic_monotonic_10s",
            steady=stage(120, 600, 600, 10000, 0),
            burst=stage(132, 720, 672, 31000, 48000),
            end=stage(192, 1020, 1020, 74000, 0),
            drain_seconds=481,
            local_invocations=8160,
            wall_elapsed_ms=1920500,
            max_admission_lag_ms=999,
            synthetic_profile_met=True,
            pacing=dict(
                admissions=1020,
                admissions_at_least_1s=0,
                max_start_lag_us=500000,
                max_enqueue_us=700499,
                slowest_admission=dict(
                    planned_offset_ms=1416000,
                    start_lag_us=299499,
                    enqueue_us=700499,
                    total_us=999999,
                ),
                ticks=192,
                slowest_tick=123,
                max_tick_us=400000,
                ticks_at_least_round_budget=0,
                slowest_post_tick=132,
                max_post_tick_us=12000,
                selector_timeouts=0,
            ),
        ),
    )


def lag(r, us):
    r.update(max_admission_lag_ms=us // 1000, synthetic_profile_met=False)
    p = r["pacing"]
    p.update(admissions_at_least_1s=1, max_start_lag_us=us - 700499)
    p["slowest_admission"].update(start_lag_us=us - 700499, total_us=us)
    p["max_tick_us"] = 250000


def claims():
    for slot in range(1, 9):
        for seq in range(1, 1021):
            if seq <= 600:
                tick = (seq + 4) // 5
            elif seq <= 960:
                tick = 120 + (seq - 600 + 5) // 6
            else:
                tick = 180 + (seq - 960 + 4) // 5
            yield (slot, seq, tick, 1700000040000 + tick * 10000)


class FairnessAuditTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.path = Path(tmp.name) / "synthetic-test-input.json"

    def execute(self, doc, expected, *, pin=None, extra=()):
        raw = doc if isinstance(doc, bytes) else json.dumps(doc).encode()
        self.path.write_bytes(raw)
        with redirect_stdout(io.StringIO()) as output:
            code = audit.main(
                [str(self.path), "--sha256", audit.digest(raw) if pin is None else pin, *extra]
            )
        self.assertNotIn(str(self.path), output.getvalue())
        result = json.loads(output.getvalue())
        self.assertEqual(code, expected, result)
        self.assertIs(result["field_verified"], False)
        self.assertEqual(result["status"], ("lab_pass", "over_limit", "invalid")[code])
        return result

    def test_full_synthetic_contract_only(self):
        result = self.execute(fixture(), 0)
        self.assertFalse(result["sqlite_reconciled"])
        self.assertEqual(result["wait_basis"], "report_with_schedule_bounds")
        self.assertEqual(result["stages"]["end"]["reserved"], 8160)
        self.assertEqual(result["stages"]["burst"]["waiting"], 384)
        self.assertEqual(result["violations"], [])

    def test_exact_one_second_is_a_valid_failure(self):
        doc = fixture()
        lag(doc["result"], 1000000)
        self.assertEqual(self.execute(doc, 1)["violations"], ["admission_lag"])
        doc["result"]["synthetic_profile_met"] = True
        self.assertEqual(self.execute(doc, 2)["reason"], "reported_verdict")

    def test_additional_measured_limits(self):
        doc = fixture()
        r = doc["result"]
        lag(r, 121500000)
        r["pacing"]["admissions_at_least_1s"] = 61
        for rule in r["steady"]["rules"]:
            rule["completed_wait_p95_ms"] = 30001
        r["drain_seconds"] = 601
        self.assertEqual(
            self.execute(doc, 1)["violations"], ["admission_lag", "drain_time", "steady_p95"]
        )
        r["drain_seconds"] = 600
        for rule in r["steady"]["rules"]:
            rule["completed_wait_p95_ms"] = 30000
        self.assertEqual(self.execute(doc, 1)["violations"], ["admission_lag"])

    def test_rejects_shortcuts_and_accounting_drift(self):
        for mutate in (
            lambda r: r.update(clock="synthetic_accelerated_10s"),
            lambda r: r.update(wall_elapsed_ms=1919999),
            lambda r: r.update(local_invocations=8159),
            lambda r: r.update(drain_seconds=480),
            lambda r: r["steady"]["rules"].pop(),
            lambda r: r["steady"]["rules"][0].update(active=1),
            lambda r: r["burst"].update(round=131),
            lambda r: r["burst"]["limits"].update(timeout_ms=201),
            lambda r: r["burst"]["rules"][4].update(waiting=47),
            lambda r: r["burst"]["rules"][7].update(scan_through=719),
            lambda r: r["end"].update(events=1019),
            lambda r: r["end"]["rules"][0].update(slot=2),
            lambda r: r["end"]["rules"][0].update(selector_reservations=1019),
            lambda r: r["end"]["rules"][0].update(completed=False),
            lambda r: r["end"]["rules"][0].update(completed_through=1019),
            lambda r: r["end"]["rules"][0].update(failure_history={"timeout": 1}),
            lambda r: r["end"]["rules"][0].update(decisions={"review_automation": 1019}),
        ):
            with self.subTest(line=mutate.__code__.co_firstlineno):
                doc = fixture()
                mutate(doc["result"])
                self.execute(doc, 2)

    def test_rejects_impossible_clocks(self):
        doc = fixture()
        r = doc["result"]
        lag(r, 3371243)
        self.assertEqual(self.execute(doc, 2)["reason"], "late_count")
        r["pacing"]["admissions_at_least_1s"] = 2
        self.execute(doc, 1)
        r["pacing"]["max_start_lag_us"] = 1371242
        r["pacing"]["slowest_admission"].update(start_lag_us=670, enqueue_us=3370573)
        r["pacing"]["max_enqueue_us"] = 3370573
        self.assertEqual(self.execute(doc, 2)["reason"], "next_start_lag")
        for mutate in (
            lambda p: p.update(admissions=1019),
            lambda p: p.update(admissions_at_least_1s=1),
            lambda p: p.update(ticks=191),
            lambda p: p.update(selector_timeouts=1),
            lambda p: p.update(ticks_at_least_round_budget=1),
            lambda p: p.update(slowest_tick=193),
            lambda p: p.update(max_tick_us=900000),
            lambda p: p.update(slowest_post_tick=0),
            lambda p: p["slowest_admission"].update(planned_offset_ms=1417000),
            lambda p: p["slowest_admission"].update(total_us=999996),
            lambda p: p["slowest_admission"].update(start_lag_us=300000),
        ):
            with self.subTest(line=mutate.__code__.co_firstlineno):
                doc = fixture()
                mutate(doc["result"]["pacing"])
                self.execute(doc, 2)

    def test_rejects_unknown_source_unpinned_or_duplicate_data(self):
        self.execute(fixture(), 2, pin="")
        self.execute(fixture(), 2, pin="0" * 64)
        self.execute(b'{"format":1,"format":2}', 2)
        doc = fixture()
        doc["human_acceptance"] = True
        self.execute(doc, 2)
        doc = fixture()
        doc["extra"] = "private-canary"
        self.assertNotIn("private-canary", str(self.execute(doc, 2)))
        with patch.object(audit.sqlite3, "connect") as opening:
            self.execute(fixture(), 2, extra=("--closed-db", str(self.path)))
            self.execute(fixture(), 2, extra=("--db-sha256", "a" * 64))
            self.execute(
                fixture(), 2, extra=("--closed-db", str(self.path), "--db-sha256", "a" * 64)
            )
            opening.assert_not_called()

    def test_fixed_claim_schedule_uses_all_eight_lanes(self):
        rows = list(claims())
        rounds, stages, first_empty = audit.schedule()
        self.assertEqual(first_empty, 180)
        x = fixture()["result"]
        times = audit.work_clock(rows, rounds, x)
        self.assertEqual(len(times), 192)
        audit.stages_check(x, rounds, stages, times)
        for bad in (rows[1:], rows[:-1], rows[:500] + rows[501:], rows[::-1]):
            with self.assertRaises(audit.Invalid):
                audit.work_clock(bad, rounds, x)
        rows[-1] = (8, 1020, 192, 1700001960001)
        with self.assertRaises(audit.Invalid):
            audit.work_clock(rows, rounds, x)
        for rule in x["burst"]["rules"]:
            rule["completed_wait_p95_ms"] += 1
        # An aggregate in the plausible range is still wrong if the
        # persisted claims establish a different nearest-rank value.
        audit.stages_check(x, rounds, stages)
        with self.assertRaises(audit.Invalid):
            audit.stages_check(x, rounds, stages, times)

    def test_only_immutable_read_connections_and_stable_snapshots(self):
        # Exercise the connection boundary without writing a database or
        # asking SQLite to inspect any live process's files.
        db = self.path.with_name("sahara-review-lab.db")
        for changed in (False, True):
            with (
                self.subTest(changed=changed),
                patch.object(audit, "pinned", return_value=(b"", "original")),
                patch.object(audit.sqlite3, "connect") as connect,
                patch.object(audit, "read_claims", return_value={192: 1920000}),
                patch.object(audit, "state", return_value="changed" if changed else "original"),
            ):
                if changed:
                    with self.assertRaisesRegex(audit.Invalid, "snapshot_changed"):
                        audit.closed_clock(db, "a" * 64, (), {})
                else:
                    self.assertEqual(audit.closed_clock(db, "a" * 64, (), {}), {192: 1920000})
                connect.assert_called_once_with(db.as_uri() + "?mode=ro&immutable=1", uri=True)
                connect.return_value.close.assert_called_once_with()

    def test_live_sidecars_fail_before_snapshot_is_opened(self):
        db = self.path.with_name("sahara-review-lab.db")
        original = Path.lstat
        self.path.write_text("ordinary test file", encoding="utf-8")
        regular = self.path.stat()
        for suffix in ("-wal", "-shm", "-journal"):
            marker = db.with_name(db.name + suffix)

            def synthetic_stat(path, marker=marker):
                if path in (db, marker):
                    return regular
                return original(path)

            with (
                self.subTest(suffix=suffix),
                patch.object(Path, "lstat", synthetic_stat),
                patch.object(audit.sqlite3, "connect") as connect,
                self.assertRaisesRegex(audit.Invalid, "sqlite_sidecar"),
            ):
                audit.closed_clock(db, "a" * 64, (), {})
            connect.assert_not_called()


if __name__ == "__main__":
    unittest.main()
