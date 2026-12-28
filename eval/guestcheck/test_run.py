"""Host contract regressions. No emulator or network required."""
from datetime import datetime, timedelta, timezone
import gzip
import hashlib
import io
import json
from pathlib import Path
import re
import struct
import tempfile
import unittest
from unittest import mock

from eval.guestcheck.run import (DRILLS, EXAMPLES, REQUIRED_SUBTESTS, SUITES, accept_drill, arm_image, digest,
                                 drill_payload, example_bytes, make_initramfs, run, verify_guest)


class GuestChecks(unittest.TestCase):
    def test_manifest_consistency(self):
        source = Path(__file__).with_name("init_linux.go").read_text(encoding="utf-8")
        matrix = source.split("suites := ", 1)[1].split("passed := ", 1)[0]
        self.assertEqual(re.findall(r'"(\w+)"', matrix), [name for tests in SUITES.values() for name in tests])
        for package, children in REQUIRED_SUBTESTS.items():
            self.assertTrue(all(n.split("/", 1)[0].removeprefix("Test") in SUITES[package] for n in children))
        for name in DRILLS.values():
            self.assertNotIn(name, matrix)
            self.assertEqual(source.count(f'"{name}"'), 1)

    def matrix_log(self, arch, sha):
        log = [f"GUEST linux/{arch} kernel=7.3.9-0-virt test_uid=65534 sha256={sha}"]
        for package, tests in SUITES.items():
            log.append("SUITE /bin/" + package + ".test")
            for test in tests:
                parent = "Test" + test
                children = [n for n in REQUIRED_SUBTESTS.get(package, ()) if n.startswith(parent + "/")]
                log.append("=== RUN   " + parent)
                log.extend("=== RUN   " + child for child in children)
                log.append(f"--- PASS: {parent} (0.02s)")
                log.extend(f"{'    ' * child.count('/')}--- PASS: {child} (0.01s)" for child in children)
            log.append("PASS")
        log.append("SAHARA_GUEST_PASSED")
        return log

    def test_evidence(self):
        sha = "a" * 64
        log = self.matrix_log("arm64", sha)
        self.assertTrue(verify_guest(log, "arm64", sha))
        self.assertFalse(verify_guest(log, "amd64", sha))
        self.assertFalse(verify_guest(log, "arm64", "b" * 64))
        for i in range(len(log)):
            self.assertFalse(verify_guest(log[:i] + log[i+1:], "arm64", sha), i)
            self.assertFalse(verify_guest(log[:i] + [log[i]] + log[i:], "arm64", sha), i)
        for extra in ("--- SKIP: TestFoo (0.00s)", "    --- FAIL: TestFoo", "panic: abnormal",
                      "--- PASS: TestExtra (0.02s)", "=== RUN   TestExtra", "FAIL", "SAHARA_GUEST_FAILED"):
            self.assertFalse(verify_guest(log[:-1] + [extra, log[-1]], "arm64", sha))
        self.assertFalse(verify_guest([line.replace("0.02s", ".s") for line in log], "arm64", sha))

    def test_matrix_rejects_trailing_failure(self):
        with tempfile.TemporaryDirectory() as folder, mock.patch("eval.guestcheck.run.subprocess.Popen") as popen, \
                mock.patch("sys.stdout", new_callable=io.StringIO):
            root = Path(folder)
            names = ["init", "sahara", "qemu", "kernel"] + [p + ".test" for p in SUITES]
            for name in names:
                (root / name).write_bytes(("fixture-" + name).encode())
            log = self.matrix_log("amd64", digest(root / "sahara"))
            process = popen.return_value.__enter__.return_value
            complete = ("\n".join(log) + "\n").encode()
            for suffix, payload, expected in (("valid", complete + b"qemu: terminated on signal 15\n", True),
                                              ("invalid", complete + b"SAHARA_GUEST_FAILED fixture\n", False),
                                              ("truncated", complete[:-1], False)):
                process.stdout = io.BytesIO(payload)
                output = root / suffix
                argv = ["run.py", "--directory", folder, "--output", str(output), "--arch", "amd64",
                        "--qemu", str(root / "qemu"), "--kernel", str(root / "kernel")]
                with mock.patch("sys.argv", argv):
                    self.assertEqual(run(), 0 if expected else 1)
                self.assertIs(json.loads((output / "report.json").read_bytes())["passed"], expected)

    def test_image(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            kernel = root / "kernel"
            raw = b"\0" * 56 + b"ARM\x64" + b"\0" * 1024
            kernel.write_bytes(raw)
            self.assertEqual(arm_image(kernel, root), kernel)
            data = gzip.compress(raw)
            header = b"MZ\0\0zimg" + struct.pack("<II", 28, len(data)) + b"\0" * 8 + b"gzip"
            for content in (b"", header, header + data[:-1]):
                kernel.write_bytes(content)
                with self.assertRaises(ValueError):
                    arm_image(kernel, root)
            kernel.write_bytes(header + data)
            self.assertEqual(arm_image(kernel, root).read_bytes(), raw)
            with self.assertRaises(FileExistsError):
                arm_image(kernel, root)

    def test_archive(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            names = ["init", "sahara"] + [p + ".test" for p in SUITES]
            for i, name in enumerate(names):
                (root / name).write_bytes(b"fixture" * (i + 1))
            (root / "extra").write_bytes(b"extra payload")
            archive = root / "guest.cpio"
            self.assertEqual(make_initramfs(root, archive), EXAMPLES | {n: digest(root / n) for n in names})
            saved = archive.read_bytes()
            for name in EXAMPLES:
                self.assertIn(example_bytes(name), saved)
                with mock.patch.dict(EXAMPLES, {name: "0" * 64}), self.assertRaises(ValueError):
                    example_bytes(name)
            self.assertNotIn(b"extra payload", saved)
            self.assertTrue(saved.startswith(b"070701"))
            self.assertTrue(saved.rstrip(b"\0").endswith(b"TRAILER!!!"))
            self.assertEqual(len(saved) % 4, 0)
            with self.assertRaises(FileExistsError):
                make_initramfs(root, archive)
            other = root / "new"
            make_initramfs(root, other)
            self.assertEqual(other.read_bytes(), saved)
            (root / "sahara").write_bytes(b"")
            with self.assertRaises(ValueError):
                make_initramfs(root, root / "invalid")


class DrillChecks(unittest.TestCase):
    # Parser fixtures only. No kernel, emulator, service or real report.
    sha = "a" * 64
    nonce = "b" * 32

    def aggregate(self, mode="split", seconds=40, arch="amd64"):
        stamp = datetime(2000, 1, 1, tzinfo=timezone.utc)
        started = stamp.strftime("%Y-%m-%dT%H:%M:%S.123456789Z")
        ended = (stamp + timedelta(seconds=seconds + 14)).strftime("%Y-%m-%dT%H:%M:%S.123456789Z")
        ms, count = seconds * 1000, seconds // 10
        common = dict(started_utc=started, binary_sha256=self.sha, passed=True, confirmed_after_recovery=2)
        if mode == "managed":
            common["confirmed_after_recovery"] = 1
            return dict(**common, scope="local_loopback_three_role_snapshot" + ("_rehearsal" if seconds == 40 else ""),
                        platform="linux/" + arch, finished_utc=ended, target_outage_seconds=seconds,
                        outage_before_recovery_ms=ms, outage_requests=count, unavailable_http_503=count,
                        pending_before_sensor_restart=count // 2, pending_after_sensor_restart=count // 2,
                        durable_before_restore=count, durable_after_restore=count, capacity_refusals=0,
                        restored_export_stream_changed=True, confirmed_before_fault=1,
                        verified_evidence_after_recovery=count + 2, verified_replayed=count,
                        missing_durable=0, duplicate_events=0, mismatched_evidence=0,
                        restore_start_to_live_confirmation_ms=3450, restore_start_to_reconciled_ms=5000,
                        outage_to_reconciled_ms=ms + 5000)
        cold = mode == "cold"
        node = dict(outage_reads=count, outage_http_503=count, persisted_ids=count, passive_ids=count,
                    capacity_refusals=0, unattributed_reads=0, collector_restarted=True,
                    pre_restart_ids_preserved=count // 2 + 1, wal_rehearsals=2 if cold else 1,
                    peak_observed_depth=count, last_observed_depth=0)
        obj = dict(**common, format="sahara-split-cold-v1" if cold else "sahara-split-outage-v1",
                   os="linux", arch=arch, ended_utc=ended, outage_target_seconds=seconds,
                   interval_seconds=10, last_phase="complete", nodes=[node.copy(), node.copy()],
                   confirmed_warmup=2, center_offline_checks=count + (4 if cold else 2),
                   max_schedule_lag_ms=100, center_offline_ms=ms, restart_to_storage_ready_ms=2500,
                   restart_to_backlog_reconciled_ms=3500, restart_to_new_events_verified_ms=5000,
                   outage_to_new_events_verified_ms=ms + 5000, rpo_missing_persisted_ids=0,
                   duplicate_rows=0, unexpected_rows=0, missing_warmup_ids=0, full_1800s_accepted=seconds == 1800)
        if cold:
            obj["cold_recovery"] = dict(controller_checkpoint_verified=True, controller_restored_to_new_directory=True,
                                        devices_archived_and_verified=2, devices_queue_ids_matched_before_start=2,
                                        device_authorizations_rotated=2, old_registration_hashes_replaced=2,
                                        verified_offline_before_center_start_ms=ms + 2100)
        return obj

    def transcript(self, mode="split", seconds=40, arch="amd64", data=None):
        if data is None:
            data = self.aggregate(mode, seconds, arch)
        body = data if isinstance(data, str) else json.dumps(data, separators=(",", ":"))
        test = DRILLS[mode]
        return [f"GUEST linux/{arch} kernel=6.0-fixture test_uid=65534 sha256={self.sha}",
                f"SAHARA_DRILL_BEGIN {self.nonce} {mode} {seconds} {test}", "SUITE /bin/app.test",
                "=== RUN   " + test, f"--- PASS: {test} ({seconds + 16}.15s)", "PASS",
                "SAHARA_DRILL_JSON " + body, f"SAHARA_DRILL_END {self.nonce} {hashlib.sha256(body.encode()).hexdigest()}",
                "SAHARA_GUEST_PASSED"]

    def verify(self, lines, **options):
        args = dict(arch="amd64", sha=self.sha, mode="split", seconds=40, nonce=self.nonce,
                    elapsed=90.10, tests=[DRILLS["split"]])
        return drill_payload(lines, **(args | options))

    def test_scenarios(self):
        for mode, test in DRILLS.items():
            for seconds in (40, 1800):
                for arch in ("amd64", "arm64"):
                    with self.subTest(mode=mode, seconds=seconds, arch=arch):
                        lines = self.transcript(mode, seconds, arch)
                        body = self.verify(["kernel boot"] + lines, mode=mode, seconds=seconds, arch=arch,
                                           elapsed=seconds + 25, tests=[test])
                        self.assertIsNotNone(body)
                        self.assertEqual(json.loads(body), self.aggregate(mode, seconds, arch))
                        self.assertFalse(verify_guest(lines, arch, self.sha))

    def test_fifo(self):
        lines = self.transcript()
        for i, line in enumerate(lines):
            self.assertIsNone(self.verify(lines[:i] + lines[i+1:]), i)
            self.assertIsNone(self.verify(lines[:i] + [line] + lines[i:]), i)
            wrong = lines.copy()
            wrong[i], wrong[i-1] = wrong[i-1], wrong[i]
            self.assertIsNone(self.verify(wrong), i)
        for bad in ("SAHARA_GUEST_PASSED", "SAHARA_GUEST_FAILED", "SAHARA_DRILL_JSON {}",
                    "    --- SKIP: TestFoo", "    --- FAIL: TestFoo", "FAIL", "panic: fixture", "PASS"):
            self.assertIsNone(self.verify([bad] + lines), bad)
            self.assertIsNone(self.verify(lines[:-1] + [bad, lines[-1]]), bad)
        for args in (dict(arch="arm64"), dict(sha="e" * 64), dict(seconds=1800), dict(mode="cold"),
                     dict(nonce="f" * 32), dict(elapsed=39.99), dict(tests=[]), dict(tests=[DRILLS["managed"]])):
            self.assertIsNone(self.verify(lines, **args))
        for src, dst in (("65534", "0"), ("56.15s", "1.00s"), ("56.15s", "45.10s"), ("PASS:", "SKIP:"),
                         ("-outage-", "-cold-"), ("SAHARA_DRILL_END", "SAHARA_DRILL_JSON")):
            self.assertIsNone(self.verify([s.replace(src, dst) for s in lines]), src)

    def test_allowlist_and_measurements(self):
        for mode, test in DRILLS.items():
            data = self.aggregate(mode)
            def rejects(obj):
                self.assertIsNone(self.verify(self.transcript(mode=mode, data=obj), mode=mode, tests=[test]))
            for key in data:
                rejects({k: v for k, v in data.items() if k != key})
                rejects(data | {key: None})
            for bad in ({"passed": 1}, {"passed": False}, {"binary_sha256": "b" * 64},
                        {"started_utc": "2000-01-01T00:00:55Z"}, {"started_utc": "1999-01-01T00:00:00Z"},
                        {"unexpected": "private"}, {"confirmed_after_recovery": 0}):
                rejects(data | bad)
            raw = json.dumps(data, separators=(",", ":"))
            rejects('{"passed":false,' + raw[1:])
            rejects(raw[:-1])
            rejects(" " + raw)
            if mode == "managed":
                for key, value in (("scope", "local_loopback_three_role_snapshot"), ("platform", "windows/amd64"),
                                   ("outage_before_recovery_ms", 39999), ("mismatched_evidence", 1),
                                   ("verified_replayed", 3), ("capacity_refusals", False),
                                   ("restore_start_to_live_confirmation_ms", 5001),
                                   ("restored_export_stream_changed", False)):
                    rejects(data | {key: value})
                continue
            for key, value in (("last_phase", "prepare"), ("full_1800s_accepted", True), ("arch", "arm64"),
                               ("nodes", []), ("center_offline_ms", 39999), ("center_offline_checks", 1),
                               ("rpo_missing_persisted_ids", 1), ("duplicate_rows", 1), ("max_schedule_lag_ms", 5001),
                               ("outage_to_new_events_verified_ms", 50001), ("restart_to_storage_ready_ms", 4000)):
                rejects(data | {key: value})
            a, b = data["nodes"]
            for key, value in (("unexpected", 1), ("capacity_refusals", 1), ("pre_restart_ids_preserved", 2),
                               ("unattributed_reads", 1), ("last_observed_depth", None), ("passive_ids", 5),
                               ("collector_restarted", 1), ("wal_rehearsals", -1)):
                rejects(data | {"nodes": [a, b | {key: value}]})
            if mode == "cold":
                for key in data["cold_recovery"]:
                    rejects(data | {"cold_recovery": data["cold_recovery"] | {key: 0}})
            else:
                rejects(data | {"cold_recovery": self.aggregate("cold")["cold_recovery"]})

    def test_fresh_publication(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            lines = self.transcript()
            path = root / "guest.log"
            path.write_bytes(("\r\n".join(lines) + "\r\n").encode())
            meta = dict(arch="amd64", guest=lines[0], artifacts={"sahara": self.sha}, timeout=False,
                        test_uid=65534, passed=False, log_sha256=digest(path), tests=[DRILLS["split"]],
                        drill="split", seconds=40, drill_nonce=self.nonce, elapsed_seconds=90)
            for wrong in (dict(tests=[]), dict(timeout=True), dict(passed=True), dict(guest=""),
                          dict(log_sha256="x" * 64), dict(drill_nonce="0" * 32), dict(test_uid=0)):
                self.assertFalse(accept_drill(root, meta | wrong))
                self.assertFalse((root / "drill.json").exists())
            self.assertTrue(accept_drill(root, meta))
            report = root / "drill.json"
            self.assertEqual(meta["drill_report_sha256"], digest(report))
            self.assertEqual(json.loads(report.read_bytes()), self.aggregate())
            self.assertFalse(accept_drill(root, meta))
            self.assertEqual(meta["drill_report_sha256"], digest(report))

    def test_archive_isolated(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            for name in ("init", "sahara", "app.test", "privatefile.test", "store.test", ".env"):
                (root / name).write_bytes(("fixture-" + name).encode())
            target = root / "initramfs"
            hashes = make_initramfs(root, target, "cold", 1800, self.nonce)
            self.assertEqual(set(hashes), {"init", "sahara", "app.test"})
            data = target.read_bytes()
            self.assertIn(f"sahara-guest-drill-v1 cold 1800 {hashes['sahara']} {self.nonce}".encode(), data)
            for name in (b"fixture-.env", b"fixture-privatefile.test", b"fixture-store.test", b"sahara-guestcheck-v1",
                         b"docs/scenarios", *(name.encode() for name in EXAMPLES)):
                self.assertNotIn(name, data)
            for bad in ((None, 40, self.nonce), ("unknown", 40, self.nonce), ("split", 10, self.nonce),
                        ("split", 40, "invalid"), ("managed", None, self.nonce)):
                with self.assertRaises(ValueError):
                    make_initramfs(root, root / "bad", *bad)

    def test_cli_refuses_unpaired_options_and_instant_transcript(self):
        with tempfile.TemporaryDirectory() as folder, mock.patch("eval.guestcheck.run.subprocess.Popen") as popen, \
                mock.patch("sys.stdout", new_callable=io.StringIO), mock.patch("sys.stderr", new_callable=io.StringIO):
            root = Path(folder)
            for name in ("init", "sahara", "app.test", "qemu", "kernel"):
                (root / name).write_bytes(("fixture-" + name).encode())
            output = root / "run"
            argv = ["run.py", "--directory", folder, "--output", str(output), "--arch", "amd64",
                    "--qemu", str(root / "qemu"), "--kernel", str(root / "kernel")]
            for invalid in (["--drill", "managed"], ["--seconds", "40"], ["--drill", "cold", "--seconds", "30"],
                            ["--drill", "split", "--seconds", "1800", "--timeout", "1800"]):
                with mock.patch("sys.argv", argv + invalid), self.assertRaises(SystemExit):
                    run()
                popen.assert_not_called()
                self.assertFalse(output.exists())
            self.sha = digest(root / "sahara")
            process = popen.return_value.__enter__.return_value
            process.stdout = io.BytesIO(("\r\n".join(self.transcript()) + "\r\n").encode())
            with mock.patch("sys.argv", argv + ["--drill", "split", "--seconds", "40"]), \
                    mock.patch("eval.guestcheck.run.secrets.token_hex", return_value=self.nonce):
                self.assertEqual(run(), 1)
            args = popen.call_args.args[0]
            self.assertEqual(args[args.index("-nic") + 1], "none")
            options = args[args.index("-append") + 1]
            self.assertIn("noapic", options.split())
            self.assertEqual(json.loads((output / "report.json").read_bytes())["kernel_options"], options)
            self.assertTrue({"-drive", "-blockdev", "-fsdev", "-virtfs", "-icount", "-rtc"}.isdisjoint(args))
            self.assertFalse((output / "drill.json").exists())
            self.assertFalse(json.loads((output / "report.json").read_bytes())["passed"])


if __name__ == "__main__":
    unittest.main()
