"""Synthetic records only, including an offline, no-script browser check."""
from copy import deepcopy
import json
import os
from pathlib import Path
import runpy
import tempfile
from types import SimpleNamespace
import unittest
from unittest import mock

from eval.guestcheck import test_run
from scripts import preview_validation as report

KIT_TESTS = runpy.run_path(str(Path(__file__).with_name("test_verify_preview.py")))


def sample(seconds):
    sample_drills = test_run.DrillChecks()
    targets = []
    for target in report.TARGETS:
        platform = {"target": target, "binary_sha256": "a" * 64, "drills": []}
        if target != report.WINDOWS:
            platform["matrix"] = {"tests": ["TestSynthetic"], "elapsed_seconds": 1,
                                  "environment": {"kernel": "test", "kernel_options": "fixture"}}
        for mode in report.TITLES:
            key = report.digest(f"{mode}-{target}-{seconds}".encode())
            platform["drills"].append({
                "mode": mode, "log_sha256": key, "report_sha256": key,
                "report": sample_drills.aggregate(mode, seconds),
            })
        targets.append(platform)
    return {"platforms": targets, "outage_seconds": seconds}


def synthetic():
    high_water = {k + "_p99_ms": 85.025 for k in report.PHASES}
    runs = [{"index": i, "metrics": {**high_water, "burst_max_ms": 650, "replayed": 10000,
                                     "active_recovery_ms": 20400, "burst_confirmed": 10500}} for i in range(1, 4)]
    cases = [{"package": "internal/sensor", "versions": {"synthetic": "1.2.3"},
              "test": "TestFixture/Long" + "x" * 90 + "<script>"}]
    suite = {"race": False, "packages": 8, "counts": {"pass": 15, "skip": 1, "fail": 0},
             "historical_binaries": {"11": "b"*64, "19": "c"*64, "19_alt": "d"*64, "22": "e"*64},
             "clients": {"checks": cases, "counts": {"pass": 1}}, "skips": ["TestSyntheticSkip"]}
    return {
        "manifest": {"version": "test", "control_schema": 23, "go": "synthetic",
                     "source_sha256": "a" * 64, "preview": 2, "base_commit": "b" * 40,
                     "targets": {target: {"sha256": "c" * 64} for target in report.TARGETS}},
        "checksums_sha256": "f" * 64, "rehearsal": sample(40), "long": sample(1800),
        "go": [suite, {**suite, "race": True}], "capacity": {"runs": runs, "worst": high_water},
    }


