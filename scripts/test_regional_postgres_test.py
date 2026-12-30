"""Run with -B. Optionally pass --bin ABSOLUTE_PG_BIN for real loopback cleanup."""
import argparse
from contextlib import redirect_stderr, redirect_stdout
import importlib.util
import io
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch


ROOT = next(p for p in Path(__file__).resolve().parents if (p / "go.mod").is_file())
SPEC = importlib.util.spec_from_file_location("regional_runner", ROOT / "scripts/test_regional_postgres.py")
runner = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(runner)
BIN = None
INHERITED = dict(PGDATA="unused", PGHOST="unused", PGPORT="unused", PGUSER="unused",
                 PGSERVICE="unused", PGPASSFILE="unused", PGPASSWORD="unused",
                 SAHARA_TEST_PG_PASSWORD="unused", SAHARA_TEST_PG_PORT="unused", DATABASE_URL="unused")


class RegionalRunnerTests(unittest.TestCase):
    def test_invalid_bins_fail_before_launch(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(subprocess, "run") as launch:
            root = Path(tmp).resolve()
            marker = root / "ordinary-file"
            marker.touch()
            for path in (Path("relative"), marker, root, root / "missing"):
                with self.subTest(path=path), self.assertRaises((ValueError, FileNotFoundError)):
                    with runner.temporary_postgres(path):
                        self.fail("invalid directory accepted")
            launch.assert_not_called()

    def test_scrub_before_creating_cluster(self):
        class Checked(Exception):
            pass

        def inspect(env):
            self.assertFalse(set(env).intersection(INHERITED))
            for key in ("GOPROXY", "GOSUMDB", "GOWORK"):
                self.assertEqual(env[key], "off")
            self.assertEqual(env["GOTOOLCHAIN"], "local")
            raise Checked

        with tempfile.TemporaryDirectory() as tmp, patch.dict(os.environ, INHERITED):
            root = Path(tmp).resolve()
            for tool in ("initdb", "pg_ctl", "postgres", "psql"):
                (root / (tool + (".exe" if os.name == "nt" else ""))).touch()
            with patch.object(runner, "new_private_root", inspect), self.assertRaises(Checked):
                with runner.temporary_postgres(root):
                    self.fail("unexpected startup")
            self.assertEqual(os.environ["PGDATA"], "unused")

    def test_contract_requires_parent_and_both_backends(self):
        names = ("TestRegionalContract", "TestRegionalContract/SQLite", "TestRegionalContract/PostgreSQL")
        for skipped in names:
            lines = [f"    --- {'SKIP' if name == skipped else 'PASS'}: {name} (0.01s)" for name in names]
            with self.subTest(skipped=skipped), self.assertRaisesRegex(RuntimeError, skipped):
                self.parse(lines, 0)
        complete = [f"--- PASS: {name} (0.01s)" for name in names]
        self.parse(complete, 0)
        for skip in ("    --- SKIP: TestRegionalContract/PostgreSQL/nested (0s)", "testing: warning: no tests to run"):
            with self.subTest(skip=skip), self.assertRaisesRegex(RuntimeError, "unexpectedly skipped"):
                self.parse([*complete, skip], 0)
        with self.assertRaises(subprocess.CalledProcessError):
            self.parse(complete, 1)

    def test_mixed_is_exclusive_and_checks_both_backends(self):
        contract = "TestRegionalMixedProcesses"
        argv = ["runner", "--bin", str(ROOT), "--mixed-processes"]
        for option in ("--smoke", "--cluster", "--process-api", "--history"):
            with (self.subTest(option=option), patch.object(sys, "argv", [*argv, option]),
                  patch.object(runner, "temporary_postgres") as start, redirect_stderr(io.StringIO()),
                  self.assertRaises(SystemExit) as caught):
                runner.main()
            self.assertEqual(caught.exception.code, 2)
            start.assert_not_called()
        with (patch.object(sys, "argv", argv), patch.object(runner, "temporary_postgres") as start,
              patch.object(runner, "run_contract") as run):
            runner.main()
            start.assert_called_once_with(ROOT, report_logs=False)
            run.assert_called_once_with(start.return_value.__enter__.return_value, contract)
        names = [contract, contract + "/SQLite", contract + "/PostgreSQL"]
        for missing in names:
            with self.subTest(missing=missing), self.assertRaisesRegex(RuntimeError, missing):
                self.parse([f"--- PASS: {s} (0.01s)" for s in names if s != missing], 0, contract)
        self.parse([f"--- PASS: {s} (0.01s)" for s in names], 0, contract)

    def test_partitions_is_exclusive_and_requires_both_backends(self):
        contract = "TestRegionalPartitions"
        argv = ["runner", "--bin", str(ROOT), "--partitions"]
        for other in ("--smoke", "--cluster", "--process-api", "--mixed-processes", "--history"):
            with (self.subTest(other=other), patch.object(sys, "argv", [*argv, other]),
                  patch.object(runner, "temporary_postgres") as start, redirect_stderr(io.StringIO()),
                  self.assertRaises(SystemExit) as rejected):
                runner.main()
            self.assertEqual(rejected.exception.code, 2)
            start.assert_not_called()
        with (patch.object(sys, "argv", argv), patch.object(runner, "temporary_postgres") as start,
              patch.object(runner, "run_contract") as run):
            runner.main()
            start.assert_called_once_with(ROOT, report_logs=False)
            run.assert_called_once_with(start.return_value.__enter__.return_value, contract)
        names = (contract, contract + "/SQLite", contract + "/PostgreSQL")
        passed = [f"--- PASS: {name} (0.01s)" for name in names]
        self.parse(passed, 0, contract)
        for missing in names:
            lines = [f"--- {'SKIP' if name == missing else 'PASS'}: {name} (0.01s)" for name in names]
            with self.subTest(missing=missing), self.assertRaisesRegex(RuntimeError, missing):
                self.parse(lines, 0, contract)
        with self.assertRaises(subprocess.CalledProcessError):
            self.parse(passed, 1, contract)

    def test_history_and_review_run_library_and_normal_entry_points(self):
        for option, expected in (
            ("--history", ("TestRegionalHistory", "TestRegionalHistoryCLI")),
            ("--review-authority", ("TestRegionalReviewAuthority", "TestRegionalRecoveryReviewControl")),
        ):
            argv = ["runner", "--bin", str(ROOT), "--diagnostics", option]
            with (self.subTest(option=option), patch.object(sys, "argv", argv),
                  patch.object(runner, "temporary_postgres") as start, patch.object(runner, "run_contract") as run):
                runner.main()
                start.assert_called_once_with(ROOT, report_logs=True)
                env = start.return_value.__enter__.return_value
                self.assertEqual([call.args for call in run.call_args_list], [(env, name) for name in expected])
            for contract in expected:
                complete = [f"--- PASS: {name} (0.01s)" for name in (contract, contract + "/SQLite", contract + "/PostgreSQL")]
                self.parse(complete, 0, contract)
                with self.assertRaisesRegex(RuntimeError, "PostgreSQL"):
                    self.parse(complete[:-1], 0, contract)

    def test_disposable_server_diagnostic_output_redacts_password(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            marker = "private-marker"
            (root / "launcher.log").write_bytes(b"server started\n")
            (root / "server.log").write_bytes(b"synthetic log: private-marker\n")
            output = io.TextIOWrapper(io.BytesIO())
            with redirect_stdout(output):
                runner.emit_server_diagnostics(root, marker)
            self.assertIn(b"server started", output.buffer.getvalue())
            self.assertIn(b"synthetic log: [redacted]", output.buffer.getvalue())
            self.assertNotIn(marker.encode(), output.buffer.getvalue())

    def parse(self, lines, code, contract="TestRegionalContract"):
        # Parser fixtures only. Never execute the Go command or emit fixture PASS lines.
        output = io.TextIOWrapper(io.BytesIO())
        result = subprocess.CompletedProcess([], code, ("\n".join(lines) + "\nprivate-marker").encode())
        with patch.object(subprocess, "run", return_value=result), redirect_stdout(output):
            try:
                runner.run_contract({"SAHARA_TEST_PG_PASSWORD": "private-marker"}, contract)
            finally:
                self.assertNotIn(b"private-marker", output.buffer.getvalue())

    def test_local_smoke_read_failure_cleans_up(self):
        if BIN is None:
            self.skipTest("pass --bin ABSOLUTE_PG_BIN to test an isolated local cluster")
        real_run = subprocess.run
        roots, shutdown = [], []

        def truncate_read(command, **kwargs):
            result = real_run(command, **kwargs)
            tool = Path(command[0]).stem
            if tool == "psql":
                self.assertEqual(command[-2:], ["-c", "SELECT 1"])
                self.assertEqual(result.stdout.strip(), b"1")
                roots.append(Path(kwargs["cwd"]))
                self.assertFalse((roots[0] / "bootstrap.pw").exists())
                self.assertNotIn("PGDATA", kwargs["env"])
                result.stdout = b""  # Simulate a lost result only after the real SELECT.
            elif tool == "pg_ctl" and command[1] in ("stop", "status"):
                shutdown.append((command[1], result.returncode))
            return result

        args = [str(SPEC.origin), "--bin", str(BIN), "--smoke"]
        with patch.object(sys, "argv", args), patch.dict(os.environ, INHERITED), \
                patch.object(subprocess, "run", truncate_read), patch.object(runner, "run_contract") as contract:
            with self.assertRaisesRegex(RuntimeError, "SELECT 1 failed"):
                runner.main()
            contract.assert_not_called()
        self.assertEqual(shutdown, [("stop", 0), ("status", 3)])
        self.assertEqual(len(roots), 1)
        self.assertFalse(roots[0].exists())


if __name__ == "__main__":
    parser = argparse.ArgumentParser(add_help=False, allow_abbrev=False)
    parser.add_argument("--bin", type=Path)
    options, remaining = parser.parse_known_args()
    BIN = options.bin
    unittest.main(argv=[sys.argv[0], *remaining])
