"""Release inventory regressions use only temporary local Git repositories."""

import hashlib
import importlib.util
import json
import os
import shutil
import subprocess
import tarfile
import tempfile
import unittest
from pathlib import Path, PurePosixPath
from unittest import mock

SPEC = importlib.util.spec_from_file_location(
    "package_source", Path(__file__).with_name("package-source.py")
)
packager = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(packager)
NOTICE_SPEC = importlib.util.spec_from_file_location(
    "check_release_notices", Path(__file__).with_name("check-release-notices.py")
)
notices = importlib.util.module_from_spec(NOTICE_SPEC)
NOTICE_SPEC.loader.exec_module(notices)
RELEASE_SPEC = importlib.util.spec_from_file_location(
    "build_release", Path(__file__).with_name("build-release.py")
)
release = importlib.util.module_from_spec(RELEASE_SPEC)
RELEASE_SPEC.loader.exec_module(release)
GIT = shutil.which("git")


class ReleaseReadmeTests(unittest.TestCase):
    def test_release_notes_use_exact_version_and_exclude_adjacent_entries(self):
        with tempfile.TemporaryDirectory() as root:
            source = Path(root)
            path = source / "CHANGELOG.md"
            entry = "## [3.0.0] - 2026-12-29\n\n### Added\n\n调查回放\n"
            path.write_text("# Changelog\n## [Unreleased]\nNext\n" + entry + "## [2.10.1]\nOld\n", encoding="utf-8")
            self.assertEqual(release.release_changes(source, "3.0.0"), "### Added\n\n调查回放")
            self.assertEqual(release.release_changes(source, "3.1.0-dev"), "Next")
            for content in ("", "## [3.0.0]\n", entry + entry, "## [3.0.01]\nOther\n"):
                path.write_text("# Changelog\n" + content, encoding="utf-8")
                with self.assertRaisesRegex(ValueError, "changelog entry"):
                    release.release_changes(source, "3.0.0")

    def test_backup_schema_ceiling_must_match_built_candidate(self):
        identity = {"version": "2.14.0-dev", "control_schema": 23}
        with tempfile.TemporaryDirectory() as root:
            source = Path(root)
            (source / "deploy").mkdir()
            helper = source / "deploy" / "backup_support.py"
            for name in ("README.md", "README_ZH.md"):
                (source / name).write_text("**Candidate 2.14.0-dev** uses schema 23.\n", encoding="utf-8")
            for ceiling in (8, 22, 23, 24):
                helper.write_text(f"MAX_CONTROL_SCHEMA = {ceiling}\n", encoding="utf-8")
                with self.subTest(ceiling=ceiling), mock.patch.object(
                    release, "run", side_effect=[json.dumps(identity), "sahara 2.14.0-dev"]
                ):
                    if ceiling == 23:
                        self.assertEqual(release.candidate_metadata(source, "sahara", None), identity)
                    else:
                        with self.assertRaisesRegex(ValueError, "production backup"):
                            release.candidate_metadata(source, "sahara", None)

    def test_stale_schema_or_version_in_either_readme_blocks_candidate(self):
        identity = {"version": "2.14.0-dev", "control_schema": 23}
        header = "**Candidate 2.14.0-dev** uses schema 23.\n"
        with tempfile.TemporaryDirectory() as root:
            source = Path(root)
            for name in ("README.md", "README_ZH.md"):
                (source / name).write_text(header, encoding="utf-8")
            release.validate_readmes(source, identity)
            for name in ("README.md", "README_ZH.md"):
                for stale in (header.replace("2.14.0-dev", "2.13.0-dev"), header.replace("23", "22")):
                    with self.subTest(name=name, stale=stale):
                        (source / name).write_text(stale, encoding="utf-8")
                        with self.assertRaisesRegex(ValueError, name):
                            release.validate_readmes(source, identity)
                        (source / name).write_text(header, encoding="utf-8")


