"""Only deterministic synthetic inputs. No traffic, subprocesses or databases."""

import io
import json
import runpy
import tempfile
import unittest
from contextlib import redirect_stdout
from pathlib import Path

T = runpy.run_path(str(Path(__file__).resolve().with_name("enterprise_tiers.py")))
START = 1700000000


def budget():
    sites = {}
    for name in ("east", "west"):
        sites[name] = dict(
            queue_id="q-" + name,
            queue_events=100,
            readers=5,
            reads_per_second=5,
            event_bytes=1000,
            retention_days=1,
            p95_ms=500,
            p99_ms=1000,
            read_p99_ms=400,
            recovery_seconds=600,
            cost_limit_micros_per_million=6000,
        )
    profiles = {
        mode: dict(binary_sha256=str(i) * 64, environment_sha256="a" * 64)
        for i, mode in enumerate(T["MODES"], 1)
    }
    return dict(
        format=T["BUDGET"],
        kind="synthetic",
        region="lab",
        currency="CNY",
        registered_at=START - 1,
        sites=sites,
        affected_site="east",
        profiles=profiles,
        tiers={"small": {"east": 10, "west": 4}, "large": {"east": 20, "west": 8}},
        limits=dict(
            peak_eps=40,
            queue_events=200,
            storage_bytes=5000000000,
            min_fallback_requests=1,
            min_replay_requests=2,
            reserve_bytes=100000000,
            cost_limit_micros_per_million=6000,
        ),
    )


