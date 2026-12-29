"""Offline, synthetic fixtures for the guide checker, plus the real round-two inventory."""
from contextlib import redirect_stderr, redirect_stdout
from io import StringIO
import json
from pathlib import Path
import runpy
import stat
from types import SimpleNamespace
import tempfile
import unittest
from unittest.mock import patch


CHECK = runpy.run_path(str(Path(__file__).with_name("check_guides.py")))
Guides = CHECK["Guides"]
ROUND2, ROADMAP, AUDIT = (CHECK[key] for key in ("ROUND2", "ROADMAP", "AUDIT"))


class LinkTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        (self.root / "docs").mkdir()
        (self.root / "docs/图 (1).png").write_bytes(b"fixture")
        (self.root / "docs/one.md").write_text("# 安装（本机）\n## Setup, test\n## Setup, test\n", encoding="utf-8")
        (self.root / "main.go").write_text("first\nsecond\n", encoding="utf-8")

    def document(self, body):
        (self.root / "README.md").write_text(body, encoding="utf-8")
        check = Guides(self.root)
        check.document("README.md")
        return check

    def test_images_titles_fragments_and_examples(self):
        body = """# Local test
[`local`](#local-test) [folder](docs/) [one](docs/one.md#安装本机)
[![picture](<docs/图 (1).png> "preview")](docs/one.md#setup-test-1)
[other](docs/%E5%9B%BE%20(1).png) [code](./main.go#L1-L2)
[guide]: docs/one.md?raw=true#setup-test "Title"
[site](https://invalid.example/abc) [email](mailto:nobody@example.invalid)
`[unused](not-there)` \\[escaped](missing)
  ~~~text
[unused](missing)
  ~~~
````md
```
[unused](missing)
````
"""
        check = self.document(body)
        self.assertEqual([], check.issues)
        self.assertEqual(8, check.counts["local_links"])
        self.assertEqual(2, check.counts["external_skipped"])

    def test_standalone_anchors_are_case_sensitive_and_do_not_change_slugs(self):
        body = """<a id="Start"></a>
  <a name='next-step'></a>
<a id="title"></a>
# Title
[one](#Start) [two](#next-step) [three](#title)
"""
        self.assertEqual([], self.document(body).issues)
        for fragment in ("start", "title-1"):
            self.assertEqual(1, len(self.document(body + f"[bad](#{fragment})").issues))
        for example in ('`<a id="fake"></a>`', '    <a id="fake"></a>', '<a id="fake">',
                        '~~~html\n<a id="fake"></a>\n~~~', '<!--\n<a id="fake"></a>\n-->'):
            with self.subTest(example=example):
                self.assertEqual(1, len(self.document(example + "\n[bad](#fake)").issues))

    def test_missing_and_unsafe_destinations(self):
        for target in ("", "<>", "#", "#nowhere", "?q=test", "docs/MISSING.md", "Docs/one.md",
                       "main.go/", "main.go#L0", "main.go#L3", "main.go#L2-L1", "docs/one.md#unknown",
                       "docs/../../outside", "%2e%2e/outside", "/outside", "//host/share", "%2Foutside",
                       "C:/outside.log", "file:///local", "docs%5Coutside", "x%00", "docs/%FF", "docs/%A"):
            with self.subTest(target=target):
                check = self.document(f"heading\n[bad]({target})")
                self.assertEqual(1, len(check.issues))
                self.assertIn("README.md:2:", check.issues[0])
        check = self.document("[![bad](broken.png)](missing)\n[other]: missing.md\n[a](<broken)")
        self.assertEqual(4, len(check.issues))

    def test_exact_historical_exception_never_accessed(self):
        name, url = CHECK["HISTORICAL"]
        check = Guides(self.root)
        check.link(name, f"<{url}>")
        self.assertEqual(1, check.counts["historical_outputs_skipped"])
        for doc, target in [("README.md", url), (name, url + ".old")]:
            with self.assertRaises(ValueError):
                check.link(doc, target)

    def test_reject_links_and_reparse_points_before_descent(self):
        for info in (SimpleNamespace(st_mode=stat.S_IFLNK),
                     SimpleNamespace(st_mode=stat.S_IFDIR, st_file_attributes=0x400)):
            original = Path.lstat

            def fake(path):
                if path == self.root / "docs":
                    return info
                return original(path)

            with patch.object(Path, "lstat", fake):
                with self.assertRaisesRegex(ValueError, "reparse"):
                    Guides(self.root).local("docs/../main.go")


class InventoryTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        for directory in ("docs/production-readiness-research", "eval/study", "eval/guestcheck"):
            (self.root / directory).mkdir(parents=True)
        for n in range(1, 66):
            (self.root / f"internal/pkg{n}").mkdir(parents=True)
        (self.root / "internal/app").mkdir()
        self.write("internal/app/run.go", 'func Run() {\n\tcase "help":\n\tcase "_site-role":\n\t\tcase "nested":\n}\n')
        self.write("internal/app/help_topics.go", 'var publicTopics = []helpTopic{\n'
                   '\t{"help", "安装", "Install", "cli.md", "帮助", "Help"},\n}\n')
        self.write("docs/cli.md", "## 命令概览\n### 安装\n| `help` | [帮助](cli.md) |\n## 结束\n")
        audit = "| 模块 | role |\n|---|---|\n| `app` | x |\n" + "".join(f"| `pkg{i}` | x |\n" for i in range(1, 51))
        roadmap = "".join(f"| {key} topic | sample |\n" for key in sorted(CHECK["EXPECTED"]))
        round2 = "基线的 51 个 `internal` 一级目录。当前快照有 66 个。下表补充新增的 15 个。\n"
        round2 += "| 新增目录 | roles |\n| --- | --- |\n| " + "、".join(f"`pkg{i}`" for i in range(51, 66)) + " | y |\n\n"
        round2 += roadmap + "\n`TestExample` [guide](../ok.md)\n~~~\n| P9-01 x | y |\n`TestFake`\n~~~\n"
        self.write(ROADMAP, roadmap)
        self.write(AUDIT, audit)
        self.write(ROUND2, round2)
        self.write("docs/ok.md", "# Available")
        self.write("internal/pkg1/demo_test.go", "package test\nfunc TestExample(t *testing.T) {}\n")

    def write(self, name, body):
        (self.root / name).write_text(body, encoding="utf-8")

    def test_preview_has_no_readme_assets_and_reports_missing_support(self):
        out = StringIO()
        with redirect_stdout(out):
            self.assertEqual(0, CHECK["main"](["--root", str(self.root), "--round2"]))
        summary = json.loads(out.getvalue())
        self.assertEqual("round2", summary["scope"])
        self.assertEqual(19, summary["roadmap_ids"])
        self.assertEqual(66, summary["internal_directories"])
        self.write(AUDIT, (self.root / AUDIT).read_text(encoding="utf-8") + "\n[missing](no.md)\n")
        err = StringIO()
        with redirect_stderr(err):
            self.assertEqual(1, CHECK["main"](["--root", str(self.root), "--round2"]))
        self.assertIn("no.md", err.getvalue())

    def test_full_checkout_covers_nested_guides(self):
        self.write("README.md", "[missing](bad.md)")
        self.write("README_ZH.md", "[missing](bad.md)")
        self.write("eval/study/test.md", "[missing](bad.md)")
        (self.root / "eval/guestcheck/sub").mkdir()
        self.write("eval/guestcheck/sub/test.md", "[missing](bad.md)")
        self.assertEqual("round2", Guides(self.root).check(True)["scope"])
        with self.assertRaises(ValueError) as failure:
            Guides(self.root).check(False)
        self.assertEqual(4, str(failure.exception).count("bad.md"))

    def test_bad_inventories_fail_without_changing_counts(self):
        for name, before, after, reason in (
            (ROADMAP, "P0-01", "P2-06", "roadmap"),
            (ROUND2, "P2-06", "P2-07", "roadmap"),
            (ROUND2, "`pkg52`", "`pkg1`", "repeated"),
            (AUDIT, "`pkg1`", "`app`", "distinct"),
            (ROUND2, "`pkg51`", "`unknown`", "directory mismatch"),
            (ROUND2, "66 个", "65 个", "baseline"),
            (ROUND2, "`TestExample`", "`TestAbsent`", "missing Go test"),
        ):
            with self.subTest(before=before, after=after):
                old = (self.root / name).read_text(encoding="utf-8")
                self.write(name, old.replace(before, after))
                with self.assertRaisesRegex(ValueError, reason):
                    Guides(self.root).check(True)
                self.write(name, old)

    def test_public_commands_match_the_guide_and_offline_index(self):
        self.assertEqual(1, Guides(self.root).check(True)["public_commands"])
        for file, before, after in (
            ("internal/app/run.go", 'case "help"', 'case "extra"'),
            ("internal/app/help_topics.go", '"帮助"', '"显示帮助"'),
            ("docs/cli.md", "(cli.md)", "(ok.md)"),
            ("docs/cli.md", "### 安装", "### 运行"),
            ("docs/cli.md", "`help`", "`nested`"),
        ):
            with self.subTest(file=file, after=after):
                old = (self.root / file).read_text(encoding="utf-8")
                self.write(file, old.replace(before, after))
                with self.assertRaisesRegex(ValueError, "command index"):
                    Guides(self.root).check(True)
                self.write(file, old)

    def test_commented_test_and_uncompiled_files_are_not_definitions(self):
        fake = "func TestExample(t *testing.T) {}"
        self.write("internal/pkg1/demo_test.go", f"package test\n/*\n{fake}\n*/\nvar example = `\n{fake}\n`")
        self.write("internal/pkg1/demo.go", fake)
        with self.assertRaisesRegex(ValueError, "missing Go test TestExample"):
            Guides(self.root).check(True)

    def test_current_round2_references(self):
        result = Guides(CHECK["ROOT"]).check(True)
        self.assertGreater(result["referenced_go_tests"], 0)
        self.assertGreater(result["local_links"], 0)


if __name__ == "__main__":
    unittest.main()