class ReleaseAssetTests(unittest.TestCase):
    """No real builds, container engine, tags or network access."""

    def setUp(self):
        root = tempfile.TemporaryDirectory()
        self.addCleanup(root.cleanup)
        self.stage = Path(root.name)
        self.metadata = {"version": "7.0.1", "control_schema": 23}
        self.revision = "a" * 40
        self.tree = "b" * 40
        self.programs = {
            "linux/amd64": "sahara-linux-amd64",
            "linux/arm64": "sahara-linux-arm64",
            "darwin/amd64": "sahara-darwin-amd64",
            "darwin/arm64": "sahara-darwin-arm64",
            "windows/amd64": "sahara-windows-amd64.exe",
            "windows/arm64": "sahara-windows-arm64.exe",
        }
        self.helper_names = {
            "sahara-guest": "sahara-guest-linux-amd64", "sahara-hivm": "sahara-hivm-linux-amd64",
        }
        self.assets = {
            *self.programs.values(), *self.helper_names.values(),
            "sahara-image-linux-amd64.tar", "sahara.sbom.cdx.json", "sahara-source.tar.gz",
            "release-notes.md",
        }
        for name in self.assets:
            (self.stage / name).write_bytes(b"synthetic " + name.encode("ascii"))
        self.image = {
            "config_digest": "sha256:" + "c" * 64, "target": "linux/amd64",
            "binary_sha256": release.sha256(self.stage / self.programs["linux/amd64"]),
            "archive": "sahara-image-linux-amd64.tar", "control_schema": 23,
        }
        self.info = {"GoVersion": "go1.26.0"}
        self.builds = {k: (self.stage / v, self.info) for k, v in self.programs.items()}
        self.helpers = {k: (self.stage / v, self.info) for k, v in self.helper_names.items()}
        notes = release.release_notes(self.revision, self.metadata, self.image, "### Added\n\nInvestigation replay")
        self.assertIn("### Added\n\nInvestigation replay", notes)
        (self.stage / "release-notes.md").write_bytes(notes.encode())

    def finish(self):
        release.write_release_inventory(
            self.stage, self.revision, self.tree, self.metadata, self.image,
            self.builds, self.helpers,
        )

    def test_exact_go_updater_inventory_and_platform_instructions(self):
        self.finish()
        files = {p.name for p in self.stage.iterdir()}
        self.assertEqual(files, self.assets | {"release-provenance.json", "SHA256SUMS"})
        p = json.loads((self.stage / "release-provenance.json").read_bytes())
        self.assertEqual(p["programs"], self.programs)
        self.assertEqual(p["helpers"], self.helper_names)
        self.assertEqual(p["control_schema"], 23)
        self.assertEqual(p["commit"], self.revision)
        self.assertEqual(p["tree"], self.tree)
        self.assertEqual(len(p["sha256"]), 12)
        digests = {n: hashlib.sha256((self.stage / n).read_bytes()).hexdigest() for n in self.assets}
        self.assertEqual(p["sha256"], digests)
        digests["release-provenance.json"] = release.sha256(self.stage / "release-provenance.json")
        expected = "".join(f"{digest}  {name}\n" for name, digest in sorted(digests.items()))
        self.assertEqual((self.stage / "SHA256SUMS").read_bytes(), expected.encode("ascii"))
        notes = (self.stage / "release-notes.md").read_text(encoding="utf-8")
        for filename in (*self.programs.values(), "SOURCE-SHA256SUMS", "self-test", "local",
                         "docs/status-template-v2/editor.html", "docs/scenarios/editor.html", "setup-wizard.zh-CN.md",
                         "wizard-install.zh-CN.md",
                         "control-upgrade.zh-CN.md", "offline-updates.zh-CN.md"):
            self.assertIn(filename, notes)

    def test_extra_source_sidecar_and_unknown_files_block_inventory(self):
        for name in ("sahara-source.tar.gz.json", "operations.html", "receipt.json", "unexpected.dat"):
            with self.subTest(name=name):
                path = self.stage / name
                path.write_bytes(b"synthetic unapproved data")
                with self.assertRaisesRegex(ValueError, "additional"):
                    self.finish()
                self.assertFalse((self.stage / "release-provenance.json").exists())
                self.assertFalse((self.stage / "SHA256SUMS").exists())
                self.assertTrue(path.exists())
                path.unlink()

    def test_incomplete_or_inconsistent_inventory_is_rejected(self):
        with mock.patch.object(self, "tree", "b" * 64):
            with self.assertRaisesRegex(ValueError, "source tree identity"):
                self.finish()
        with mock.patch.dict(self.info, GoVersion="devel"):
            with self.assertRaisesRegex(ValueError, "Go toolchain"):
                self.finish()
        for bad in ("01.2.3", "1.0.2147483648", "1.0.01"):
            with self.subTest(version=bad), mock.patch.dict(self.metadata, version=bad):
                with self.assertRaisesRegex(ValueError, "stable version"):
                    self.finish()
        with mock.patch.dict(self.image, binary_sha256="d" * 64):
            with self.assertRaisesRegex(ValueError, "verified image"):
                self.finish()
        with mock.patch.dict(self.builds, {"darwin/arm64": self.builds["linux/arm64"]}):
            with self.assertRaisesRegex(ValueError, "target inventory"):
                self.finish()
        missing = self.stage / "sahara-guest-linux-amd64"
        missing.unlink()
        with self.assertRaisesRegex(ValueError, "missing"):
            self.finish()
        missing.touch()
        with self.assertRaisesRegex(ValueError, "regular files"):
            self.finish()
        self.assertFalse((self.stage / "release-provenance.json").exists())


