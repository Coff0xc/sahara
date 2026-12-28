"""Validate the 108-paper index and its fully offline interaction."""
import os
from pathlib import Path
import runpy
import tempfile
import unittest

BUILD = runpy.run_path(str(Path(__file__).with_name("research-index.py")))
DIST = BUILD["ROOT"] / "dist"


class ResearchReaderTests(unittest.TestCase):
    def test_inventory_binding_and_local_citations(self):
        papers, cases = BUILD["collect"]()
        self.assertEqual(len(papers), 108)
        self.assertEqual([sum(i.startswith(g) for i in papers) for g in "ABCD"], [29, 29, 24, 26])
        self.assertFalse(set(papers) & BUILD["EXCLUDED"])
        self.assertEqual(106, len(set(papers) - set(BUILD["LEVEL"])))
        self.assertEqual(len(BUILD["roadmap"]()[1]), 19)
        for _, _, _, names, files in papers.values():
            self.assertTrue(names or files)
            for n in names:
                self.assertTrue(cases[n])
        result = BUILD["render"](DIST / "reader.html")
        self.assertEqual(result.count("<article "), 108)
        self.assertNotIn(str(BUILD["ROOT"]), result)
        self.assertIn("TestAttemptGridMissingFirstNeverPromotesARetry", result)

    def test_reject_unsafe_reference_and_escape_text(self):
        for ref in ("javascript:alert", "file:///C:/", "https://a@b/", "http://example.org", "//remote"):
            with self.assertRaises((OSError, ValueError)):
                BUILD["anchor"]("local", ref, DIST / "out.html")
        self.assertNotIn("<b>", BUILD["paragraph"]("<b>a</b>", DIST / "out.html"))

    @unittest.skipUnless(os.getenv("SAHARA_UI_CHROMIUM"), "set SAHARA_UI_CHROMIUM for offline browser validation")
    def test_offline_reader(self):
        from playwright.sync_api import sync_playwright

        with tempfile.TemporaryDirectory() as temp, sync_playwright() as runner:
            path = Path(temp) / "reader.html"
            path.write_bytes(BUILD["render"](DIST / "reader.html").encode("utf-8"))
            browser = runner.chromium.launch(executable_path=os.environ["SAHARA_UI_CHROMIUM"],
                                             args=["--disable-background-networking"])
            try:
                context = browser.new_context(offline=True, service_workers="block")
                page = context.new_page()
                page.set_default_timeout(5000)
                issues, requests = [], []
                page.on("pageerror", lambda message: issues.append(str(message)))
                page.on("console", lambda message: issues.append(message.text) if message.type == "error" else None)
                page.on("request", lambda r: requests.append(r.url))
                page.goto(path.as_uri())
                rows = page.locator(".row:visible")
                self.assertEqual(rows.count(), 108)
                self.assertTrue(page.locator("#p-A1").is_visible())
                self.assertEqual(page.locator("#count").inner_text(), "108 / 108 篇")
                for group, n in zip("ABCD", (29, 29, 24, 26), strict=True):
                    page.locator("#group").select_option(group)
                    self.assertEqual(rows.count(), n)
                page.locator("#clear").click()
                for level, n in (("相关正文",106), ("摘要",2)):
                    page.locator("#level").select_option(label=level)
                    self.assertEqual(rows.count(), n)
                page.locator("#clear").click()
                page.locator("#task").select_option("P1-03")
                self.assertEqual(rows.count(), 6)
                page.locator("#clear").click()
                page.locator("#q").fill("C3")
                self.assertEqual(rows.count(), 1)
                self.assertIn("42.7%", page.locator("#p-C3").inner_text())
                page.locator("#q").fill("TestAttemptGridPolicyAndForbiddenEffects")
                self.assertEqual(rows.count(), 2)
                page.locator("#q").fill("NoSuchTestInAnyPaper")
                self.assertTrue(page.locator("#empty").is_visible())
                self.assertTrue(page.locator("#next").is_disabled())
                page.locator("#clear").click()
                page.locator('[data-paper="D29"]').click()
                self.assertTrue(page.locator("#next").is_disabled())
                page.locator("#prev").click()
                self.assertTrue(page.locator("#p-D27").is_visible())
                self.assertIn("35,516", page.locator("#p-D27").inner_text())
                page.locator('[data-paper="C3"]').click()
                for width in (1440,390):
                    page.set_viewport_size({"width":width, "height":940})
                    page.evaluate("window.scrollTo(0,0)")
                    self.assertLessEqual(page.locator("html").evaluate("(e)=>e.scrollWidth"),width)
                    capture = os.getenv("SAHARA_RESEARCH_CAPTURE_DIR")
                    if capture:
                        page.screenshot(path=str(Path(capture) / f"review-{width}.png"))
                self.assertEqual(issues,[])
                self.assertEqual(requests,[path.as_uri()])
            finally:
                browser.close()


if __name__ == "__main__":
    unittest.main()