class ValidationReportTests(unittest.TestCase):
    def test_manifest_cannot_borrow_different_source(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            kit = root / "kit"
            pin = KIT_TESTS["fixture"](kit)
            data = json.loads((kit / "PREVIEW.json").read_bytes())
            stage = root / "stage"
            stage.mkdir()
            capture = {key: data[key] for key in ("files", "base_commit", "source_sha256")}
            for key in capture:
                modified = {**capture, key: 2 if key == "files" else "0" * len(capture[key])}
                (stage / "capture.json").write_bytes(report.write_json(modified))
                with self.assertRaises(ValueError):
                    report.summarize(SimpleNamespace(directory=kit, stage=stage, checksums_sha256=pin))

    def test_same_program_matrix_and_unique_records(self):
        data = synthetic()
        a, b = data["rehearsal"], data["long"]
        report.check_same_build(a, b)
        self.assertEqual(sum(item[2] for item in report.drill_rows(a)), 60)
        self.assertEqual(sum(item[2] for item in report.drill_rows(b)), 2700)
        for mutate in (lambda x: x.update(binary_sha256="d" * 64),
                       lambda x: x["matrix"].update(tests=["other"]),
                       lambda x: x["drills"][0].update(log_sha256=x["drills"][1]["log_sha256"])):
            changed = deepcopy(b)
            mutate(changed["platforms"][1])
            with self.assertRaises(ValueError):
                report.check_same_build(a, changed)

    def test_existing_outputs_and_changes_rejected(self):
        data = synthetic()
        parts = report.package(data)
        self.assertEqual(parts, report.package(data))
        self.assertEqual(json.loads(parts["evidence.json"]), data)
        doc = parts["index.html"].decode()
        self.assertIn("2,700", doc)
        self.assertIn(report.digest(parts["evidence.json"]), doc)
        self.assertNotIn("<script>", doc)
        self.assertNotIn("@@", doc)
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp) / "new"
            report.publish(folder, parts)
            report.publish(folder, parts, True)
            with self.assertRaises(FileExistsError):
                report.publish(folder, parts)
            (folder / "index.html").write_bytes(b"changed")
            with self.assertRaises(ValueError):
                report.publish(folder, parts, True)
            (folder / "index.html").write_bytes(parts["index.html"])
            (folder / "unreviewed.html").write_bytes(b"extra")
            with self.assertRaises(ValueError):
                report.publish(folder, parts, True)

    def test_load_requires_exact_bytes_and_external_exit(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            lab, exe = root / "lab.exe", root / "app.exe"
            lab.write_bytes(b"measure")
            exe.write_bytes(b"candidate")
            pin = report.digest(b"measure")
            manifest = {"targets": {report.WINDOWS: {"sha256": report.digest(b"candidate")}}}
            for index in (1, 2, 3):
                directory = root / "capacity" / str(index)
                directory.mkdir(parents=True)
                (directory / "shell-exit").write_bytes(b"0")
                (directory / "status.json").write_text(
                    '{"replica_fault_mode":"private_acl_check_failed","latency_scope":"all_phases"}', encoding="ascii")
            result = dict(binary_sha256=report.digest(b"candidate"), capacity_sha256=pin, passed=True,
                          run_count=3, replica_fault_mode="private_acl_check_failed",
                          p99_budget_ms=500, latency_scope="all_phases")
            with mock.patch.dict(report.LAB, {"summarize": lambda _: result}):
                self.assertIs(report.capacity(root, exe, lab, pin, manifest), result)
                with self.assertRaises(ValueError):
                    report.capacity(root, lab, exe, pin, manifest)
                with self.assertRaises(ValueError):
                    report.capacity(root, exe, lab, "0" * 64, manifest)
                (directory / "shell-exit").write_bytes(b"1")
                with self.assertRaises(ValueError):
                    report.capacity(root, exe, lab, pin, manifest)

    @unittest.skipUnless(os.getenv("SAHARA_UI_CHROMIUM"), "set SAHARA_UI_CHROMIUM for browser validation")
    def test_browser(self):
        from playwright.sync_api import sync_playwright

        with tempfile.TemporaryDirectory() as tmp, sync_playwright() as runner:
            folder = Path(tmp) / "new"
            report.publish(folder, report.package(synthetic()))
            browser = runner.chromium.launch(executable_path=os.environ["SAHARA_UI_CHROMIUM"],
                                             args=["--disable-background-networking"])
            try:
                page = browser.new_page(offline=True, service_workers="block")
                visits, errors = [], []
                page.on("request", lambda r: visits.append(r.url))
                page.on("pageerror", lambda e: errors.append(str(e)))
                page.on("console", lambda m: errors.append(m.text) if m.type == "error" else None)
                page.goto((folder / "index.html").as_uri())
                self.assertEqual(page.locator("meter").count(), 9)
                self.assertEqual(page.locator("script").count(), 0)
                for element in page.locator("details summary").all():
                    element.click()
                self.assertEqual(page.locator("#recover tbody tr:visible").count(), 18)
                for width in (1440, 840, 768, 390, 320):
                    page.set_viewport_size({"width": width, "height": 900})
                    self.assertTrue(page.evaluate("document.documentElement.scrollWidth <= window.innerWidth"), width)
                for element in page.locator("details summary").all():
                    element.click()
                self.assertEqual(page.locator("#recover tbody tr:visible").count(), 9)
                page.emulate_media(media="print")
                self.assertEqual(page.locator("#recover tbody tr:visible").count(), 18)
                self.assertTrue(page.locator("#tests li code").first.is_visible())
                self.assertTrue(page.pdf(format="A4").startswith(b"%PDF-"))
                self.assertEqual(visits, [(folder / "index.html").as_uri()])
                self.assertFalse(errors, errors)
            finally:
                browser.close()


if __name__ == "__main__":
    unittest.main()
