"""Offline safety and replay tests for the separate guide supplement."""

import importlib.util
import os
import tempfile
import unittest
from pathlib import Path
from unittest import mock

spec = importlib.util.spec_from_file_location(
    "guidepack", Path(__file__).with_name("enterprise_guide_pack.py")
)
pack = importlib.util.module_from_spec(spec)
spec.loader.exec_module(pack)


class GuidePackTest(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name)
        self.input = self.root / "capture"
        self.stage = self.root / "new-supplement"

    def fixture(self):
        # Exercise the actual full checker, including its module, test and
        # dispatcher inventories, in a tiny synthetic capture.
        root = self.input / "source"
        root.mkdir(parents=True)
        old = ["app"] + [f"m{i}" for i in range(50)]
        codes = "\n".join(f"| {key} | example |" for key in sorted(pack.GUIDES["EXPECTED"]))
        files = {
            "README.md": "[public](deploy/node-egress.md) [withheld](docs/evidence/never.json)",
            "README_ZH.md": "[not distributed](outputs/raw.json)",
            "eval/study/README.md": "fixture",
            "eval/guestcheck/README.md": "fixture",
            "docs/cli.md": "## 命令概览\n### test\n| `demo` | [Example](cli.md) |\n## End",
            pack.GUIDES["ROADMAP"]: codes,
            pack.GUIDES["AUDIT"]: "| 模块 |\n" + "\n".join(f"| `{name}` |" for name in old),
            pack.GUIDES["ROUND2"]: codes
            + "\n基线 51 个 `internal` 一级目录，当前 52 个，新增 1 个\n"
            "TestExample\n| 新增目录 |\n| `addition` |",
            "internal/app/run.go": 'func Run() {\n\tcase "demo"\n}\n',
            "internal/app/help_topics.go": "var publicTopics = []helpTopic{\n"
            '{"demo","test","usage","cli.md","Example","note"},\n}\n',
            "internal/app/demo_test.go": "func TestExample(t *testing.T) {}\n",
        }
        for name in [*old[1:], "addition"]:
            files[f"internal/{name}/empty.go"] = "package fixture\n"
        for name, text in files.items():
            pack.write_new(root, name, text.encode())
        sums = pack.PREVIEW["manifest"](root, tuple(sorted(files)))
        pin = pack.sha(sums)
        pack.write_new(self.input, "SOURCE-SHA256SUMS", sums)
        pack.write_new(
            self.input,
            "capture.json",
            pack.canonical({"files": len(files), "base_commit": "a" * 40, "source_sha256": pin}),
        )
        return pin

    def test_replay_only_explicit_missing_files(self):
        pin = self.fixture()
        name = "deploy/node-egress.md"
        data = b"# Synthetic guide\n"
        checkout = self.root / "repository"
        checkout.mkdir()
        pack.write_new(checkout, name, data)
        pack.write_new(checkout, "docs/evidence/never.json", b"excluded")
        with (
            mock.patch.object(pack, "ROOT", checkout),
            mock.patch.dict(pack.TRACKED, {name: pack.sha(data)}),
            mock.patch.object(pack, "tracked", return_value={name}),
        ):
            built = pack.stage_pack(self.input, self.stage, pin)
            self.assertFalse(built["guides_pass"])
            self.assertEqual(
                (built["initial_links_missing"], built["remaining_links_missing"]), (3, 2)
            )
            self.assertEqual(list(built["files"]), [name])
            self.assertFalse((self.input / "source" / name).exists())
            self.assertFalse((self.stage / "files/docs/evidence/never.json").exists())
            self.assertEqual(pack.inventory(self.stage), ["files/" + name, "manifest.json"])
            self.assertEqual(
                pack.stage_pack(self.input, self.stage, pin, verify_pin=built["pack_sha256"]), built
            )
            with self.assertRaises(ValueError):
                pack.stage_pack(self.input, self.stage, pin)
            with self.assertRaises(ValueError):
                pack.stage_pack(self.input, self.stage, pin, verify_pin="0" * 64)
            (self.stage / "files" / name).write_bytes(b"changed")
            with self.assertRaises(ValueError):
                pack.stage_pack(self.input, self.stage, pin, verify_pin=built["pack_sha256"])

    def test_untrusted_capture(self):
        pin = self.fixture()
        with self.assertRaises(ValueError):
            pack.stage_pack(self.input, self.input / "extra", pin)
        with self.assertRaises(ValueError):
            pack.stage_pack(self.input, self.stage, "f" * 64)
        (self.input / "source/README.md").write_bytes(b"different")
        with self.assertRaises(ValueError):
            pack.stage_pack(self.input, self.stage, pin)
        self.assertFalse(self.stage.exists())

    def test_not_a_general_copy_tool(self):
        for name in (
            "docs/evidence/raw.json",
            "docs/evidence/README.md/../raw",
            "docs/enterprise-lab/unreviewed.json",
            "deploy/service.key",
            "scripts/run.py",
            "outputs/synthetic.json",
            ".gitleaks.toml",
            "CHANGELOG.md",
        ):
            with self.subTest(name=name), self.assertRaises(ValueError):
                pack.material(self.root, name, None, set(pack.TRACKED))
        for raw in (
            "../../outside",
            "..%2F..%2Foutside",
            "/root",
            "anything/../guide",
            r"..\file",
            "C:/outside",
            "file:///private",
            "//share/file",
            "bad%00name",
        ):
            with self.subTest(raw=raw), self.assertRaises(ValueError):
                pack.local_target("docs/guide.md", raw)
        self.assertEqual(
            pack.local_target("docs/guide.md", "../deploy/node-egress.md#section"),
            "deploy/node-egress.md",
        )
        self.assertEqual(pack.local_target("README.md", ".gitleaks.toml"), ".gitleaks.toml")

    def test_review_and_structure(self):
        name = "docs/evidence/README.md"
        pack.write_new(self.root, name, b"changed")
        for tracked in (set(), {name}):
            with self.assertRaises(ValueError):
                pack.material(self.root, name, None, tracked)
        report = next(iter(pack.REPORTS))
        pack.write_new(self.root, report, b'{"field_authorized":true}')
        with self.assertRaises(ValueError):
            pack.material(self.root, report, None, set())
        with self.assertRaises(ValueError):
            pack.read_json(b'{"id":"1","id":"2"}')
        with self.assertRaises(FileExistsError):
            pack.write_new(self.root, name, b"must not overwrite")
        self.assertEqual(pack.read(self.root, name), b"changed")

    def test_worklist_pin_and_privacy(self):
        payload = {
            "format": "sahara-enterprise-worklist-v1",
            "plan": "docs/enterprise-honeynet-upgrade.zh-CN.md",
            "tasks": [{"id": f"E{i:02}", "assignee": "Codex"} for i in range(1, 49)],
        }
        data = pack.canonical(payload)
        pack.check_worklist(data, pack.sha(data))
        with self.assertRaises(ValueError):
            pack.check_worklist(data, "0" * 64)
        for edits in (
            {"reviewer": "person"},
            {"note": "token value"},
            {"note": "lab@example.invalid"},
            {"id": "E49"},
        ):
            obj = {**payload, "tasks": [{**payload["tasks"][0], **edits}, *payload["tasks"][1:]]}
            raw = pack.canonical(obj)
            with self.assertRaises(ValueError):
                pack.check_worklist(raw, pack.sha(raw))

    def test_hardlink(self):
        origin = self.root / "original.md"
        origin.write_bytes(b"test")
        os.link(origin, self.root / "alias.md")
        with self.assertRaises(pack.SOURCE["PackageError"]):
            pack.read(self.root, "alias.md")

    def test_linked_parent(self):
        real = self.root / "directory"
        real.mkdir()
        alias = self.root / "linked"
        try:
            alias.symlink_to(real, target_is_directory=True)
        except OSError as e:
            self.skipTest("symlink privilege unavailable: " + str(e))
        with self.assertRaises(ValueError):
            pack.directory(alias)
        with self.assertRaises(ValueError):
            pack.write_new(self.root, "linked/unexpected/guide.md", b"denied")
        self.assertEqual(list(real.iterdir()), [])


if __name__ == "__main__":
    unittest.main()
