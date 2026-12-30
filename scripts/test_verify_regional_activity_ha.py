"""Synthetic structural counterexamples for the independent report verifier.

These test records are not an execution report or physical recovery evidence.
"""

from copy import deepcopy
import hashlib
import json
from pathlib import Path
import tempfile
import unittest
import uuid

from scripts.verify_regional_activity_ha import PHASES, SCOPE, verify, verify_report


def token(label):
    return hashlib.sha256(label.encode()).hexdigest()


def fixture():
    rounds = []
    for index in range(1, 4):
        scope = dict(SCOPE, site_lineage="site-" + token(f"lineage-{index}")[:48])
        identity = dict(format="sahara-regional-activity-authority-v1", authority_id=str(uuid.uuid4()), backend="postgres", scope=scope)
        item = dict(round=index, passed=True, field_verified=False, primary_fault="immediate", return_fault="immediate",
                    source_stopped=True, stale_prefix_rejected=True, rebuilt=True, takeover_ms=5, return_ms=7,
                    takeover_witness=str(uuid.uuid4()), return_witness=str(uuid.uuid4()), replayed_lsn=["1/10", "1/20", "1/30"])
        for name, (regional, confirmed, grants, accepted, pending) in PHASES.items():
            group = {"seed": 1, "postcommit": 2, "stale": 2, "takeover": 2, "precommit": 3, "returned": 3}[name]
            item[name] = dict(region=dict(identity, sequence=regional, head=token(f"{index}-{regional}")),
                              confirmed=dict(identity, sequence=confirmed, head=token(f"{index}-{confirmed}")),
                              pending=pending, grants=grants, accepted=accepted, conflicts=0,
                              pending_change_sha256=token(f"intent-{index}-{group}") if pending else "",
                              expected_receipt_sha256=token(f"receipt-{index}-{group}"))
        rounds.append(item)
    return rounds


class TestActivityReportVerifier(unittest.TestCase):
    def test_three_complete_structural_rounds(self):
        result = verify(fixture())
        self.assertEqual((result["authorities"], result["witnesses"], result["signed_heads"], result["receipt_witnesses"]), (3, 6, 15, 9))
        self.assertTrue(result["within_120s"])
        self.assertFalse(result["field_verified"])

    def test_reject_lost_confirmation_conflicting_receipt_old_candidate_and_duplicates(self):
        good = fixture()
        for changes in (
            lambda r: r[0]["takeover"]["confirmed"].update(sequence=4),
            lambda r: r[0]["returned"].update(expected_receipt_sha256=token("changed")),
            lambda r: r[0]["stale"].update(region=r[0]["postcommit"]["region"]),
            lambda r: r[0]["returned"].update(accepted=2),
            lambda r: r[0]["takeover"].update(pending=True),
            lambda r: r[0]["stale"].update(pending_change_sha256=token("changed")),
            lambda r: r[0].update(takeover_witness=r[0]["return_witness"]),
            lambda r: r[0].update(source_stopped=False),
            lambda r: r[0].update(replayed_lsn=["1/10", "1/10", "1/30"]),
            lambda r: r[0].update(field_verified=True),
            lambda r: r.pop(),
        ):
            bad = deepcopy(good)
            changes(bad)
            with self.assertRaises(ValueError):
                verify(bad)
        over = deepcopy(good)
        over[0]["return_ms"] = 120001
        self.assertFalse(verify(over)["within_120s"])

    def test_exact_original_bytes(self):
        original = "".join(json.dumps(row) + "\n" for row in fixture()).encode()
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "format-only.ndjson"
            path.write_bytes(original)
            self.assertTrue(verify_report(path, hashlib.sha256(original).hexdigest())["digest_checked"])
            path.write_bytes(original + b"\n")
            with self.assertRaises(ValueError):
                verify_report(path, hashlib.sha256(original).hexdigest())


if __name__ == "__main__":
    unittest.main()
