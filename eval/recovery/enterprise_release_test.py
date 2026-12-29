"""Offline contract tests. No field evidence or deployment is created."""

import contextlib
import io
import json
import tempfile
import time
import unittest
from pathlib import Path
from types import SimpleNamespace

if __package__:
    from . import enterprise_release as release
    from .enterprise_gates_test import Fixture, envelope, put
else:
    import enterprise_release as release
    from enterprise_gates_test import Fixture, envelope, put

gates = release.gates


class ReleaseChecks(unittest.TestCase):
    def setUp(self):
        workspace = tempfile.TemporaryDirectory()
        self.addCleanup(workspace.cleanup)
        self.base = Path(workspace.name)

    def candidate(self, aliases=("north",), full=False):
        f = Fixture(self.base, aliases, full=full)
        rollout = {
            "format": "sahara-rollout-v1",
            "index_sha256": f.pin,
            "automatic_sharing": False,
            "sites": {},
        }
        for i, alias in enumerate(aliases, 1):
            folder = f.root / alias
            rollout["sites"][alias] = dict(
                region="west",
                order=i,
                max_events_per_second=500,
                support_utc=[0, 24],
                on_call="watch",
                rollback_owner="rollback",
                emergency_owner="stop",
                retirement_owner="retire",
                budget_sha256=put(folder / "study" / "budget.json", {"version": 1}),
                exclusions=sorted(gates.P0 - set(f.frozen["reports"])),
                scope_sha256=put(folder / "scope.txt", b"synthetic scope"),
            )
        put(f.root / "rollout.json", rollout)
        return f, rollout

    def test_two_sites_fail_closed_without_executing_evidence(self):
        f, _ = self.candidate(("north", "east"))
        f.approve_test_records()
        program = f.root / "sahara.bin"
        with self.assertRaisesRegex(gates.Invalid, "verifier_pin"):
            release.trusted_program(f.root, program, f.binary)
        args = [
            "--root",
            str(f.root),
            "--index",
            str(f.index),
            "--trust",
            str(f.trust),
            "--sahara",
            str(program),
            "--study",
            str(program),
            "--sahara-sha256",
            f.binary,
            "--study-sha256",
            f.binary,
        ]
        started = time.perf_counter()
        with contextlib.redirect_stdout(io.StringIO()) as output:
            self.assertEqual(release.main(args), 2)
        report = json.loads(output.getvalue())
        self.assertFalse(report["field_authorized"])
        self.assertFalse(report["automatic_sharing"])
        self.assertEqual(report["regions"]["west"]["order"], ["north", "east"])
        for row in report["sites"].values():
            self.assertEqual(row["status"], "pending")
            self.assertIn("synthetic_only", row["pending"])
        print(
            f"sites=2 pending elapsed_ms={(time.perf_counter() - started) * 1000:.2f}"
        )

    def test_sequence_scope_and_version(self):
        f, plan = self.candidate(("north", "east"), True)
        schedule = release.schedule(f.root, f.frozen)
        self.assertEqual(len(schedule[2]["west"]), 2)
        self.assertEqual(len(f.frozen["reports"]), 40)
        for key, value in (
            ("order", 1),
            ("max_events_per_second", True),
            ("support_utc", [23, 12]),
            ("on_call", ""),
            ("exclusions", ["E01"]),
            ("scope_sha256", "0" * 64),
        ):
            bad = json.loads(json.dumps(plan))
            bad["sites"]["east"][key] = value
            put(f.root / "rollout.json", bad)
            with self.subTest(key=key), self.assertRaises(gates.Invalid):
                release.schedule(f.root, f.frozen)
        for key, value in (("index_sha256", "e" * 64), ("automatic_sharing", True)):
            put(f.root / "rollout.json", dict(plan, **{key: value}))
            with self.assertRaisesRegex(gates.Invalid, "rollout_binding"):
                release.schedule(f.root, f.frozen)
        put(f.root / "rollout.json", plan)
        put(f.root / "north" / "study" / "budget.json", {"version": 2})
        with self.assertRaisesRegex(gates.Invalid, "scope_changed"):
            release.schedule(f.root, f.frozen)

    def test_daily_index_uses_unique_signed_receipts(self):
        f, _ = self.candidate()
        plan = gates.parse((f.root / "north" / "pilot.json").read_bytes())["body"]
        receipts = self.base / "receipts"
        pin = f.plans["north"]
        days = []
        before = []
        start = plan["spec"]["start_utc"]
        now = start + 31 * gates.DAY
        for d in range(1, 31):
            head = gates.digest(f"synthetic day {d}".encode())
            days.append(
                dict(day=d, day_sha256=head, witnessed=True, missing=0, due_slots=288, captured=288)
            )
            body = dict(
                format="sahara-pilot-witness-v1",
                plan_sha256=pin,
                day=d,
                count=288,
                head=head,
                reviewed_utc=start + d * gates.DAY + 60,
            )
            receipt = put(receipts / f"review-{d:02}.pilot.json", envelope(body, f.keys["north"]))
            before.append((head, receipt))

        def compute():
            return release.daily_index(plan, pin, days, before, receipts, now)

        index, last = compute()
        self.assertEqual(len(index), 30)
        self.assertEqual(last, start + 30 * gates.DAY + 60)
        days[15]["captured"] -= 1
        with self.assertRaisesRegex(gates.Invalid, "daily_index"):
            compute()
        days[15]["captured"] += 1
        self.assertEqual(compute()[0], index)
        path = receipts / "review-30.pilot.json"
        replay = (receipts / "review-29.pilot.json").read_bytes()
        before[-1] = (head, put(path, replay))
        with self.assertRaisesRegex(gates.Invalid, "daily_index"):
            compute()
        body["reviewed_utc"] = now + 1
        before[-1] = (head, put(path, envelope(body, f.keys["north"])))
        with self.assertRaisesRegex(gates.Invalid, "numeric_range"):
            compute()

    def test_material_inventory_and_role_separation(self):
        f, _ = self.candidate()
        root = f.root / "north" / "study"
        plan = gates.parse((f.root / "north" / "pilot.json").read_bytes())["body"]
        with self.assertRaisesRegex(gates.Invalid, "role_overlap"):
            release.separate(f.root, f.trust, ["release", "release"], plan)
        with self.assertRaisesRegex(gates.Invalid, "unsupported_pilot"):
            release.observation_index(
                f.root, "north", (None, plan), f.frozen, {}, SimpleNamespace(), f.now
            )
        for name in release.STUDY.values():
            put(root / name, b"synthetic")
        put(root / "ledgers" / "trial.json", b"synthetic record")
        sha = put(root / "walkthroughs" / "log", b"synthetic walkthrough")
        put(root / "walkthroughs.ndjson", {"walkthrough_sha256": sha})
        before = release.inventory(root)
        put(root / "ledgers" / "trial.json", b"changed")
        self.assertNotEqual(before, release.inventory(root))
        put(root / "walkthroughs" / "log", b"changed")
        with self.assertRaisesRegex(gates.Invalid, "walkthrough_exhibits"):
            release.inventory(root)


if __name__ == "__main__":
    unittest.main()
