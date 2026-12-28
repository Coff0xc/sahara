"""Offline inventory and evidence checks for the local capability reader."""
from collections import Counter
from pathlib import Path
import os
import re
import runpy
import tempfile
from types import SimpleNamespace
import unittest

CAP = runpy.run_path(str(Path(__file__).with_name("capability_review.py")))
OUT = CAP["ROOT"] / "dist" / "capabilities-test.html"


class CapabilityReviewTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.rows, cls.cases, cls.tasks, cls.refs = CAP["catalogue"]()
        cls.bare = CAP["render"](OUT)
        cls.docs = {doc: (CAP["DOCS"] / f"coverage-{doc}.zh-CN.md").read_text(encoding="utf-8")
                    for _, doc, _ in CAP["SECTIONS"].values()}

    def test_sections_scope_and_links(self):
        rows = self.rows
        self.assertEqual(85, len({r.key for r in rows}))
        self.assertEqual([12, 8, 7, 12, 12, 12, 11, 11],
                         [sum(r.section == n for r in rows) for n in range(1, 9)])
        self.assertEqual(set(self.tasks), {t for row in rows for t in row.tasks})
        self.assertTrue(all(self.refs.values()))
        self.assertTrue(all(r.cases or r.state == "尚未实现" for r in rows))
        self.assertTrue(all(r.state in CAP["STATES"] for r in rows))
        self.assertGreaterEqual(len({t for row in rows for t in row.cases}), 190)
        page = self.bare.decode()
        self.assertNotIn(str(CAP["ROOT"]), page)
        self.assertNotIn("%%script%%", page)
        self.assertNotIn("%%style%%", page)
        self.assertNotIn("四组均通过", page)
        self.assertNotIn("https://", page)
        self.assertIn("未读取任何运行结果", page)
        self.assertEqual(85, page.count('<article id='))
        for key, count in Counter(r.state for r in rows).items():
            self.assertIn(f"{key}</span><strong>{count}</strong>", page)

    def test_bad_sources_cannot_publish(self):
        for old, new in [
            ("## 1 蜜罐核心能力", "## 2 蜜罐核心能力"),
            ("| HTTP/HTTPS 蜜罐 |", "| 另一种服务 |"),
            ("| 判定 |", "| 判定 | 多余 |"),
            ("| 现有能力 |", "|"),
            ("| 功能 |", "|<script>|"),
        ]:
            docs = dict(self.docs)
            self.assertIn(old, docs["protocols"])
            docs["protocols"] = docs["protocols"].replace(old, new, 1)
            with self.assertRaises(ValueError):
                CAP["parse_docs"](docs, self.cases, self.tasks)
        for match, replacement in (
            (r"`Test[A-Za-z_0-9]+`", "`TestUnboundCapabilityReference`"),
            (r"\]\([^)]+\)", "](https://example.invalid/ignored)"),
            (r"\]\([^)]+\)", "](../)"),
            (r"P[0-2]-[0-9][0-9]", "P9-99"),
        ):
            docs = dict(self.docs)
            pos = docs["protocols"].index("| HTTP/HTTPS")
            body = docs["protocols"][pos:]
            amended = re.sub(match, replacement, body, count=1)
            self.assertNotEqual(body, amended)
            docs["protocols"] = docs["protocols"][:pos] + amended
            with self.assertRaises(ValueError):
                CAP["parse_docs"](docs, self.cases, self.tasks)

    def test_distinguish_recorded_skips_and_absences(self):
        k = ("internal/app", "TestSomething")
        state = lambda x: SimpleNamespace(state=x)
        fake = {"internal/app": SimpleNamespace(tests={"TestSomething": state("pass"),
                "TestSomething/one": state("pass"), "TestSomething/two": state("skip")})}
        self.assertEqual(CAP["windows_results"](fake), {k: "skip"})
        for source, keys, expected in [
            ((), [k], "source"), (({},), [k], "absent"), (({k:"pass"},), [], "absent"),
            (({k:"pass"}, {}), [k], "absent"), (({k:"skip"}, {}), [k], "skip"),
            (({k:"pass"}, {k:"pass"}), [k], "pass"),
        ]:
            self.assertEqual(expected, CAP["rollup"](source, keys))
        self.assertEqual({k: "pass"}, CAP["linux_results"]({"app": ("Something",)}, ["TestSomething"]))
        for names in ([], ["TestSomething", "TestSomething"], ["TestSomethingElse"]):
            with self.assertRaises(ValueError):
                CAP["linux_results"]({"app": ("Something",)}, names)
        with self.assertRaises(ValueError):
            CAP["render"](OUT, ({"unverified": "pass"},), "0"*64)
        with self.assertRaises(ValueError):
            CAP["render"](OUT, ({}, {}, {}, {}), None)

    def test_reject_untrusted_paper_link(self):
        with tempfile.TemporaryDirectory() as name:
            path = Path(name)
            (path / "papers.html").write_bytes(b"<html>not the verified reader</html>")
            with self.assertRaises(ValueError):
                CAP["render"](path / "review.html", papers=path / "papers.html")

    @unittest.skipUnless(os.getenv("SAHARA_UI_CHROMIUM"), "set SAHARA_UI_CHROMIUM for browser validation")
    def test_offline_filters_and_layout(self):
        from playwright.sync_api import sync_playwright

        with tempfile.TemporaryDirectory() as temp, sync_playwright() as runner:
            path = Path(temp) / "review.html"
            path.write_bytes(self.bare)
            browser = runner.chromium.launch(executable_path=os.environ["SAHARA_UI_CHROMIUM"],
                                             args=["--disable-background-networking"])
            try:
                ctx = browser.new_context(offline=True, service_workers="block")
                page = ctx.new_page()
                errors = []
                page.on("pageerror", lambda e: errors.append(str(e)))
                page.on("console", lambda m: errors.append(m.type) if m.type == "error" else None)
                page.on("request", lambda req: errors.append("remote request") if not req.url.startswith("file:") else None)
                page.goto(path.as_uri())
                self.assertIn("85 / 85", page.locator("#total").inner_text())
                self.assertTrue(page.locator("#records").is_disabled())
                for width in (320, 390, 1440):
                    page.set_viewport_size({"width": width, "height": 850})
                    page.locator("#reset").click()
                    page.locator("#toggle").click()
                    self.assertEqual(85, page.locator("details[open]").count())
                    self.assertTrue(page.evaluate("document.documentElement.scrollWidth <= innerWidth"))
                    page.locator("#toggle").click()
                    page.locator("#query").fill("redis")
                    self.assertTrue(page.locator("#f1-04").is_visible())
                    page.locator("#section").select_option("2")
                    self.assertTrue(page.locator("#f1-04").is_hidden())
                    page.locator("#query").fill("absent-case-001")
                    self.assertTrue(page.locator("#empty").is_visible())
                    page.locator("#reset").click()
                    page.locator("#task").select_option("P0-01")
                    self.assertEqual(sum("P0-01" in row.tasks for row in self.rows),
                                     page.locator("article:visible").count())
                    page.locator("#reset").click()
                    page.locator('[data-filter="3"]').click()
                    self.assertEqual(sum(r.state == "尚未实现" for r in self.rows), page.locator("article:visible").count())
                page.goto(path.as_uri() + "#f1-01")
                page.locator("#f1-01 details[open]").wait_for()
                self.assertFalse(errors)
            finally:
                browser.close()
