"""Negative controls for the private rehearsal, without starting a service."""

import hashlib
import io
import json
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest.mock import Mock

if __package__:
    from .test_regional_ha import ROOT, Pair
    from .verify_regional_ha import main, read, verify, verify_report
else:
    from test_regional_ha import ROOT, Pair
    from verify_regional_ha import main, read, verify, verify_report


ARCHIVE = ROOT / "docs" / "enterprise-lab" / "regional-rehearsal.ndjson"


class EvidenceTest(unittest.TestCase):
    def test_actual_rounds_and_negative_controls(self):
        path = ROOT / "docs" / "enterprise-lab" / "regional-rehearsal.ndjson"
        self.assertEqual(verify(read(path))["witnesses"], 6)
        for mutate in (
            lambda r: r.pop(),
            lambda r: r[1].update(takeover_witness=r[0]["return_witness"]),
            lambda r: r[1]["cuts"][3]["control"].update(term=1),
            lambda r: r[0]["cuts"][2]["summary"].update(Pending=0),
            lambda r: r[2]["history"].update(rechecked=False),
            lambda r: r[2]["cuts"][4]["summary"].update(Head="0" * 64),
            lambda r: r[0].update(replayed_lsn=["0/F"] * 4),
        ):
            records = read(path)
            mutate(records)
            with self.assertRaises(ValueError):
                verify(records)
        records = read(path)
        records[1]["takeover_ms"] = 120001
        self.assertFalse(verify(records)["within_120s"])

    def test_types_scope_and_control_history(self):
        for mutate in (
            lambda r: r[0].update(control_exit=43.0),
            lambda r: r[0]["history"].update(rows=87.0),
            lambda r: r[0]["cuts"][-1]["summary"].update(Sessions=True),
            lambda r: r[0]["cuts"][-1]["summary"].update(Pending=False),
            lambda r: r[0]["cuts"][-1]["control"].update(rule_cursor=True),
            lambda r: r[0]["cuts"][-1]["control"].update(plan="a" * 64),
            lambda r: r[0]["cuts"][-1]["control"].update(trial="a" * 64),
            lambda r: r[0]["cuts"][-1].update(position=4),
            lambda r: r[0]["cuts"][-1].update(epoch=6),
            lambda r: r[0]["cuts"][-1]["summary"].update(Head="a" * 64),
            lambda r: r[0]["cuts"][-1]["control"].update(
                edit_head=r[1]["cuts"][-1]["control"]["edit_head"]
            ),
            lambda r: r[0].update(return_witness=r[0]["cuts"][0]["control"]["owner"]),
            lambda r: r[0].update(replayed_lsn=["0/0", "0/1", "0/2", "0/3"]),
        ):
            records = read(ARCHIVE)
            mutate(records)
            with (
                self.subTest(mutation=mutate.__code__.co_firstlineno),
                self.assertRaises(ValueError),
            ):
                verify(records)

    def test_old_and_new_receipt_profiles(self):
        # Model the shape of a new report without claiming a physical rehearsal.
        records = read(ARCHIVE)
        for row in records:
            for cut in row["cuts"]:
                cut.pop("receipt_head", None)
        self.assertFalse(verify(records)["receipt_heads_checked"])
        with self.assertRaises(ValueError):
            verify(records, require_receipt_head=True)
        for row in records:
            for cut in row["cuts"]:
                key = f"test-{row['round']}-{cut['position']}".encode()
                cut["receipt_head"] = hashlib.sha256(key).hexdigest()
        self.assertTrue(verify(records, require_receipt_head=True)["receipt_heads_checked"])
        for n, head in (
            (1, "f" * 64),
            (4, "f" * 64),
            (5, records[0]["cuts"][3]["receipt_head"]),
            (5, "F" * 64),
            (5, "0" * 64),
            (5, True),
            (0, None),
            (5, None),
        ):
            cut = records[0]["cuts"][n]
            saved = cut.pop("receipt_head")
            if head is not None:
                cut["receipt_head"] = head
            with self.subTest(cut=n, head=head), self.assertRaises(ValueError):
                verify(records)
            cut["receipt_head"] = saved

    def test_independent_digest_binds_all_raw_bytes(self):
        with tempfile.TemporaryDirectory() as tmp:
            log = Path(tmp) / "report.ndjson"
            records = read(ARCHIVE)

            # Simulate a captured stdout with explicit successful cleanup.
            def capture(records):
                lines = [
                    "Loopback SCRAM login and SELECT 1 passed.",
                    *(json.dumps(r) for r in records),
                    "Stopped the local cluster and removed its private directory.",
                ]
                log.write_bytes(("\r\n".join(lines) + "\r\n").encode())

            capture(records)
            pin = hashlib.sha256(log.read_bytes()).hexdigest()
            self.assertFalse(verify_report(log)["digest_checked"])
            bound = verify_report(log, pin)
            self.assertEqual(bound["report_sha256"], pin)
            self.assertTrue(bound["digest_checked"])
            self.assertFalse(bound["field_verified"])
            for mutate in (
                lambda r: r[0]["cuts"][-1]["control"].update(edit_head="e" * 64),
                lambda r: r[0]["history"].update(manifest_sha256="a" * 64),
                lambda r: r[0].update(replayed_lsn=["0/1", "0/2", "0/3", "0/4"]),
                lambda r: r[0].update(takeover_ms=100),
            ):
                records = read(ARCHIVE)
                mutate(records)
                capture(records)
                with self.assertRaisesRegex(ValueError, "digest mismatch"):
                    verify_report(log, pin)
            # Preserve bytes until the explicit cleanup marker is checked.
            log.write_bytes(log.read_bytes().split(b"Stopped the local cluster")[0])
            with self.assertRaisesRegex(ValueError, "incomplete"):
                verify_report(log)

    def test_cli_binding(self):
        expected = hashlib.sha256(ARCHIVE.read_bytes()).hexdigest()
        with redirect_stdout(io.StringIO()) as output:
            self.assertEqual(main([str(ARCHIVE), "--sha256", expected]), 0)
        result = json.loads(output.getvalue())
        self.assertTrue(result["digest_checked"])
        self.assertFalse(result["field_verified"])
        for pin in ("e" * 64, ""):
            with redirect_stdout(io.StringIO()) as output, redirect_stderr(io.StringIO()) as err:
                self.assertNotEqual(main([str(ARCHIVE), "--sha256", pin]), 0)
            self.assertEqual(output.getvalue(), "")
            self.assertIn("invalid", err.getvalue())


