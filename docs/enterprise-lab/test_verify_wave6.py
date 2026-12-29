"""Failure cases for the developer build verifier, with synthetic inputs only."""

import json
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from verify_wave4 import regression
from verify_wave6 import local_name


class VerificationTests(unittest.TestCase):
    def test_members_must_be_local(self):
        self.assertEqual(local_name("wave6-a-02.log"), "wave6-a-02.log")
        for name in ("", ".", "..", "data/log", r"..\record", "/record", "D:record", None):
            with self.subTest(name=name), self.assertRaises(ValueError):
                local_name(name)

    def test_full_and_nested_go_results(self):
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp, "tests.jsonl")
            entries = [
                {"Action": "pass", "Test": "TestRead"},
                {"Action": "pass", "Test": "TestRead/Subtest"},
                {"Action": "skip", "Test": "TestPlatform"},
                {"Action": "skip", "Test": "TestPlatform/Subtest"},
                {"Action": "pass", "Package": "example"},
            ]
            log = "".join(json.dumps(entry) + "\n" for entry in entries)
            path.write_text(log, encoding="utf-8")
            self.assertEqual(regression(path), {"test_pass": 1, "pkg_pass": 1, "test_skip": 1})
            for action in ("fail", "build-fail"):
                with self.subTest(action=action), self.assertRaises(ValueError):
                    item = {"Action": action, "Test": "TestRead/Subtest"}
                    path.write_text(json.dumps(item) + "\n" + log, encoding="utf-8")
                    regression(path)
            with self.assertRaises(ValueError):
                path.write_text(log + "{", encoding="utf-8")
                regression(path)

    def test_contiguous_stalls_do_not_merge_or_disappear(self):
        from workflow_tail import describe

        for data in ([], [False], [1, -1], [0.0]):
            with self.subTest(data=data), self.assertRaises(ValueError):
                describe(data)
        values = describe([10001, 10002, 10000, 20000, 30000, 10000, 10001])
        self.assertEqual((values["over_10ms"], values["segments"]), (5, 3))
        self.assertEqual([r["first_request"] for r in values["longest_segments"]], [1, 4, 7])
        self.assertEqual(values["p95_us"], 30000)
        self.assertEqual(describe(list(range(1, 1001)))["p99_us"], 990)
        self.assertEqual(describe([10000])["longest_segments"], [])
