from pathlib import Path
import runpy
import tempfile
import unittest


BASE = runpy.run_path(str(Path(__file__).with_name("enterprise_baseline.py")))
QA = runpy.run_path(str(Path(__file__).with_name("swarm-qa.py")))


class EnterpriseBaselineTests(unittest.TestCase):
    def test_missing_changed_and_extra_files_block(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            program = root / "sahara"
            program.write_bytes(b"synthetic")
            expected = {"sahara": BASE["sha"](program)}
            check = BASE["check_files"]
            check(root, expected, set(expected))
            with self.assertRaises(ValueError):
                check(root, expected, {"sahara", "helper"})
            program.write_bytes(b"different")
            with self.assertRaisesRegex(ValueError, "differs"):
                check(root, expected, set(expected))
            program.rename(root / "extra")
            with self.assertRaises(ValueError):
                check(root, expected, set(expected))

    def test_experiment_inputs_are_named_and_local_only(self):
        allowed = BASE["CAPTURE"]["allowed"]
        for name in ("eval/enterprise/scope.synthetic.json", "eval/capacity/enterprise_tiers.py",
                     "eval/recovery/enterprise_snapshot.py", "tests/test_capacity_summary.py"):
            self.assertTrue(allowed(name), name)
        for name in ("eval/enterprise/site.json", "eval/enterprise/other.synthetic.json",
                     "eval/capacity/observed.json", "eval/recovery/private.db", "tests/other.py"):
            self.assertFalse(allowed(name), name)

    def test_archive_boundary_refuses_unrecognized_source(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            unchanged = root / "verify_test.go"
            unchanged.write_bytes(b"package main")
            with self.assertRaises(ValueError):
                QA["archive_boundary"](root)
            self.assertFalse((root / "go.mod").exists())
            self.assertEqual(b"package main", unchanged.read_bytes())
