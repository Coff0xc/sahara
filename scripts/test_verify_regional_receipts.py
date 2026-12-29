"""Offline positive and negative controls for the fixed regional receipt rehearsal."""

import hashlib
import io
import json
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest.mock import patch

if __package__:
    from . import verify_regional_receipts as receipts
else:
    import verify_regional_receipts as receipts

DOCS = Path(__file__).resolve().parents[1] / "docs" / "enterprise-lab"
ARCHIVE = DOCS / "regional-rehearsal-v2.ndjson"
PIN = "0b4eb441e7c88ce1c148130a1910a338bacbb7b3aac898f37c59e9dc916c227d"
LEGACY_PIN = "a5099280cb2907c6b3b1732efbab2ec491ce5fa583fb9bc611326636c5c87fe5"
HA = receipts.ha


def write_fixture(path, records):
    # Only temporary negative-test inputs get a matching replacement pin.
    raw = "".join(json.dumps(x) + "\n" for x in records).encode()
    path.write_bytes(raw)
    return hashlib.sha256(raw).hexdigest()


def alternate_chain(row, fault):
    """Build a self-consistent but incorrect history using the fixture's own event heads."""

    def hash_record(item):
        return hashlib.sha256(json.dumps(item, separators=(",", ":")).encode()).hexdigest()

    if fault == "event_digest":
        row["cuts"][1]["summary"]["Head"] = "d" * 64
    heads = {c["summary"]["Events"]: c["summary"]["Head"] for c in row["cuts"]}
    home = "synthetic/apac/site-a/local" if fault != "home" else "synthetic/apac/site-b/local"
    prior = hash_record(["sahara-regional-receipts-v1", "synthetic/site-a/recovery-a", home])
    history = {}
    for seq, epoch in enumerate((2, 5, 5, 5, 8), start=1):
        if fault == "stale_epoch" and seq == 2:
            epoch = 2
        if fault == "freeze_epoch" and seq == 4:
            epoch = 6
        ident = 5 - seq if fault == "event_swap" and seq in (2, 3) else seq
        prior = hash_record(
            dict(
                Prior=prior,
                Event=f"50000000-0000-4000-8000-{ident:012x}",
                Digest=heads[seq],
                Sequence=seq,
                Epoch=epoch,
            )
        )
        history[seq] = prior
    for cut in row["cuts"]:
        cut["receipt_head"] = history[cut["position"]]


class RegionalReceiptsTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.path = Path(tmp.name) / "negative.ndjson"

    def test_published_archive_and_original_checks(self):
        result = receipts.verify_report(ARCHIVE, PIN)
        original = HA.verify_report(ARCHIVE, PIN, require_receipt_head=True)
        self.assertEqual({key: result[key] for key in original}, original)
        self.assertEqual(result["source"], "synthetic_loopback")
        self.assertEqual(result["report_sha256"], PIN)
        self.assertTrue(result["digest_checked"] and result["receipt_heads_checked"])
        self.assertFalse(result["field_verified"])
        self.assertEqual((result["receipt_records"], result["matched_cuts"]), (15, 18))
        with redirect_stdout(io.StringIO()) as output:
            self.assertEqual(receipts.main([str(ARCHIVE), "--sha256", PIN]), 0)
        self.assertEqual(json.loads(output.getvalue()), result)

    def test_required_external_pin_and_unchanged_bytes(self):
        for pin in (None, "", "a" * 64, PIN.upper(), LEGACY_PIN):
            with self.subTest(pin=pin), self.assertRaises(ValueError):
                receipts.verify_report(ARCHIVE, pin)
        with self.assertRaises(SystemExit) as missing, redirect_stderr(io.StringIO()):
            receipts.main([str(ARCHIVE)])
        self.assertEqual(missing.exception.code, 2)
        self.path.write_bytes(ARCHIVE.read_bytes().replace(b"\n", b"\r\n"))
        with redirect_stdout(io.StringIO()) as out, redirect_stderr(io.StringIO()) as error:
            self.assertEqual(receipts.main([str(self.path), "--sha256", PIN]), 1)
        self.assertEqual(out.getvalue(), "")
        self.assertIn("invalid", error.getvalue())
        self.assertNotIn(str(self.path), error.getvalue())

    def test_replacement_between_ha_and_receipt_reads(self):
        self.path.write_bytes(ARCHIVE.read_bytes())
        original = HA.verify_report

        def replace_file(*args, **kwargs):
            result = original(*args, **kwargs)
            self.path.write_bytes(self.path.read_bytes() + b" ")
            return result

        with (
            patch.object(HA, "verify_report", side_effect=replace_file),
            self.assertRaisesRegex(ValueError, "digest mismatch"),
        ):
            receipts.verify_report(self.path, PIN)

    def test_rejects_consistent_wrong_business_keys_and_history(self):
        for fault in ("stale_epoch", "freeze_epoch", "event_swap", "home", "event_digest"):
            data = HA.read(ARCHIVE)
            for row in data:
                alternate_chain(row, fault)
            pin = write_fixture(self.path, data)
            with self.subTest(fault=fault):
                checked = HA.verify_report(self.path, pin, require_receipt_head=True)
                self.assertTrue(checked["receipt_heads_checked"])
                why = "exercise history" if fault == "event_digest" else "receipt chain"
                with self.assertRaisesRegex(ValueError, why):
                    receipts.verify_report(self.path, pin)

    def test_each_checkpoint_is_bound(self):
        for index in range(3):
            for position in (1, 4, 5):
                data = HA.read(ARCHIVE)
                for cut in data[index]["cuts"]:
                    if cut["position"] == position:
                        cut["receipt_head"] = "b" * 64
                pin = write_fixture(self.path, data)
                with (
                    self.subTest(round=index + 1, position=position),
                    self.assertRaisesRegex(ValueError, "receipt chain"),
                ):
                    receipts.verify_report(self.path, pin)

    def test_legacy_cursor_budget_and_ha_fail_closed(self):
        with self.assertRaises(ValueError):
            receipts.verify_report(DOCS / "regional-rehearsal.ndjson", LEGACY_PIN)
        for mutate in (
            lambda rows: rows[1]["cuts"][1].update(position=2),
            lambda rows: rows[2]["cuts"][2].update(epoch=1),
            lambda rows: rows[0].update(takeover_ms=120001),
            lambda rows: rows[1].update(return_witness=rows[0]["return_witness"]),
            lambda rows: rows[0]["history"].update(replies=True),
            lambda rows: rows[2]["cuts"].pop(),
        ):
            data = HA.read(ARCHIVE)
            mutate(data)
            pin = write_fixture(self.path, data)
            with self.subTest(line=mutate.__code__.co_firstlineno), self.assertRaises(ValueError):
                receipts.verify_report(self.path, pin)


if __name__ == "__main__":
    unittest.main()
