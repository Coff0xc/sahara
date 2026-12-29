"""Exercise dual-store lab evidence handling without launching a server."""

import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

if __package__:
    from . import enterprise_regional_check as chain
else:
    import enterprise_regional_check as chain


def contract(backend, suffix="0"):
    state = "Events:3 Sessions:1 CaseRevisions:2 Pending:3"
    return f"""=== RUN   TestRegionalContract/{backend}
    regional_test.go:84: 24 submissions, committed once in 37.11ms
    regional_test.go:84: worker before commit exited 41, pending=3
    regional_test.go:84: worker after commit exited 42, pending=2
    regional_test.go:84: verified three receipts, old worker fenced at epoch 3
    regional_test.go:84: verified before damage: {{{state} Head:{"a" * 63}{suffix}}}
"""


def fixture(suffix="0"):
    return (
        """Loopback SCRAM login and SELECT 1 passed.
=== RUN   TestRegionalContract
"""
        + contract("SQLite")
        + contract("PostgreSQL", suffix)
        + """--- PASS: TestRegionalContract (6.10s)
    --- PASS: TestRegionalContract/SQLite (2.91s)
    --- PASS: TestRegionalContract/PostgreSQL (3.18s)
PASS
ok   github.com/Coff0xc/sahara/internal/regional 6.520s
Stopped the local cluster and removed its private directory.
"""
    ).encode()


class RegionalEvidence(unittest.TestCase):
    def test_both_heads_required(self):
        def check(raw):
            return chain.check_dual("contract", "TestRegionalContract", raw)

        self.assertEqual(check(fixture()), "a" * 63 + "0")
        for raw in (
            fixture("1"),
            fixture().replace(b"24 submissions", b"23 submissions"),
            fixture().replace(b"PostgreSQL", b"SQLite"),
            fixture() + b"trailer",
            fixture().replace(b"--- PASS:", b"--- SKIP:"),
            fixture().replace(b"worker after commit exited 42", b"worker after commit exited 0"),
            fixture().replace(b"37.11ms", b"NaN"),
            fixture().split(b"Stopped")[0],
            fixture().replace(b"PASS\nok", b"FAIL\nPASS\nok"),
        ):
            with self.subTest(raw_size=len(raw)):
                with self.assertRaises(ValueError):
                    check(raw)

    def test_incomplete_or_extra_records(self):
        with tempfile.TemporaryDirectory() as work:
            folder = Path(work).resolve()
            with self.assertRaises(ValueError):
                chain.audit(folder, "c" * 64)
            for name, _, _ in chain.STEPS:
                (folder / (name + ".log")).write_bytes(fixture())
            (folder / "old.log").write_bytes(fixture())
            with self.assertRaisesRegex(ValueError, "mixed"):
                chain.audit(folder, "c" * 64)

    def test_new_profile_cannot_omit_partitions(self):
        with tempfile.TemporaryDirectory() as work:
            folder = Path(work).resolve()
            for name, _, _ in chain.STEPS:
                (folder / (name + ".log")).write_bytes(fixture())
            with self.assertRaisesRegex(ValueError, "mixed"):
                chain.audit(folder, "c" * 64, chain.PARTITIONED)
            with self.assertRaises(KeyError):
                chain.audit(folder, "c" * 64, "other")

    def test_invalid_source_never_runs(self):
        with tempfile.TemporaryDirectory() as work, patch.object(chain.subprocess, "run") as spawn:
            folder = Path(work).resolve()
            (folder / "capture.json").write_text(json.dumps({"source_sha256": "c" * 64}))
            with self.assertRaisesRegex(ValueError, "wrong source"):
                chain.run(folder, "b" * 64, folder, folder / "out")
            spawn.assert_not_called()

    def test_replay_binds_summary_and_raw_logs(self):
        with tempfile.TemporaryDirectory() as work, patch.object(chain, "audit") as audit:
            folder = Path(work).resolve()
            data = {"source_sha256": "c" * 64, "logs": {"mixed": "1" * 64}, "format": chain.PROFILE}
            raw = chain.encode(data)
            (folder / "summary.json").write_bytes(raw)
            with self.assertRaisesRegex(ValueError, "independent"):
                chain.recheck(folder, "d" * 64)
            audit.assert_not_called()
            audit.return_value = {**data, "logs": {"mixed": "2" * 64}}
            with self.assertRaisesRegex(ValueError, "drift"):
                chain.recheck(folder, chain.sha(raw))

    def test_oversized_and_duplicate(self):
        with tempfile.TemporaryDirectory() as work:
            folder = Path(work).resolve()
            for raw in (b"x" * 262145, b'{"source_sha256":1,"source_sha256":2}'):
                (folder / "summary.json").write_bytes(raw)
                with self.assertRaises(ValueError):
                    chain.recheck(folder, chain.sha(raw))


if __name__ == "__main__":
    unittest.main()
