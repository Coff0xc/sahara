"""Exercise the exported handbook, including the offline fallback."""
import os
from pathlib import Path
import re
import runpy
import tempfile
import unittest
from unittest.mock import patch

BUILD = runpy.run_path(str(Path(__file__).with_name("build-preview.py")))
GUIDE = BUILD["MANUAL"]
ROOT = BUILD["CAPTURE"]["ROOT"]
META = {"version": "2.14.0-dev", "preview": 2, "control_schema": 23, "source_sha256": "a" * 64}


class ReaderTests(unittest.TestCase):
    def miniature(self):
        return {
            GUIDE["HOME"]: b"# Local\n[login](docs/login.md) [details](docs/manual.md#tips)\n",
            "docs/login.md": b"# Offline\n[repo](../internal/app/cli.go)\n"
                             b"```sh\n[keep](../internal/source.go)\n```\n"
                             b"![x](https://example.invalid/test.png) <b>inert</b>\n",
            "docs/manual.md": b"# Tips\n[external](https://example.invalid)\n\n|a|b|\n|--:|:-:|\n|1|2|\n",
            "docs/private.example.json": b'{"marker":"</article>"}',
        }

    def test_no_embeds_external_anchors_or_live_source_paths(self):
        sample = self.miniature()
        html = GUIDE["render"](sample, "windows/amd64", META)
        self.assertEqual(html, GUIDE["render"](dict(reversed(self.miniature().items())), "windows/amd64", META))
        self.assertNotIn(b"<img", html)
        self.assertNotIn(b"<b>inert", html)
        self.assertNotIn(b" style=", html)
        self.assertNotRegex(html, rb'<a[^>]* href="[^#]')
        self.assertNotIn(b"../internal/app/cli.go", sample["docs/login.md"])
        self.assertIn(b"[keep](../internal/source.go)", sample["docs/login.md"])
        self.assertIn(b"&lt;/article&gt;", html)
        self.assertIn(b"default-src 'none'", html)
        self.assertEqual(4, html.count(b"<article "))
        self.assertEqual(1, html.count(b"<script>"))
        if GUIDE["MarkdownIt"]:
            self.assertIn(b"<table>", html)
            self.assertIn(b'<a href="#guide-', html)
        with patch.dict(GUIDE["render"].__globals__, {"MarkdownIt": None}):
            simple = GUIDE["render"](self.miniature(), "linux/arm64", META)
            self.assertIn(b"<pre><code># Local", simple)
            self.assertNotIn(b"<table>", simple)
            self.assertNotIn(b"<img", simple)

    def test_missing_user_guide_is_a_build_failure(self):
        for name in ("docs/manual.md", GUIDE["HOME"]):
            data = self.miniature()
            del data[name]
            with self.assertRaises(ValueError):
                GUIDE["render"](data, "linux/amd64", META)
        for dest in ("//example.invalid/x", "file:///login.md", "C:/", "../../x", "data:text/plain,x"):
            self.assertIsNone(GUIDE["destination"](dest, GUIDE["HOME"], set(self.miniature())))

    def test_mutable_worklist_is_a_source_reference_in_the_preview(self):
        link = "[工作清单](enterprise-honeynet-worklist.json)"
        docs = {"docs/enterprise-honeynet-upgrade.zh-CN.md"}
        self.assertEqual("工作清单（源码参考）", GUIDE["portable_markdown"](
            "docs/enterprise-honeynet-upgrade.zh-CN.md", link, docs))
        docs.add("docs/enterprise-honeynet-worklist.json")
        self.assertEqual(link, GUIDE["portable_markdown"](
            "docs/enterprise-honeynet-upgrade.zh-CN.md", link, docs))

    def test_shipped_editor_link_stays_in_markdown_but_reader_remains_inert(self):
        files = self.miniature()
        files["docs/scenarios/README.zh-CN.md"] = b"# Editor\n[Open the editor](editor.html)\n"
        files["docs/scenarios/editor.html"] = b"<script>editor-only-code</script>"
        html = GUIDE["render"](files, "windows/amd64", META)
        self.assertIn(b"[Open the editor](editor.html)", files["docs/scenarios/README.zh-CN.md"])
        self.assertNotIn(b"editor-only-code", html)
        self.assertNotRegex(html, rb'<a[^>]* href="[^#]')

    def test_complete_local_kit(self):
        files = {}
        for path in (ROOT / "docs").rglob("*"):
            name = path.relative_to(ROOT).as_posix()
            if (BUILD["CAPTURE"]["allowed"](name) and path.is_file()
                    and "/production-readiness-research/" not in name):
                files[name] = path.read_bytes()
        files[GUIDE["HOME"]] = BUILD["getting_started"]("windows/amd64", META)
        self.assertIn(b".\\sahara.exe local --sample", files[GUIDE["HOME"]])
        linux = BUILD["getting_started"]("linux/arm64", META)
        self.assertNotIn(b".exe", linux)
        self.assertIn(b"./sahara site-upgrade --site OLD", linux)
        data = GUIDE["render"](files, "windows/amd64", META)
        self.assertGreater(data.count(b"<article "), 95)
        ids = re.findall(rb'<article id="([^"]+)"', data)
        self.assertEqual(len(set(ids)), len(ids))
        self.assertEqual(set(ids), set(re.findall(rb'href="#([^"]+)"', data)))
        self.assertNotRegex(data, rb'<a[^>]+href="[^#]')
        self.assertNotIn(b" style=", data)
        self.assertNotIn(b"<img", data)
        self.assertIn(b"site-upgrade.zh-CN.md", data)
        self.assertIn(b"docs/status-template-v2/print-queue.example.json", data)
        for name in BUILD["CAPTURE"]["SOURCE"]["SWARM_GUIDES"]:
            self.assertIn(f'data-path="docs/{name}.zh-CN.md"'.encode(), data)
        if os.getenv("SAHARA_UI_CHROMIUM"):
            self.browser(data)

    def browser(self, data):
        from playwright.sync_api import sync_playwright
        errors, requests = [], []
        with tempfile.TemporaryDirectory() as temp, sync_playwright() as api:
            path = Path(temp) / "START-HERE.html"
            path.write_bytes(data)
            browser = api.chromium.launch(executable_path=os.environ["SAHARA_UI_CHROMIUM"])
            try:
                for size in (320, 390, 1440):
                    page = browser.new_page(viewport={"width": size, "height": 860}, offline=True)
                    page.on("pageerror", lambda e: errors.append(str(e)))
                    page.on("console", lambda m: errors.append(m.text) if m.type == "error" else None)
                    page.on("request", lambda req: requests.append(req.url))
                    page.goto(path.as_uri())
                    self.assertEqual(1, page.locator("article:visible").count())
                    self.assertEqual(size, page.evaluate("document.documentElement.scrollWidth"))
                    if size < 760:
                        page.locator("#toggle").click()
                    query = page.locator("#query")
                    query.fill("unfindable-guide-example")
                    self.assertEqual(0, page.locator("nav a:visible").count())
                    query.fill("site-upgrade.zh-CN.md")
                    query.press("Enter")
                    page.locator("article.reading[data-path='docs/site-upgrade.zh-CN.md']").wait_for()
                    self.assertEqual(size, page.evaluate("document.documentElement.scrollWidth"))
                    page.locator(".brand").click()
                    page.locator("#start.reading").wait_for()
                    if GUIDE["MarkdownIt"]:
                        page.locator("#start a").filter(has_text="事件检索").first.click()
                        page.locator("article.reading[data-path='docs/event-search.zh-CN.md']").wait_for()
                        page.go_back()
                        page.locator("#start.reading").wait_for()
                    self.assertEqual(page.evaluate("localStorage.length + sessionStorage.length"), 0)
                    page.close()
            finally:
                browser.close()
            self.assertEqual([], errors)
            self.assertTrue(requests)
            self.assertTrue(all(url == path.as_uri() for url in requests))


if __name__ == "__main__":
    unittest.main()
