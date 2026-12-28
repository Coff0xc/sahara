"""Strict host review of synthetic fixtures. No program execution or live receipt."""
from copy import deepcopy
from datetime import datetime, timezone
import json
from pathlib import Path
import tempfile
import unittest

from eval.guestcheck import review, test_run


class ReviewChecks(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.sample = test_run.DrillChecks()
        self.sha = self.sample.sha

    def fixture_win(self, mode, seconds=40):
        directory = self.root / "windows-amd64" / f"{mode}-{seconds}"
        directory.mkdir(parents=True)
        example = self.sample.aggregate(mode, seconds)
        if mode == "managed":
            example["platform"] = "windows/amd64"
        else:
            example["os"] = "windows"
        stamp = datetime(2000, 1, 1, tzinfo=timezone.utc)
        start = stamp.timestamp()
        events = []
        for action, name, elapsed in [("start", False, 0), ("run", True, 0), ("pass", True, seconds+16),
                                      ("pass", False, seconds+17)]:
            event = {"Action": action, "Time": datetime.fromtimestamp(start+elapsed, tz=timezone.utc).isoformat(),
                     "Package": review.PACKAGE}
            if name:
                event["Test"] = review.DRILLS[mode]
            if elapsed:
                event["Elapsed"] = elapsed
            events.append(json.dumps(event))
        (directory / "test.jsonl").write_text("\n".join(events) + "\n", encoding="ascii")
        (directory / "drill.json").write_text(json.dumps(example), encoding="ascii")
        (directory / "exit.txt").write_bytes(b"0\r\n")
        return directory, example

    def test_windows_separate_evidence(self):
        for seconds in (40, 1800):
            for mode in review.DRILLS:
                self.fixture_win(mode, seconds)
            row = review.review_target(self.root, "windows/amd64", self.sha, seconds)
            self.assertEqual([v["mode"] for v in row["drills"]], list(review.DRILLS))
            self.assertNotIn("test.jsonl", json.dumps(row))
            self.assertNotIn(str(self.root), json.dumps(row))
            with self.assertRaises(ValueError):
                review.review_target(self.root, "windows/amd64", "c"*64, seconds)

    def test_windows_report_evidence(self):
        d, raw = self.fixture_win("cold")
        review.windows_record(d, self.sha, "cold", 40)
        for mismatch in ({"os": "linux"}, {"arch": "arm64"}, {"private_text": "sensitive-fixture"},
                         {"duplicate_rows": False}, {"outage_target_seconds": 1800}, {"passed": False},
                         {"started_utc": "2000-01-01T00:00:04Z", "ended_utc": "2000-01-01T00:01:01Z"}):
            (d/"drill.json").write_text(json.dumps({**raw, **mismatch}))
            with self.assertRaises(ValueError):
                review.windows_record(d, self.sha, "cold", 40)
        (d/"drill.json").write_text(json.dumps(raw))
        original = (d/"test.jsonl").read_text()
        for changed in (original * 2, original.replace("pass", "skip"),
                        original.replace("pass", "fail"), original.replace("ColdRecovery", "Outage"),
                        original.replace('"Elapsed": 56', '"Elapsed": 12')):
            (d/"test.jsonl").write_text(changed)
            with self.assertRaises(ValueError):
                review.windows_record(d, self.sha, "cold", 40)
        (d/"test.jsonl").write_text(original)
        (d/"exit.txt").write_bytes(b"1\n")
        with self.assertRaises(ValueError):
            review.windows_record(d, self.sha, "cold", 40)

    def fixture_linux(self, mode="matrix", seconds=40):
        d = self.root / "linux-amd64" / ("matrix" if mode == "matrix" else f"{mode}-{seconds}")
        d.mkdir(parents=True)
        artifacts = {"app.test": self.sha, "init": self.sha, "sahara": self.sha}
        meta = {"arch":"amd64", "passed":True, "timeout":False, "test_uid":65534, "ram_mib":2048,
                "kernel_options":review.GUEST["kernel_options"]("amd64"),
                "machine":"pc", "cpu_model":"max", "cpus":2,
                "environment":"linux_qemu_tcg_ram_only_no_nic", "qemu_sha256":self.sha, "kernel_sha256":self.sha,
                "ramdisk_sha256":self.sha, "elapsed_seconds":seconds + 22, "artifacts":artifacts}
        if mode == "matrix":
            artifacts.update(review.GUEST["EXAMPLES"])
            for pkg in review.GUEST["SUITES"]:
                artifacts[pkg + ".test"] = self.sha
            lines = test_run.GuestChecks().matrix_log("amd64", self.sha)
            lines[0] = self.sample.transcript()[0]
        else:
            lines = self.sample.transcript(mode, seconds)
            blob = lines[-3].removeprefix("SAHARA_DRILL_JSON ").encode("ascii")
            (d/"drill.json").write_bytes(blob)
            meta.update(drill=mode, seconds=seconds, drill_nonce=self.sample.nonce,
                        drill_report_sha256=review.digest(blob))
        log = ("\n".join(lines)+"\n").encode("ascii")
        meta.update(log_sha256=review.digest(log), tests=[v.split()[2] for v in lines if v.startswith("--- PASS: Test")],
                    guest=lines[0])
        (d/"guest.log").write_bytes(log)
        (d/"report.json").write_text(json.dumps(meta))
        return d, meta

    def test_no_guest_mix(self):
        self.fixture_linux()
        for mode in review.DRILLS:
            d, meta = self.fixture_linux(mode)
        result = review.review_target(self.root, "linux/amd64", self.sha, 40)
        self.assertEqual(len(result["drills"]), 3)
        self.assertGreater(len(result["matrix"]["tests"]), 50)
        changed = deepcopy(meta)
        changed["artifacts"]["init"] = "d"*64
        for item in (changed, {**meta, "environment": "native"}, {**meta, "test_uid": 0},
                     {**meta, "arch": "arm64"}, {**meta, "drill_nonce": "3"*32},
                     {**meta, "kernel_options":review.GUEST["kernel_options"]("arm64")},
                     {**meta, "cpus": 1}, {**meta, "cpu_model":"host"}, {**meta, "machine":"other"},
                     {**meta, "log_sha256": "3"*64}):
            (d/"report.json").write_text(json.dumps(item))
            with self.assertRaises(ValueError):
                review.review_target(self.root, "linux/amd64", self.sha, 40)
        (d/"report.json").write_text(json.dumps(meta))
        with (d/"drill.json").open("ab") as f:
            f.write(b"\n")
        with self.assertRaises(ValueError):
            review.review_target(self.root, "linux/amd64", self.sha, 40)


if __name__ == "__main__":
    unittest.main()
