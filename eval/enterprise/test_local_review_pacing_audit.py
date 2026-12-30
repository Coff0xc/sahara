import copy
import unittest

from eval.enterprise.local_review_pacing_audit import reconcile


class LocalReviewPacingAuditTest(unittest.TestCase):
    def trace(self):
        arrivals = []
        completions = []
        sequence = 0
        audit = 0
        for i in range(1020):
            seconds = 2 * i if i < 600 else 1200 + i - 600 if i < 720 else 1320 + 2 * (i - 720)
            sequence += 1
            arrivals.append({"sequence": sequence, "planned_ms": seconds * 1000,
                             "accepted_us": seconds * 1_000_000 + 1000})
            for slot in range(1, 9):
                audit += 1
                completions.append({"slot": slot, "sequence": sequence, "audit_id": audit,
                                    "observed_us": seconds * 1_000_000 + 2000,
                                    "record_sha256": "a" * 64})
        return {"format": "sahara-local-review-pacing-v1", "mode": "full", "steady": 600,
                "burst": 120, "recovery": 300, "elapsed_us": 1920_000_000,
                "burst_drain_us": 3000, "audit_verified": True, "model_reservations": 0,
                "unexpected_omissions": 0, "arrivals": arrivals, "completions": completions}

    def test_full_count_and_thresholds(self):
        trace = self.trace()
        report = reconcile(trace)
        self.assertEqual(report["completions"], 8160)
        self.assertTrue(report["profile_met"])
        trace["arrivals"][0]["accepted_us"] = 1_001_000
        for item in trace["completions"][:8]:
            item["observed_us"] = 1_002_000
        self.assertFalse(reconcile(trace)["profile_met"])

    def test_rejects_lost_duplicate_or_unsettled_work(self):
        trace = self.trace()
        missing = copy.deepcopy(trace)
        missing["completions"].pop()
        with self.assertRaisesRegex(ValueError, "completion_coverage"):
            reconcile(missing)
        trace["completions"][1]["slot"] = 1
        with self.assertRaisesRegex(ValueError, "completion_binding"):
            reconcile(trace)
        trace = self.trace()
        trace["burst_drain_us"] = 1_000_000
        trace["completions"][720 * 8]["observed_us"] = 1_322_000_000
        with self.assertRaisesRegex(ValueError, "drain_with_outstanding_work"):
            reconcile(trace)


if __name__ == "__main__":
    unittest.main()