class GateTest(unittest.TestCase):
    def setUp(self):
        # Simulate only the process boundary. The separate integration runner
        # exercises the real server, WAL transport and the Go state machine.
        p = self.p = Pair.__new__(Pair)
        p.live = {"candidate": None}
        p.synced = {("old", "candidate"): "0/ABC"}
        p.stopped = Mock(return_value=True)
        p.call = Mock(return_value={"head": 2})
        p.run = Mock()
        p.sql = Mock(return_value="t")

    def refuse(self):
        with self.assertRaises(RuntimeError):
            self.p.promote("old", "candidate", {"head": 2}, "takeover")
        self.p.run.assert_not_called()

    def test_process_not_stopped(self):
        self.p.live["old"] = None
        self.refuse()
        del self.p.live["old"]
        self.p.stopped.return_value = False
        self.refuse()

    def test_no_wal_witness(self):
        self.p.synced.clear()
        self.refuse()
        self.p.synced[("candidate", "old")] = "0/ABC"
        self.refuse()

    def test_behind_wal_or_business_cut(self):
        self.p.sql.return_value = "f"
        self.refuse()
        self.p.sql.return_value = "t"
        self.p.call.return_value = {"head": 1}
        self.refuse()

    def test_exclusivity_lost_during_promotion(self):
        self.p.sql.side_effect = ["t", "f"]
        self.p.stopped.side_effect = [True, False]
        with self.assertRaises(RuntimeError):
            self.p.promote("old", "candidate", {"head": 2}, "takeover")
        self.p.run.assert_called_once()
        self.p.call.assert_called_once_with("candidate", "inspect")


if __name__ == "__main__":
    unittest.main()