def sample(plan, signature, index, tier="small", mode="regional"):
    start = START + 6000 * index
    overlay = dict(
        affected_site="east",
        fallback_requests=1,
        fallback_completed=1,
        replay_requests=2,
        replay_confirmed=2,
        expired_writes=0,
        duplicate_effects=0,
    )
    if mode == "regional":
        overlay["exit"] = dict(
            apis=["a", "b"], workers=["w", "v"], instance="a", exit_s=3700, ready_s=3710
        )
    row = dict(
        format=T["REPORT"],
        kind="synthetic",
        budget_sha256=signature,
        mode=mode,
        run_id=f"test-{index}",
        tier=tier,
        started_at=start,
        ended_at=start + T["DURATION"],
        profile=plan["profiles"][mode],
        sites={},
        overlay=overlay,
        free_bytes=[500000000] * 5700,
    )
    for site, eps in plan["tiers"][tier].items():
        phases = {}
        n = 0
        for name, seconds, factor in T["PHASES"]:
            rate = eps * factor
            events = rate * seconds
            reads = [5] * seconds
            reads[0] += index
            phases[name] = dict(
                sent=[rate] * seconds,
                durable=[rate] * seconds,
                acked=[rate] * seconds,
                pending=[0] * seconds,
                peak=[1] * seconds,
                readers=[5] * seconds,
                reads=reads,
                event_bytes=events * 1000,
                rejected=0,
                failed=0,
                read_errors=0,
                cost_micros=100 if site == "east" else 35,
                read_ms=[[50, sum(reads)]],
                enqueue_ack_ms=[[10, events - events // 20], [700, events // 20]],
            )
            n += events
        fingerprint = T["digest"](f"synthetic:{site}:{index}".encode())
        ledgers = {
            key: dict(content_sha256=fingerprint, ranges=[[1, n]])
            for key in ("sent", "durable", "confirmed", "committed")
        }
        row["sites"][site] = dict(
            queue_id="q-" + site,
            queue_events=100,
            seed_sessions=100000,
            seed_encrypted_evidence=100000,
            phases=phases,
            ledgers=ledgers,
        )
    return row


def write(path, value):
    raw = json.dumps(value, sort_keys=True, separators=(",", ":")).encode()
    with path.open("xb") as out:
        out.write(raw)
    return T["digest"](raw)


def synthetic_bundle(directory):
    """Write nine mock traces in a *new* directory. No performance claim."""
    root = Path(directory)
    root.mkdir(mode=0o700)
    plan = budget()
    signature = write(root / "budget.json", plan)
    for index in range(9):
        value = sample(plan, signature, index, mode=T["MODES"][index // 3])
        write(root / f"round-{index}.json", value)


class Tiers(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.plan = budget()
        self.path = self.root / "budget.json"
        self.signature = write(self.path, self.plan)
        self.report = sample(self.plan, self.signature, 0)
        self.east = self.report["sites"]["east"]
        self.west = self.report["sites"]["west"]

    def evaluate(self, *extras):
        reports = []
        for i, value in enumerate((self.report, *extras)):
            path = self.root / f"round-{i}.json"
            write(path, value)
            reports.append(path)
        return T["evaluate"](self.path, reports)

    def test_synthetic_bundle_not_a_specification(self):
        root = self.root / "fixtures"
        synthetic_bundle(root)
        result = T["evaluate"](root / "budget.json", sorted(root.glob("round-*")))
        self.assertEqual(result["highest_contiguous_numeric_tier"], "small")
        self.assertFalse(result["capacity_approved"])
        self.assertEqual(result["specification_tiers"], [])
        self.assertIn("synthetic_only", result["issues"])
        self.assertIn("E19_measurement_incomplete", result["issues"])
        self.assertIn("overcommitted_peak_eps", result["tiers"][1]["scale_triggers"])
        self.assertEqual(result["tiers"][0]["proposed_quotas"]["east"]["peak_eps"], 20)
        self.assertEqual(result["rounds"][0]["cost_micros_per_million"], 4822)
        self.assertEqual(result["rounds"][0]["curve"]["steady"]["actual_eps"], 14)
        self.assertEqual(result["rounds"][0]["curve"]["steady"]["p95_ms"], 10)
        self.assertEqual(result["rounds"][0]["curve"]["steady"]["p99_ms"], 700)

    def test_empty_cli_and_legacy_report_do_not_qualify(self):
        old = self.root / "report.json"
        write(old, {"passed": True})
        with redirect_stdout(io.StringIO()) as stream:
            self.assertEqual(T["main"]([str(self.path), "--e19", str(old)]), 1)
        result = json.loads(stream.getvalue())
        self.assertFalse(result["e19"]["measurement_complete"])
        self.assertEqual(len(result["tiers"][0]["missing_or_invalid"]), 3)
        self.assertIsNone(result["highest_contiguous_numeric_tier"])

    def test_unbound_or_unregistered_evidence(self):
        self.report["started_at"] = START - 1
        self.report["ended_at"] -= 1
        self.report["budget_sha256"] = "0" * 64
        del self.report["sites"]["west"]
        self.report["overlay"]["exit"]["ready_s"] += 120
        row = self.evaluate()["rounds"][0]
        for reason in (
            "site_set_mismatch",
            "unbound_budget_or_profile",
            "invalid_interval",
            "missing_or_failed_overlay",
        ):
            self.assertIn(reason, row["failures"])
        self.assertIn("missing_or_invalid_site_evidence", row["sites"]["west"]["issues"])

    def test_renamed_or_overlapping_rounds(self):
        clone = sample(self.plan, self.signature, 0)
        clone["run_id"] = "renamed"
        clone["free_bytes"][0] += 1
        for row in self.evaluate(clone)["rounds"]:
            for reason in ("duplicate_report", "overlapping_runs", "reused_ledger"):
                self.assertIn(reason, row["failures"])

    def test_wrong_site_overlay_and_shared_quotas(self):
        self.report["overlay"]["affected_site"] = "west"
        self.east["queue_id"] = "q-west"
        second = sample(self.plan, self.signature, 1)
        second["overlay"]["replay_requests"] = second["overlay"]["replay_confirmed"] = 1
        first, other = self.evaluate(second)["rounds"]
        self.assertIn("missing_or_failed_overlay", first["failures"])
        self.assertIn("missing_or_failed_overlay", other["failures"])
        self.assertEqual(first["sites"]["east"]["invalid_stage"], "registration")

    def test_queue_and_retention_reservations_are_not_overbooked(self):
        self.plan["limits"].update(queue_events=190, storage_bytes=600000000)
        proposed, issues = T["quotas"](self.plan, "small")
        self.assertEqual(proposed["east"]["payload_floor_bytes"], 867100000)
        self.assertEqual(issues, ["overcommitted_queue_events", "insufficient_retention_space"])

    def test_normal_site_not_hidden_by_average(self):
        self.west["phases"]["burst"]["enqueue_ack_ms"] = [[10, 2350], [2000, 50]]
        self.west["phases"]["recovery"]["cost_micros"] *= 3
        self.report["free_bytes"][0] = 1
        result = self.evaluate()
        self.assertEqual(result["rounds"][0]["curve"]["burst"]["p99_ms"], 700)
        triggers = result["tiers"][0]["scale_triggers"]
        for reason in (
            "regional.west.burst.ack_latency",
            "regional.west.cost_over_budget",
            "regional.storage_below_reserve",
        ):
            self.assertIn(reason, triggers)

    def test_compensating_seconds_cannot_cover_a_shortfall(self):
        p = self.east["phases"]["steady"]
        p["sent"][:2] = [9, 11]
        p["readers"][2] = 4
        p["rejected"] = 1
        p["event_bytes"] -= 1
        row = self.evaluate()["rounds"][0]["sites"]["east"]
        self.assertEqual(row["phases"]["steady"]["target_shortfall"], 1)
        for reason in (
            "underfed",
            "query_underfed",
            "refusal_or_failure",
            "event_bytes_underfed",
            "queue_conservation",
        ):
            self.assertIn("steady." + reason, row["issues"])

    def test_recovery_must_stay_within_the_original_backlog(self):
        p = self.east["phases"]["recovery"]
        p["acked"][20] -= 1
        p["pending"][20:600] = [1] * 580
        p["acked"][600] += 1
        row = self.evaluate()["rounds"][0]["sites"]["east"]
        self.assertEqual(row["issues"], ["recovery_over_budget"])
        self.assertEqual(row["recovered_after_seconds"], 601)

    def test_independent_set_and_content_integrity(self):
        self.east["ledgers"]["committed"]["ranges"] = [[1, 100], [100, 59999]]
        self.west["ledgers"]["durable"]["content_sha256"] = "1" * 64
        for s in self.evaluate()["rounds"][0]["sites"].values():
            self.assertIn("ledger_gaps_duplicates_or_content_mismatch", s["issues"])

    def test_bad_histogram_and_truncated_series_not_zero(self):
        self.east["phases"]["steady"]["enqueue_ack_ms"][0][1] -= 1
        self.west["phases"]["recovery"]["pending"].pop()
        row = self.evaluate()["rounds"][0]
        self.assertNotIn("curve", row)
        for s in row["sites"].values():
            self.assertIn("missing_or_invalid_site_evidence", s["issues"])

    def test_untrusted_boolean_and_invalid_budget(self):
        self.report["passed"] = True
        self.assertIn("invalid_round_input", self.evaluate()["issues"])
        for change in (
            dict(p95_ms=True),
            dict(p99_ms=3001),
            dict(queue_id="q-east"),
            dict(recovery_seconds=601),
        ):
            plan = budget()
            plan["sites"]["west"].update(change)
            with self.assertRaises(ValueError):
                T["validate"](plan, START)
        invalid = self.root / "ambiguous.json"
        invalid.write_bytes(b'{"capacity_approved":true,"capacity_approved":true}')
        with redirect_stdout(io.StringIO()) as stream:
            self.assertEqual(T["main"]([str(invalid)]), 2)
        self.assertFalse(json.loads(stream.getvalue())["capacity_approved"])


if __name__ == "__main__":
    unittest.main()
