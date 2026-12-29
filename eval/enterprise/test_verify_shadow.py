"""Unit checks on local synthetic board entries, no executable invocation."""
import unittest

if __package__:
    from .verify_shadow import compare, evaluate, registration, wrong_publications
else:
    from verify_shadow import compare, evaluate, registration, wrong_publications


def frame(at, change=None, invalid=None):
    return {"at_ms": at, "action": "local", "changes": change or [], "invalidated": invalid or []}


def decision(claim, final):
    return {"verdict": final, "metrics": {"wrong_conclusions": 1},
            "trace": {"steps": [{"kind": "fact"}, {"kind": "conclusion"}]},
            "timeline": [frame(10, [{"step": 1, "claim": claim}]), frame(20, [{"step": 2, "claim": claim}])]}


class ShadowTests(unittest.TestCase):
    def test_history_pin(self):
        self.assertFalse(registration()["sharing"])

    def test_registration_cannot_be_swapped_or_extended(self):
        from unittest.mock import patch
        from pathlib import Path
        selected = registration()["registration_sha256"]
        self.assertEqual(registration(selected)["registration_sha256"], selected)
        with self.assertRaisesRegex(ValueError, "incorrect registration"):
            registration("0" * 64)
        real = Path.read_bytes

        def changed(path):
            raw = real(path)
            return raw + b" " if path.name == "fact_benchmark.go" else raw

        with patch.object(Path, "read_bytes", changed):
            with self.assertRaisesRegex(ValueError, "unregistered policy"):
                registration()

    def test_wrong_publications_are_not_erased_by_final_outcome(self):
        arm = decision("normal", "anomaly")
        errors, states = wrong_publications(arm, "anomaly")
        self.assertEqual([s[2] for s in states], ["provisional", "local"])
        self.assertIsNone(errors[0]["withdrawn_ms"])
        arm["timeline"].append(frame(35, invalid=[1, 2]))
        self.assertEqual(wrong_publications(arm, "anomaly")[0][0]["delay_ms"], 15)
        arm["timeline"].append(frame(40, invalid=[2]))
        with self.assertRaisesRegex(ValueError, "duplicate withdrawal"):
            wrong_publications(arm, "anomaly")

    def test_missing_evidence_and_manual_cost_not_zero(self):
        arm = decision("normal", "unknown")
        report = {"cases": [{"id": 1, "truth": "anomaly", "review": arm}],
                  "review": {"false_positives": 0, "correct": 0, "wrong_conclusions": 1, "abstained": 1}}
        values, _ = evaluate(report, "review")
        self.assertEqual(values["unresolved"], 1)
        self.assertEqual(values["abnormal_missed_including_unknown"], 1)
        self.assertIsNone(values["manual_minutes_per_100"])
        self.assertIsNone(values["withdrawn_only_p95_ms"])
        report["review"]["abstained"] = 0
        with self.assertRaisesRegex(ValueError, "unknown mismatch"):
            evaluate(report, "review")

    def test_clock_and_changed_stream(self):
        arm = decision("normal", "unknown")
        arm["timeline"].append(frame(1, invalid=[2]))
        with self.assertRaisesRegex(ValueError, "regressing clock"):
            wrong_publications(arm, "anomaly")
        src = dict(seed=23, collect=False, collection=dict(original_sha256="a", reserve_sha256="b"), cases=[])
        with self.assertRaisesRegex(ValueError, "denominator"):
            compare(src, dict(src, collect=True))
        with self.assertRaisesRegex(ValueError, "source"):
            compare(src, dict(src, collect=True, collection=dict(original_sha256="c", reserve_sha256="b")))


if __name__ == "__main__":
    unittest.main()
