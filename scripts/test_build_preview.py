"""Unsigned development packages are reproducible, explicit, and local only."""
import json
from pathlib import Path
import runpy
import tarfile
import tempfile
import unittest
import zipfile

BUILD = runpy.run_path(str(Path(__file__).with_name("build-preview.py")))
CAPTURE = BUILD["CAPTURE"]


class PreviewArchiveTests(unittest.TestCase):
    def test_enterprise_lab_only_includes_named_manuals_and_rehearsals(self):
        for name in ("regional-partitions.zh-CN.md", "regional-chain.zh-CN.md",
                     "process-mixed.zh-CN.md", "regional-rehearsal-v2.ndjson", "local-ranking.zh-CN.md",
                     "capability-study.zh-CN.md", "workflow-timeline.zh-CN.md"):
            self.assertTrue(CAPTURE["allowed"]("docs/enterprise-lab/" + name), name)
        for name in ("private-notes.md", "station.db", "observations.json", "sahara-ai-authority.json",
                     "sahara-ai-review.json", "private/regional-rehearsal-v2.ndjson"):
            self.assertFalse(CAPTURE["allowed"]("docs/enterprise-lab/" + name), name)

    def test_inventory_includes_program_fixtures_but_no_private_state(self):
        self.assertTrue(CAPTURE["allowed"]("scripts/test-windows.ps1"))
        self.assertTrue(CAPTURE["allowed"]("scripts/test-scenario-review.ps1"))
        for name in [
            "internal/app/site_runtime.go", "internal/app/wizardweb/wizard.js", "internal/control/web/index.html",
            "internal/access/web/login.html", "internal/control/testdata/fleet_console.py",
            "internal/control/web/skills/event-search/SKILL.md", "internal/control/web/sahara.jpg", "internal/control/web/mark.svg",
            "internal/app/testdata/sites_status.py",
            "internal/app/testdata/behavior_report.py", "internal/app/testdata/status_editor.py",
            "internal/app/wizardweb/install_browser.py", "internal/app/wizardweb/install.html",
            "internal/app/wizardweb/install.js",
            "docs/wizard-install.zh-CN.md", "internal/app/wizard_install_darwin_test.go",
            "docs/directory-review.schema.json",
            "docs/scenarios/README.zh-CN.md", "docs/scenarios/editor.html", "docs/scenarios/test_editor.py",
            "docs/status-template-v2/editor.html",
            "third_party/foo@v1.0.0/LICENSE", "eval/study/cutover-policy.example.json",
            "eval/study/testdata/association-input.json", "eval/study/testdata/association-truth.json",
            "eval/study/testdata/lab-task-plan.json", "eval/study/testdata/lab-task-trace.json",
            "eval/study/testdata/synthetic-artifacts.json", "docs/sahara-v3-acceptance-matrix.json",
            "docs/sahara-v3-round4-integration.json", "docs/sahara-v3-round5-portability.json",
            "docs/sahara-v3-round5-gates.json", "cmd/sahara-hivm/acceptance.md",
            "eval/study/testdata/attribution/plan.json", "eval/study/testdata/attribution/frame.json",
            "eval/study/testdata/attribution/predictions.jsonl", "eval/clientcheck/review.py",
            "eval/guestcheck/run.py", "eval/corpus/v1/samples.jsonl", "docs/scenarios/artifact-search.json",
            "eval/guestcheck/init_linux.go", "docs/scenarios/enterprise-device-handoff.json",
            "docs/scenarios/enterprise-purchase-review.json", "docs/scenarios/enterprise-purchase-review-inventory.json",
            "docs/scenarios/enterprise-training-review.json", "docs/scenarios/enterprise-training-review-inventory.json",
            "docs/scenarios/enterprise-shipment-review.json", "docs/scenarios/enterprise-shipment-review-inventory.json",
            "docs/scenarios/enterprise-device-inventory.json", "docs/swarm-association-results.json", "eval/clientcheck/suite.py",
            "scripts/check_guides.py", "scripts/preview_validation.py", "scripts/preview-validation.html",
            "deploy/standalone.md",
        ]:
            self.assertTrue(CAPTURE["allowed"](name), name)
        self.assertTrue(all(CAPTURE["allowed"](name) for name in CAPTURE["SOURCE"]["ACCEPTANCE_FILES"]))
        for name in [
            "internal/site/.env", "internal/control/monitor.sites.json", "docs/scenarios/work.sites.json.bak",
            "internal/control/test.directory.json.go", "docs/scenarios/company.directory.json",
            "docs/scenarios/another.html",
            "docs/scenarios/enterprise-training-review-private.json", "docs/swarm-association-private.json",
            "internal/control/private.oidc.json.go", "docs/scenarios/device.fleet.json",
            "docs/scenarios/local.indicators.json", "docs/scenarios/company.json",
            "docs/handoff-v1/receipt.customer.json", "internal/private.indicators.json.go",
            "eval/unpublished/sample.go", "eval/study/pilot/notes.md", "eval/guestcheck/out/debug.go",
            "third_party/secrets/README.md", "internal/control/web/token.pem",
            "internal/control/web/debug.txt", "internal/control/web/data.json", "docs/private/health.md",
            "eval/user/submission.jsonl", "eval/protocol-chain/input.zip", "eval/secret.token",
            "eval/study/testdata/attribution/results.jsonl", "eval/clientcheck/test-output.jsonl",
            "eval/study/testdata/association-private.json",
            "eval/study/testdata/lab-task-private-trace.json", "docs/sahara-v3-private-evidence.json",
            "cmd/go/../payload.go", "internal//duplicate.go", "/cmd/absolute.go",
            "internal/aux.go", r"internal\alternate.go", "C:/path/file.go", "scripts/custom.py",
            "internal/state/cache.db", "internal/state/archive.tar.age", "docs/unknown.html",
            "docs/status-template-v2/local.html", "docs/status-template-v2/editor.backup.html",
            "internal/app/testdata/sample.behavior.json.py", "internal/control/web/archive.case-compare.html",
        ]:
            self.assertFalse(CAPTURE["allowed"](name), name)

    def test_archives_repeat_exactly_preserve_modes_and_refuse_overwrite(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            files = {"sahara": b"program", "third_party/foo@v1.2.3/LICENSE": b"notice", "guide.md": "试用".encode()}
            for ext in (".zip", ".tar.gz"):
                one, two = root / ("one" + ext), root / ("two" + ext)
                BUILD["archive"](one, files, "site")
                BUILD["archive"](two, dict(reversed(files.items())), "site")
                self.assertEqual(one.read_bytes(), two.read_bytes())
                with self.assertRaises(FileExistsError):
                    BUILD["archive"](one, files, "site")
                if ext == ".zip":
                    with zipfile.ZipFile(one) as z:
                        self.assertEqual(z.getinfo("site/sahara").external_attr >> 16 & 0o777, 0o755)
                        self.assertEqual(z.read("site/guide.md"), files["guide.md"])
                else:
                    with tarfile.open(one) as t:
                        self.assertEqual(t.getmember("site/sahara").mode, 0o755)
                        self.assertEqual(t.getmember("site/guide.md").mode, 0o644)
                        self.assertTrue(all(m.mtime == BUILD["FIXED_UNIX_TIME"] for m in t))
            for invalid in ({"../unsafe": b"1"}, {"first": b"x", "FIRST": b"y"}, {r"a\b": b"1"},
                            {"folder": b"x", "folder/item": b"y"},
                            {"Docs/one.md": b"x", "docs/two.md": b"y"},
                            {"a" * 256: b"x"}, {"a" * 200 + "/" + "b" * 200: b"x"}, {}):
                with self.assertRaises(ValueError):
                    BUILD["archive"](root / "bad.zip", invalid)
                self.assertFalse((root / "bad.zip").exists())

    def test_local_source_revision_and_binary_are_kept_separate(self):
        meta = {"version": "2.14.0-dev", "source_sha256": "a" * 64, "control_schema": 23,
                "preview": 2, "signed": False, "base_commit": "b" * 40}
        info = {"Deps": [{"Path": "example.com/test", "Version": "v1.0.0"}], "GoVersion": "go1.27.5"}
        files = {f"docs/{name}.zh-CN.md": b"doc" for name in BUILD["REQUIRED_MANUALS"]}
        for guide in ("local-preview", "setup-wizard", "site-snapshots", "offline-source-context", "quarantine", "operations-reports",
                      *CAPTURE["SOURCE"]["SWARM_GUIDES"]):
            missing = files.copy()
            missing.pop(f"docs/{guide}.zh-CN.md")
            with self.assertRaisesRegex(ValueError, "missing preview manual"):
                BUILD["application_files"](missing, info, meta, "windows/amd64", b"my-program")
        files["internal/app/demo.go"] = b"source"
        with self.assertRaisesRegex(ValueError, "missing offline preview asset"):
            BUILD["application_files"](files, info, meta, "windows/amd64", b"my-program")
        for asset in BUILD["APP_ASSETS"]:
            files[asset] = b"<html>fixture</html>" if asset.endswith(".html") else b"{}"
        for asset in BUILD["APP_ASSETS"]:
            missing = files.copy()
            missing.pop(asset)
            with self.assertRaisesRegex(ValueError, "missing offline preview asset"):
                BUILD["application_files"](missing, info, meta, "windows/amd64", b"my-program")
        files["docs/scenarios/test_editor.py"] = b"test source"
        payload = BUILD["application_files"](files, info, meta, "windows/amd64", b"my-program")
        for asset in BUILD["APP_ASSETS"]:
            self.assertEqual(payload[asset], files[asset])
        self.assertNotIn(b"<html>fixture", payload["START-HERE.html"])
        self.assertNotIn("internal/app/demo.go", payload)
        self.assertNotIn("docs/scenarios/test_editor.py", payload)
        manifest = json.loads(payload["BUILD.json"])
        self.assertIs(manifest["signed"], False)
        self.assertEqual(manifest["sha256"], BUILD["checksum"](b"my-program"))
        self.assertNotEqual(manifest["sha256"], manifest["source_sha256"])
        sbom = json.loads(payload["sahara.sbom.cdx.json"])
        self.assertEqual(len(sbom["components"]), 1)
        self.assertEqual(sbom["metadata"]["component"]["hashes"][0]["content"], manifest["sha256"])
        self.assertEqual(sbom["dependencies"][0]["dependsOn"], [sbom["components"][0]["bom-ref"]])
        self.assertEqual(payload.pop("SHA256SUMS"), BUILD["filesums"](payload))
        self.assertNotIn(b"~", payload["START-HERE.zh-CN.md"])

    def test_staging_must_not_overwrite_anything(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            marker = root / "keep"
            marker.write_bytes(b"keep")
            with self.assertRaises(ValueError):
                BUILD["build"](root / "staging", root, 2)
            self.assertEqual(marker.read_bytes(), b"keep")
            self.assertFalse((root / "staging").exists())


if __name__ == "__main__":
    unittest.main()