@unittest.skipUnless(GIT, "Git is required for release inventory tests")
class PackageSourceTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name, "repository")
        self.root.mkdir()
        self.output = Path(self.temporary.name, "release.tar.gz")
        self.manifest = self.output.with_suffix(".gz.json")
        self.git("init", "--quiet")
        for name in packager.ROOT_FILES:
            self.write(name, "synthetic release source\n")
        self.write("pkg/trialprotocol/protocol.go", "package trialprotocol\n")
        self.write("pkg/trialclient/client.go", "package trialclient\n")
        self.write("internal/example.go", "package example\n")
        self.write("deploy/bootstrap.sh", "#!/bin/sh\nexit 0\n")
        self.git("add", "--", ".")
        self.git("update-index", "--chmod=+x", "deploy/bootstrap.sh")

    def git(self, *arguments):
        return subprocess.run(  # noqa: S603 - fixed local Git operations in a temporary repository.
            [GIT, "-C", str(self.root), *arguments],
            capture_output=True,
            check=True,
            timeout=15,
        ).stdout

    def write(self, name, content):
        path = self.root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8", newline="\n")
        return path

    def test_only_tracked_release_files_and_matching_content_hashes(self):
        self.write("src/sahara/legacy.py", "# retained migration oracle\n")
        self.write("docs/evidence/production.json", '{"synthetic":true}\n')
        self.git("add", "--", "src", "docs")
        self.write("deploy/credentials.json", '{"token":"synthetic-secret"}\n')
        self.write("scripts/.env.backup", "TOKEN=synthetic-secret\n")
        self.write("internal/state.db-wal", "synthetic journal\n")
        updated = b"package example\n// current tracked working copy\n"
        (self.root / "internal/example.go").write_bytes(updated)
        result = packager.package(self.root, self.output)
        manifest = json.loads(self.manifest.read_text(encoding="utf-8"))
        with tarfile.open(self.output) as archive:
            names = archive.getnames()
            self.assertEqual(set(names), set(packager.ROOT_FILES) | {
                "internal/example.go", "deploy/bootstrap.sh",
                "pkg/trialprotocol/protocol.go", "pkg/trialclient/client.go",
            })
            for member in archive.getmembers():
                self.assertTrue(member.isfile())
                content = archive.extractfile(member).read()
                self.assertEqual(
                    manifest["files"][member.name], hashlib.sha256(content).hexdigest()
                )
            self.assertEqual(archive.extractfile("internal/example.go").read(), updated)
            self.assertEqual(archive.getmember("deploy/bootstrap.sh").mode, 0o755)
        self.assertEqual(result["files"], len(names))
        self.assertEqual(result["sha256"], hashlib.sha256(self.output.read_bytes()).hexdigest())
        self.assertEqual(manifest["archive_sha256"], result["sha256"])

    def test_source_archive_is_independent_of_output_name_and_header_time(self):
        other = self.output.with_name("second-source.tar.gz")
        first = packager.package(self.root, self.output)
        second = packager.package(self.root, other)
        self.assertEqual(first, second)
        self.assertEqual(self.output.read_bytes(), other.read_bytes())
        self.assertEqual(self.manifest.read_bytes(), other.with_suffix(".gz.json").read_bytes())
        # A gzip header has a fixed timestamp and no original filename.
        header = self.output.read_bytes()[:10]
        self.assertEqual(header[4:8], bytes(4))
        self.assertFalse(header[3] & 0x08)

    def test_portable_namespace_rejects_file_directory_and_parent_case_collisions(self):
        for first, second in (("docs/A", "docs/a/example.md"),
                              ("docs/a/example.md", "docs/A"),
                              ("docs/Guide/one.md", "docs/guide/two.md")):
            with self.subTest(first=first, second=second):
                files, directories = set(), {}
                self.assertTrue(packager.register_portable_path(first, files, directories))
                self.assertFalse(packager.register_portable_path(second, files, directories))
        files, directories = set(), {}
        self.assertTrue(packager.register_portable_path("docs/Guide/one.md", files, directories))
        self.assertTrue(packager.register_portable_path("docs/Guide/two.md", files, directories))

    def test_offline_study_embeds_only_public_fixtures(self):
        accepted = {"eval/study/main.go", "eval/study/attribution.md", *packager.STUDY_FILES}
        self.assertIn("eval/study/testdata/association-input.json", accepted)
        self.assertIn("eval/study/testdata/association-truth.json", accepted)
        self.assertIn("eval/study/testdata/lab-task-plan.json", accepted)
        self.assertIn("eval/study/testdata/lab-task-trace.json", accepted)
        self.assertIn("eval/study/testdata/synthetic-artifacts.json", accepted)
        for name in (
            "docs/sahara-v3-acceptance-matrix.json", "docs/sahara-v3-round4-integration.json",
            "docs/sahara-v3-round5-portability.json", "docs/sahara-v3-round5-gates.json",
            "cmd/sahara-hivm/acceptance.md",
        ):
            self.assertIn(name, packager.REQUIRED_RELEASE_FILES)
            self.assertTrue(packager.reviewed_source(PurePosixPath(name)))
        self.assertFalse(packager.reviewed_source(PurePosixPath("docs/sahara-v3-private-evidence.json")))
        excluded = {
            "eval/study/participants.jsonl", "eval/study/testdata/attribution/notes.json",
            "eval/study/testdata/association-private.json",
            "eval/study/testdata/lab-task-private-trace.json",
            "eval/study/testdata/private/plan.json", "eval/study/extra/debug.go",
            "eval/recovery/field-report.md", "eval/recovery/pins.json", "eval/other/tool.go",
        }
        for name in accepted | excluded:
            self.write(name, "synthetic\n")
        self.git("add", "--", "eval")
        packager.package(self.root, self.output)
        with tarfile.open(self.output) as archive:
            self.assertEqual({n for n in archive.getnames() if n.startswith("eval/")}, accepted)

    def test_offline_acceptance_tools_ship_with_only_fixed_public_inputs(self):
        accepted = set(packager.ACCEPTANCE_FILES)
        self.assertIn("eval/enterprise/takeover_review.go", accepted)
        self.assertIn("eval/enterprise/takeover_review_test.go", accepted)
        excluded = {
            "eval/clientcheck/session.jsonl", "eval/clientcheck/local.directory.json",
            "eval/guestcheck/results/guest.log", "eval/guestcheck/drill.json",
            "eval/capacity/run-01/status.json", "eval/capacity/participant.directory.json",
            "eval/enterprise/unreviewed.go", "eval/enterprise/customer.synthetic.json",
            "eval/enterprise/archive/plan.go", "eval/enterprise/predictions.ndjson",
            "eval/recovery/enterprise_site.json", "eval/recovery/enterprise_debug.py",
            "tests/actual-report.json",
        }
        for name in accepted | excluded:
            self.write(name, "synthetic\n")
        self.git("add", "--", "eval", "tests")
        packager.package(self.root, self.output)
        with tarfile.open(self.output) as archive:
            inventory = {name for name in archive.getnames() if name.startswith(("eval/", "tests/"))}
            self.assertEqual(inventory, accepted)
            self.assertLessEqual({
                "eval/enterprise/admission.go", "eval/enterprise/regression.go", "eval/enterprise/remediation.go",
                "eval/enterprise/receiver_stages.go", "eval/enterprise/verify_shadow.py",
                "eval/capacity/enterprise_tiers.py", "eval/capacity/workflow_fixed_test.go",
                "eval/capacity/workflow_peak_windows_test.go",
            }, inventory)

    def release_sources(self):
        for name in packager.REQUIRED_RELEASE_FILES:
            self.write(name, "synthetic approved fixture\n")
        for name, prefix in packager.WEB_PAGES.items():
            if not prefix:
                self.write(name, "<script>/* inline editor */</script>\n")
                continue
            self.write(name, f'<link rel="stylesheet" href="{prefix}style.css">'
                             f'<script src="{prefix}app.js" defer></script>\n')
            for asset in ("style.css", "app.js"):
                self.write(str(PurePosixPath(name).parent / asset), "/* local */\n")
        self.git("add", "--", ".")

    def test_release_embeds_file_checksums_without_a_thirteenth_asset(self):
        self.release_sources()
        self.write("eval/corpus/v1/private.jsonl", "not a release fixture")
        self.write("eval/agent-lab/results/private.jsonl", "not a release fixture")
        self.write("docs/evidence/operations.json", "not a public guide")
        self.git("add", "--", "eval", "docs")
        packager.package(self.root, self.output, release=True)
        self.assertFalse(self.manifest.exists())
        with tarfile.open(self.output) as archive:
            names = archive.getnames()
            self.assertEqual(len(names), len(set(names)))
            self.assertNotIn("eval/corpus/v1/private.jsonl", names)
            self.assertNotIn("eval/agent-lab/results/private.jsonl", names)
            self.assertNotIn("docs/evidence/operations.json", names)
            for name in ("LEGAL.md", "SECURITY.md", "docs/status-template-v2/editor.html",
                         *packager.SHOWCASE_FILES, "eval/agent-lab/main.go",
                         "docs/datasheet.md", "docs/datasheet.zh-CN.md",
                         *packager.SWARM_EXAMPLES, *packager.SWARM_RESULTS,
                         "docs/enterprise-honeynet-worklist.json",
                         "docs/enterprise-lab/r7-registration.json", "docs/enterprise-lab/regional-rehearsal.ndjson",
                         "docs/enterprise-lab/verify_delivery.py", "docs/enterprise-lab/review-samples.json",
                         "eval/recovery/enterprise_dr.py", "eval/recovery/enterprise_gates.py",
                         *(f"docs/{n}.zh-CN.md" for n in packager.SWARM_GUIDES),
                         "internal/app/wizardweb/install.html", "internal/app/wizardweb/install_browser.py",
                         "docs/wizard-install.zh-CN.md",
                         "docs/directory-review.schema.json", "docs/directory-review.zh-CN.md",
                         "docs/scenarios/editor.html", "docs/scenarios/README.zh-CN.md", "docs/scenarios/test_editor.py",
                         "docs/status-template-v2/schema.json", "docs/setup-wizard.zh-CN.md",
                         "docs/recovery-operations.md", "docs/production-acceptance.md",
                         "docs/handoff-v1/receipt.example.json", "eval/corpus/v1/samples.jsonl",
                         "eval/agent-lab/results/trials.jsonl", "eval/defense-lab/history.json"):
                self.assertIn(name, names)
            expected = b""
            for name in sorted(set(names) - {"SOURCE-SHA256SUMS"}):
                member = archive.extractfile(name)
                digest = hashlib.sha256(member.read()).hexdigest()
                expected += f"{digest}  {name}\n".encode()
            self.assertEqual(archive.extractfile("SOURCE-SHA256SUMS").read(), expected)

    def test_incomplete_offline_documentation_blocks_release(self):
        self.release_sources()
        for name in ("docs/scenarios/editor.html", "docs/scenarios/README.zh-CN.md",
                     "docs/status-template-v2/editor.html", "docs/setup.zh-CN.md",
                     "docs/site-upgrade.zh-CN.md", "docs/offline-updates.zh-CN.md",
                     "docs/status-template-v2/print-queue.example.json", "docs/enterprise-lab/regional-rehearsal.ndjson",
                     "eval/enterprise/admission.go"):
            with self.subTest(name=name):
                self.git("rm", "--cached", "--", name)
                with self.assertRaisesRegex(packager.PackageError, "Missing release documentation"):
                    packager.package(self.root, self.output, release=True)
                self.assertFalse(self.output.exists())
                self.assertFalse(self.manifest.exists())
                self.git("add", "--", name)

    def test_missing_or_out_of_scope_ui_resources_block_release(self):
        self.release_sources()
        for asset in ("internal/control/web/app.js", "internal/access/web/style.css",
                      "internal/app/wizardweb/app.js"):
            with self.subTest(asset=asset):
                self.git("rm", "--cached", "--", asset)
                with self.assertRaisesRegex(packager.PackageError, "scripts or stylesheets"):
                    packager.package(self.root, self.output, release=True)
                self.assertFalse(self.output.exists())
                self.assertFalse(self.manifest.exists())
                self.git("add", "--", asset)
        for page, dependency in (
            ("internal/app/wizardweb/install.html", '<script src="https://example.invalid/new.js"></script>'),
            ("docs/scenarios/editor.html", '<script src="workbench.js"></script>'),
            ("docs/status-template-v2/editor.html", '<script src="offline.js"></script>'),
            ("internal/control/web/index.html", '<script src="/assets/../extra.js"></script>'),
            ("internal/app/wizardweb/index.html", '<link rel="stylesheet" href="https://example.invalid/w.css">'),
        ):
            with self.subTest(page=page):
                original = (self.root / page).read_text(encoding="utf-8")
                self.write(page, original + dependency)
                with self.assertRaisesRegex(packager.PackageError, "self-contained|location"):
                    packager.package(self.root, self.output, release=True)
                self.assertFalse(self.output.exists())
                self.write(page, original)
        self.write("internal/control/web/old.js", "/* stray file */\n")
        self.git("add", "--", "internal")
        with self.assertRaisesRegex(packager.PackageError, "scripts or stylesheets"):
            packager.package(self.root, self.output, release=True)
        self.assertFalse(self.output.exists())

    def test_unreviewed_local_documents_and_runtime_data_cannot_ship(self):
        for name in (
            "docs/status-template-v2/another.example.json", "docs/status-template-v2/editor.old.html",
            "docs/enterprise-lab/regional-private.ndjson", "docs/enterprise-lab/experimental.py",
            "docs/enterprise-lab/local/checks.json", "docs/enterprise-lab/customer-comparison.json",
            "docs/enterprise-honeynet-worklist.local.json",
            "docs/handoff-v1/receipt.json", "docs/scenarios/site.json", "docs/vps-access.md.bak",
            "docs/vps-access.md", "docs/VPS-access.md", "docs/.local/operator.md",
            "docs/agent-pilot/my-report.pdf", "docs/screenshots/staff.png",
            "scripts/artifacts/weekly.py", "deploy/var/state.conf", "internal/data/site.go",
            "deploy/operations.html", "scripts/operations.json", "internal/receipt.json",
            "internal/terminal-health.json", "internal/policy-cache.json", "internal/site.json",
            "internal/enrollment.age", "internal/fleet-node.json", "internal/ssh_host_ed25519_key",
            "internal/sensor/role.lock", "internal/app/testdata/actual.jsonl",
            "scripts/reports/weekly.json", "docs/reports/operators.csv", "scripts/customer.log",
        ):
            with self.subTest(name=name):
                self.assertFalse(packager.reviewed_source(PurePosixPath(name)))
        self.write("docs/status-template-v2/other.example.json", "synthetic local template")
        self.git("add", "--", "docs")
        with self.assertRaisesRegex(packager.PackageError, "Unreviewed release input"):
            packager.package(self.root, self.output)
        self.assertFalse(self.output.exists())

    def test_tracked_sensitive_and_generated_paths_are_rejected(self):
        names = (
            "deploy/.env.backup", "deploy/access.env.old", "internal/state.db-wal",
            "internal/state.db-shm", "deploy/server.key.backup", "deploy/ca.pem.old",
            "deploy/monitor.token", "deploy/siem.token.old", "internal/service-accounts/account-local.json",
            "deploy/site.tar.age", "internal/data/part-0000000000000001.ndjson",
            "docs/scenarios/test.directory.json", "deploy/access.DIRECTORY.JSON.old",
            "deploy/management.oidc.json", "scripts/staff.oidc.json.old",
            "deploy/notifications.mail.json", "scripts/relay.mail.json.bak",
            "docs/scenarios/internal.indicators.json", "scripts/reports.INDICATORS.JSON.old",
            "internal/batch.fleet.json", "scripts/demo.fleet.age", "deploy/integration.handoff.json",
            "deploy/template.status.json", "deploy/private.status.json.old",
            "deploy/centers.sites.json", "internal/status.sites.json.bak",
            "deploy/latest.access.json", "internal/results.self-test.json.old",
            "deploy/sahara-update.history", "deploy/sahara-update.history.old",
            "internal/retained.agent.age", "deploy/archive.agent.age.old",
            "internal/today.pilot.key.old", "deploy/other.pilot.pub", "scripts/mine.pilot.json",
            "internal/weather.pilot.ndjson.old", "internal/ai.ai-journal.age.part",
            "internal/check.baseline.key.old", "deploy/other.baseline.pub", "scripts/mine.baseline.json",
            "internal/private.qkey", "deploy/a.sample", "scripts/a.sample.bak", "internal/quarantine.db-wal",
            "internal/x.quarantine.json", "internal/old.quarantine.html.bak",
            "internal/local.sites-history.json", "deploy/old.sites-history.key.backup",
            "internal/report.case-compare.json", "deploy/a.case-compare.html.old",
            "internal/truth.behavior.json", "scripts/test.behavior.html.save",
            "internal/control/web/site.support.html", "docs/history.support.html.old",
            "internal/change-0032.json", "deploy/change-0100.json.bak",
            "deploy/candidate-00000000000000000012/manifest.json",
            "deploy/release-00000000000000000012/sahara",
            "deploy/asn.mmdb", "deploy/country.MMDB.gz", "scripts/user.subject", "scripts/user.subject.old",
            "deploy/operators.db-journal", "internal/siem-export.db-journal",
            "internal/control-backup-rehearsal.json",
            "deploy/secrets/credentials.json", "scripts/__pycache__/generated.pyc",
        )
        for name in names:
            with self.subTest(name=name):
                self.write(name, "synthetic secret\n")
                self.git("add", "--", name)
                with self.assertRaisesRegex(packager.PackageError, "sensitive or generated"):
                    packager.package(self.root, self.output)
                self.assertFalse(self.output.exists())
                self.assertFalse(self.manifest.exists())
                self.git("rm", "--cached", "--", name)

    def test_missing_tracked_source_fails_before_output_creation(self):
        (self.root / "internal/example.go").unlink()
        with self.assertRaisesRegex(packager.PackageError, "missing"):
            packager.package(self.root, self.output)
        self.assertFalse(self.output.exists())

    def test_source_checksums_use_unambiguous_cross_platform_names(self):
        for name in ("docs/PRN.md", "docs/Aux/README.md", "docs/NUL", "docs/CON",
                     "internal/COM1.go", "scripts/Lpt2.py", "docs/alias./text.md",
                     "docs/alias /text.md", "docs/new\nline.md", "docs/a?b.md", "docs/a\\b.md"):
            with self.subTest(name=name):
                self.assertFalse(packager.portable_name(name))
        for name in packager.REQUIRED_RELEASE_FILES | packager.REVIEWED_MEDIA:
            self.assertTrue(packager.portable_name(name))

    def test_git_symlink_entry_is_rejected_even_without_native_symlink_support(self):
        blob = self.git("hash-object", "README.md").decode().strip()
        self.git("update-index", "--add", "--cacheinfo", f"120000,{blob},deploy/link")
        with self.assertRaisesRegex(packager.PackageError, "linked release source"):
            packager.package(self.root, self.output)
        self.assertFalse(self.output.exists())

    def test_tracked_hardlink_cannot_pull_an_external_file_into_release(self):
        source = Path(self.temporary.name, "outside.txt")
        source.write_text("synthetic external content", encoding="utf-8")
        linked = self.root / "deploy/external.txt"
        try:
            os.link(source, linked)
        except OSError:
            self.skipTest("Hardlinks are unavailable")
        self.git("add", "--", "deploy/external.txt")
        with self.assertRaisesRegex(packager.PackageError, "regular unlinked"):
            packager.package(self.root, self.output)
        self.assertFalse(self.output.exists())

    def test_existing_archive_and_manifest_are_never_overwritten(self):
        self.output.write_bytes(b"original archive")
        with self.assertRaisesRegex(packager.PackageError, "must both be new"):
            packager.package(self.root, self.output)
        self.assertEqual(self.output.read_bytes(), b"original archive")
        self.output.unlink()
        self.manifest.write_bytes(b"original manifest")
        with self.assertRaisesRegex(packager.PackageError, "must both be new"):
            packager.package(self.root, self.output)
        self.assertFalse(self.output.exists())
        self.assertEqual(self.manifest.read_bytes(), b"original manifest")

    def test_write_failure_removes_only_new_partial_output(self):
        with mock.patch.object(tarfile.TarFile, "addfile", side_effect=OSError("test failure")):
            with self.assertRaisesRegex(OSError, "test failure"):
                packager.package(self.root, self.output)
        self.assertFalse(self.output.exists())
        self.assertFalse(self.manifest.exists())
        self.assertTrue((self.root / "README.md").exists())

    def test_repository_metadata_and_required_files_are_mandatory(self):
        self.git("rm", "--cached", "--", "go.sum")
        with self.assertRaisesRegex(packager.PackageError, "Required release source"):
            packager.package(self.root, self.output)
        with self.assertRaises(packager.PackageError):
            packager.package(Path(self.temporary.name), self.output)
        self.assertFalse(self.output.exists())

    def test_release_notice_check_reports_version_mismatch(self):
        inventory = self.write("third_party/README.md", "| example.org/mod | v1.0.0 | [LICENSE](LICENSE) |\n")
        self.write("third_party/LICENSE", "synthetic notice")
        self.assertEqual(notices.check_notices(inventory.parent, "\tdep\texample.org/mod\tv1.0.0\th1:test"), [])
        self.assertEqual(
            notices.check_notices(inventory.parent, "\tdep\texample.org/mod\tv1.1.0\th1:test"),
            ["example.org/mod: expected v1.1.0, inventory has v1.0.0"],
        )

    def test_missing_public_package_reports_path(self):
        self.git("rm", "--cached", "--", "pkg/trialclient/client.go")
        with self.assertRaisesRegex(packager.PackageError, "pkg/trialclient/client.go"):
            packager.package(self.root, self.output)


if __name__ == "__main__":
    unittest.main()
