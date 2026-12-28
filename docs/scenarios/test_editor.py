"""Offline Chrome + approved local Sahara binary. Only synthetic inputs in a new scratch directory."""

from __future__ import annotations

import base64
import hashlib
import json
import os
import re
import subprocess
import tempfile
from pathlib import Path

from playwright.sync_api import expect, sync_playwright


HERE = Path(__file__).resolve().parent
HTML = HERE / "editor.html"
URL = HTML.as_uri()


def require(condition: bool, message: str) -> None:
    if not condition:
        raise AssertionError(message)


def fixture(label: str) -> bytes:
    return (HERE / ("enterprise-" + label + ".json")).read_bytes()


def check_html() -> None:
    html = HTML.read_text(encoding="utf-8")
    require("default-src 'none'" in html and "connect-src 'none'" in html, "missing offline policy")
    for name in ("style", "script"):
        blocks = re.findall("<" + name + ">(.*?)</" + name + ">", html, re.S)
        require(len(blocks) == 1, "editor must be self-contained")
        digest = base64.b64encode(hashlib.sha256(blocks[0].encode()).digest()).decode()
        require(name + "-src 'sha256-" + digest + "'" in html, "stale editor CSP")
    examples = json.loads(html.split("const EXAMPLES = ", 1)[1].split(";\nconst TEMPLATES =", 1)[0])
    for key in ("device-handoff", "device-inventory", "artifact-search", "inventory-r1", "data-catalog"):
        require(examples[key] == json.loads(fixture(key)), "embedded example drift: " + key)
    for text in ("innerHTML", "insertAdjacentHTML", "eval(", "fetch(", "localStorage", "sessionStorage"):
        require(text not in html, "unexpected browser capability")


def executable(name: str) -> Path:
    path = Path(os.environ.get(name, ""))
    require(path.is_absolute() and path.is_file() and not path.is_symlink(), "set absolute " + name)
    return path


def approved_binary() -> Path:
    binary = executable("SAHARA_TEST_SITE_EXECUTABLE")
    expected = os.environ.get("SAHARA_TEST_SITE_SHA256", "").lower()
    require(re.fullmatch("[a-f0-9]{64}", expected) is not None, "set SAHARA_TEST_SITE_SHA256")
    actual = hashlib.sha256()
    with binary.open("rb") as handle:
        for part in iter(lambda: handle.read(1 << 20), b""):
            actual.update(part)
    require(expected == actual.hexdigest(), "candidate hash mismatch")
    return binary


class Compiler:
    def __init__(self, binary: Path, root: Path):
        self.binary, self.root = binary, root
        self.identity = self.candidate_identity()
        self.env = {k: os.environ[k] for k in ("SystemRoot", "WINDIR") if k in os.environ}
        self.env.update({k: str(root) for k in ("TEMP", "TMP", "TMPDIR", "HOME", "USERPROFILE")})
        self.env["GOMAXPROCS"] = "2"
        self.steps = 0

    def candidate_identity(self) -> tuple:
        info = self.binary.stat()
        return info.st_dev, info.st_ino, info.st_size, info.st_mtime_ns

    def run(self, *args: str, reject: bool = False) -> bytes:
        require(self.candidate_identity() == self.identity, "candidate changed before compiler check")
        result = subprocess.run(
            [str(self.binary), *args], cwd=self.root, env=self.env,
            stdin=subprocess.DEVNULL, capture_output=True, timeout=40, check=False,
        )
        require(self.candidate_identity() == self.identity, "candidate changed during compiler check")
        require(b"sk-sahara-" not in result.stdout + result.stderr, "sensitive CLI output")
        label = " ".join(args[:2])
        if reject:
            require(result.returncode > 0 and not result.stdout, "expected closed failure: " + label)
        else:
            require(result.returncode == 0, "compiler check failed: " + label)
        self.steps += 1
        return result.stdout

    def save(self, name: str, data: bytes) -> str:
        with (self.root / name).open("xb") as handle:
            handle.write(data)
        return name

    def start(self, label: str, enterprise: bytes) -> str:
        src = self.save(label + "-calendar.json", enterprise)
        spec = self.run("scenario", "synthesize", "--input", src, "--revision", "1")
        base = self.save(label + "-base.json", spec)
        preview = json.loads(self.run("scenario", "preview", "--spec", base))
        require(preview["revision"] == 1, "new base revision")
        return base

    def review(self, label: str, base: str, site: str, inventory: bytes, expected_events: list[tuple]) -> str:
        source = self.save(label + "-inventory.json", inventory)
        opt = ("--site", site, "--spec", base, "--input", source)
        before = json.loads((self.root / base).read_bytes())
        approval = json.loads(self.run("world", "preview", *opt))["approval"]
        require(approval["inventory"]["site"] == site, "site changed in preview")
        require(approval["inventory"]["revision"] == json.loads(inventory)["revision"], "inventory revision")
        digest = approval["sha256"]
        require(re.fullmatch("[a-f0-9]{64}", digest) is not None, "approval digest missing")
        self.run("world", "import", *opt, "--approve-sha256", "0"*64, reject=True)
        raw = self.run("world", "import", *opt, "--approve-sha256", digest)
        after = self.save(label + "-reviewed.json", raw)
        change = json.loads(self.run("world", "diff", "--site", site, "--before", base, "--after", after))
        require(isinstance(change, dict) and change, "empty transition")
        result = json.loads(self.run("scenario", "preview", "--spec", after))
        history = result["workflow"]["enterprise"]
        require(result["revision"] == before["revision"] + 1, "non-successive scenario revision")
        require(history["inventory"] == approval, "approved inventory changed")
        observed = [(e["kind"], e["effective_at"]) for e in history["events"]]
        if history["input"]["template"] != "device-handoff":
            require(len(observed) >= 3, "missing historical prelude")
            observed = observed[3:]
        require(observed == expected_events, "calendar estimate disagrees with the compiler: " + label)
        return after

    def generate(self, after: str) -> None:
        self.run("scenario", "generate", "--spec", after, "--output", "release")
        result = self.run("scenario-verify", "--bundle", "release/bundle.json", "--gateway", "release/gateway.json")
        require(re.search(rb"bundle_sha256=[a-f0-9]{64}", result) is not None, "bundle was not verified")
        self.run("scenario", "generate", "--spec", after, "--output", "release", reject=True)


class Editor:
    def __init__(self, browser, root: Path, width: int):
        self.root = root
        self.context = browser.new_context(
            viewport={"width": width, "height": 900}, is_mobile=width <= 420, has_touch=width <= 420,
            locale="zh-CN", timezone_id="Asia/Shanghai", offline=True, service_workers="block",
            accept_downloads=True,
        )
        self.errors = []
        self.downloads = []
        self.accept_dialog = True
        self.context.route("**/*", self.route)
        self.page = self.context.new_page()
        self.page.set_default_timeout(5000)
        self.page.on("pageerror", lambda _: self.errors.append("page error"))
        self.page.on("console", lambda m: self.errors.append("console error") if m.type == "error" else None)
        self.page.on("dialog", lambda d: d.accept() if self.accept_dialog else d.dismiss())
        self.page.goto(URL)
        self.loc = self.page.locator
        expect(self.loc("#hold")).to_contain_text("满足")
        self.fit()

    def route(self, route) -> None:
        if route.request.url == URL and route.request.resource_type == "document":
            route.continue_()
        else:
            self.errors.append("additional request blocked")
            route.abort()

    def fit(self) -> None:
        require(self.page.evaluate("document.documentElement.scrollWidth <= window.innerWidth"), "horizontal overflow")
        require(not self.errors, "browser policy or runtime error")

    def tab(self, step: str) -> None:
        self.loc("[data-step=" + step + "]").click()
        self.fit()

    def upload(self, payload: bytes, fail: bool = False, cancel: bool = False) -> None:
        self.tab("flow")
        self.accept_dialog = not cancel
        try:
            self.loc("#file").set_input_files({"name": "synthetic.json", "mimeType": "application/json", "buffer": payload})
            expect(self.loc("#notice")).to_contain_text("已取消导入" if cancel else "导入未完成" if fail else "已导入")
        finally:
            self.accept_dialog = True
        self.fit()

    def export(self, name: str) -> bytes:
        self.tab("check")
        with self.page.expect_download() as item:
            self.loc("#download-" + name).click()
        download = item.value
        suggested = download.suggested_filename
        require(re.fullmatch(r"(enterprise|inventory-r\d+)-\d+-[a-f0-9]+\.json", suggested) is not None,
                "download must have a fresh, fixed-pattern name")
        require(suggested not in self.downloads, "download name reused")
        self.downloads.append(suggested)
        out = self.root / suggested
        require(not out.exists(), "unexpected collision")
        download.save_as(out)
        content = out.read_bytes()
        require(content.decode() == self.loc("#preview-" + name).text_content(), "preview differs from download")
        require(len(content) <= (8192 if name == "calendar" else 65536), "source too large")
        return content

    def events(self) -> list[tuple]:
        self.tab("flow")
        entries = []
        for i in range(self.loc(".daygrid button").count()):
            b = self.loc("#day-" + str(i))
            if not b.is_enabled():
                continue
            b.click()
            entries.extend(tuple(x.split(" · ")) for x in self.loc("#timeline code").all_text_contents())
        return entries

    def close(self) -> None:
        self.fit()
        require(self.page.url == URL and len(self.context.pages) == 1, "unexpected navigation")
        require(self.context.storage_state() == {"cookies": [], "origins": []}, "browser storage changed")
        self.context.close()

def malformed_files(ed: Editor) -> None:
    cal, inv = fixture("device-handoff"), fixture("device-inventory")
    malformed = [
        b"\xef\xbb\xbf" + cal, b"\xff", b"{}{}", b"[]", b"", b" " * 65537, cal+b" "*8192,
        b'{"bundle":{},"credentials":[]}', b'{"schema_version":1,"workflow":{}}',
        cal.replace(b'"seed": 1', b'"seed": 1, "\\u0073eed": 2'),
        cal.replace(b'"seed": 1', b'"seed": 1e0'),
        inv.replace(b'"workflow"', b'"unknown"'),
        inv.replace(b'"alias": "shift-copy"', b'"alias":"shift-copy", "alias":"new"'),
        inv.replace(b'"asset-orders"', b'"asset-unknown"', 1),
        inv.replace(b'"workshop"', b'"other"'),
        inv.replace(b'"role-review"', b'"role-inspect"', 1),
        inv.replace(b'"read_metadata"', b'"not_supported"'),
        inv.replace(b'"asset-reports"', b'"asset-orders"', 1),
        inv.replace(b'"asset-orders"', b'"asset--orders"'),
        inv.replace(b'"inspection-records"', b'"<invalid>"'),
    ]
    source = json.loads(inv)
    malformed.append(json.dumps({k: v for k, v in source.items() if k != "workflow"}).encode())
    for field, values in (("dependencies", source["dependencies"]*2),
                          ("assignments", source["assignments"]*2),
                          ("dependencies", [{"from": "asset-orders", "to": "asset-orders", "kind": "reads"}]),
                          ("assets", [{"id": f"asset-n{i}", "alias": f"n{i}", "kind": "data"} for i in range(65)]),
                          ("workflow", None), ("revision", 1000001), ("roles", [])):
        malformed.append(json.dumps({**source, field: values}).encode())
    for patch in (
        {"organization": "Synthetic Ltd."}, {"time_zone": "Local"}, {"time_zone": "Nowhere/Zone"},
        {"business_days": ["fri", "fri"]}, {"start_date": "2027-02-29"}, {"rolling": "yes"},
        {"max_events": 5}, {"schedule_days": 15}, {"snapshot_minutes": 1}, {"seed": 2**53},
        {"placement_until": "2027-03-13T04:59:59Z"}, {"placement_until": "2028-03-13T05:00:01Z"},
        {"Site": "other"}, {"site": "work--shop"}, {"unexpected": {"private": "synthetic-only"}},
        {"time_zone": "America/Havana", "start_date": "2024-11-03", "business_days": ["sun"],
         "schedule_days": 1, "placement_until": "2024-11-10T00:00:00Z"},
        {"time_zone": "America/Santiago", "start_date": "2024-09-08", "business_days": ["sun"],
         "schedule_days": 1, "placement_until": "2024-09-15T00:00:00Z"},
    ):
        malformed.append(json.dumps({**json.loads(cal), **patch}).encode())
    for payload in malformed:
        ed.upload(payload, fail=True)
    ed.upload(fixture("artifact-search"), cancel=True)
    require(json.loads(ed.export("calendar")) == json.loads(cal), "calendar changed after bad file")
    require(json.loads(ed.export("inventory")) == json.loads(inv), "inventory changed after bad file")


def edit_device(ed: Editor, cli: Compiler) -> None:
    loc = ed.loc
    ed.upload(fixture("device-handoff"))
    ed.upload(fixture("device-inventory"))
    # Fri to Mon crosses the DST boundary. The same wall clock has two UTC offsets.
    ed.tab("calendar")
    loc("#c-schedule_days").fill("140")
    expect(loc("#calendar-check")).to_contain_text("日历天数")
    loc("#c-schedule_days").fill("4")
    loc("#c-max_events").fill("11")
    ed.tab("check")
    expect(loc("#download-calendar")).to_be_disabled()
    expect(loc("#download-inventory")).to_be_disabled()
    ed.tab("calendar")
    loc("#c-max_events").fill("12")
    loc("#c-placement_until").fill("2027-03-16T04:00:00Z")
    loc("#c-seed").fill("4")
    calendar = ed.export("calendar")
    base = cli.start("device", calendar)
    expected = ed.events()
    require(len(expected) == 12 and expected[0][1].endswith("13:00:00Z") and
            expected[6][1].endswith("12:00:00Z") and expected[7][0] == "inspection_missing", "DST / seed")
    cli.review("device", base, "workshop", ed.export("inventory"), expected)
    ed.tab("records")
    loc("#remove-asset-orders").click()
    expect(loc("#item-asset-orders")).to_contain_text("引用")
    loc("#edit-asset-orders").click()
    loc("#item-id").fill("asset-reports")
    loc("#item-save").click()
    expect(loc("#dialog")).to_contain_text("重复")
    loc("#item-id").fill("asset-ledger")
    loc("#item-alias").fill("shift-ledger")
    loc("#item-save").click()
    loc("#edit-role-inspect").click()
    loc("#item-id").fill("role-check")
    loc("#allow-review_receipt").check()
    loc("#item-save").click()
    inv = json.loads(ed.export("inventory"))
    require(inv["workflow"]["primary_asset"] == "asset-ledger" and inv["dependencies"][0]["from"] == "asset-ledger",
            "asset references must follow rename")
    require(inv["assignments"][0] == {"asset": "asset-ledger", "role": "role-check"}, "role rename")
    ed.tab("edges")
    loc("#delete-assignments-1").click()
    ed.tab("flow")
    expect(loc("#hold")).to_contain_text("independent_roles_missing")
    held = cli.review("roles", base, "workshop", ed.export("inventory"), ed.events())
    events = json.loads((ed.root / held).read_bytes())["workflow"]["enterprise"]["events"]
    require(events[2]["reason"] == "independent_roles_missing", "one role cannot approve twice")
    loc("#undo").click()
    expect(loc("#hold")).to_contain_text("满足")
    loc("#redo").click()
    expect(loc("#hold")).to_contain_text("independent_roles_missing")
    ed.tab("edges")
    loc("#assignments-from").select_option("asset-ledger")
    loc("#assignments-to").select_option("role-review")
    loc("#add-assignments").click()
    loc("#delete-dependencies-0").click()
    ed.tab("flow")
    expect(loc("#hold")).to_contain_text("upstream_read_missing")
    ed.tab("edges")
    loc("#dependencies-from").select_option("asset-ledger")
    loc("#dependencies-to").select_option("asset-reports")
    loc("#add-dependencies").click()
    loc("#add-dependencies").click()
    expect(loc("#panel")).to_contain_text("依赖重复")
    ed.tab("flow")
    expect(loc("#hold")).to_contain_text("满足")
    ed.tab("calendar")
    loc("#c-schedule_days").fill("7")
    loc("#recent").click()
    expect(loc("#calendar-check")).to_contain_text("预算")
    loc("#c-max_events").fill("84")
    loc("#recent").click()
    calendar = ed.export("calendar")
    base = cli.start("new", calendar)
    after = cli.review("new", base, "workshop", ed.export("inventory"), ed.events())
    cli.generate(after)


def edition_chain(ed: Editor, cli: Compiler) -> None:
    ed.upload(fixture("artifact-search"))
    expect(ed.loc("#create-inventory")).to_be_visible()
    ed.upload(fixture("inventory-r1"))
    inventory = ed.export("inventory")
    require(json.loads(inventory)["assets"][0]["id"] == "asset-backup", "inventory normalization")
    base = cli.start("art", ed.export("calendar"))
    before = cli.review("art", base, "northwind", inventory, ed.events())
    ed.upload(fixture("inventory-r2"))
    expect(ed.loc("#checks")).to_contain_text("不随清单更新")
    expect(ed.loc("#hold")).to_contain_text("backup_access_unavailable")
    next_inv = ed.export("inventory")
    after = cli.review("art2", before, "northwind", next_inv, ed.events())
    src = "art2-inventory.json"
    for base_path in (base, after):
        cli.run("world", "preview", "--spec", base_path, "--site", "northwind", "--input", src, reject=True)
    cli.run("world", "preview", "--spec", before, "--site", "workshop", "--input", src, reject=True)
    ed.tab("records")
    ed.loc("#revision").fill("3")
    ed.loc("#set-revision").click()
    ed.tab("flow")
    ed.loc("#unbind").click()
    no_flow = cli.save("no-flow.json", ed.export("inventory"))
    cli.run("world", "preview", "--spec", after, "--site", "northwind", "--input", no_flow, reject=True)
    ed.loc("#examples").select_option("data-catalog")
    require(json.loads(ed.export("calendar")) == json.loads(fixture("data-catalog")), "catalog fixture differs")
    base = cli.start("catalog", ed.export("calendar"))
    cli.review("catalog", base, "orchid", ed.export("inventory"), ed.events())


def narrow_editor(ed: Editor, cli: Compiler) -> None:
    loc = ed.loc
    ed.tab("flow")
    loc("#bind-upstream_data").select_option("")
    loc("#bind").click()
    expect(loc("#panel .bad")).to_be_visible()
    ed.tab("records")
    loc("#add-assets").click()
    ed.fit()
    loc("#item-id").fill("asset-device")
    loc("#item-alias").fill("extra-copy")
    loc("#item-kind").select_option("device")
    loc("#item-save").click()
    loc("#add-roles").click()
    loc("#item-id").fill("role-second")
    loc("#item-alias").fill("extra-reader")
    loc("#allow-read_metadata").uncheck()
    loc("#item-save").click()
    expect(loc("#dialog")).to_contain_text("1–3")
    loc("#allow-read_metadata").check()
    loc("#item-save").click()
    ed.tab("flow")
    loc("#bind-snapshot_asset").select_option("asset-device")
    loc("#bind").click()
    expect(loc("#hold")).to_contain_text("backup_access_unavailable")
    ed.tab("edges")
    for name, value in (("dependencies-from", "asset-device"), ("dependencies-to", "asset-reports"),
                        ("dependencies-kind", "backs_up")):
        loc("#" + name).select_option(value)
    loc("#add-dependencies").click()
    loc("#assignments-from").select_option("asset-device")
    loc("#assignments-to").select_option("role-second")
    loc("#add-assignments").click()
    ed.tab("flow")
    expect(loc("#hold")).to_contain_text("满足")
    ed.tab("calendar")
    loc("#work-fri").uncheck()
    expect(loc("#calendar-check")).to_contain_text("工作日")
    loc("#work-fri").check()
    loc("#c-seed").fill("9007199254740991")
    loc("#c-rolling").uncheck()
    base = cli.start("narrow", ed.export("calendar"))
    source = ed.export("inventory")
    ed.upload(source)
    require(ed.export("inventory") == source, "download/import round trip")
    cli.review("narrow", base, "workshop", source, ed.events())
    ed.tab("records")
    loc("#drop-inventory").click()
    loc("#create-inventory").click()
    ed.tab("check")
    expect(loc("#download-inventory")).to_be_disabled()
    expect(loc("#download-calendar")).to_be_enabled()


def responsive_editor(ed: Editor) -> None:
    for step in ("calendar", "records", "edges", "check", "flow"):
        ed.tab(step)
    ed.tab("records")
    ed.loc("#add-assets").click()
    expect(ed.loc("#dialog")).to_be_visible()
    require(ed.loc("#dialog").evaluate("el => { const r=el.getBoundingClientRect(); return r.left>=0 && r.right<=window.innerWidth; }"),
            "dialog overflows the mobile viewport")
    ed.loc("#item-cancel").click()
    ed.fit()


def main() -> None:
    check_html()
    binary = approved_binary()
    chrome = executable("SAHARA_UI_CHROMIUM") if os.environ.get("SAHARA_UI_CHROMIUM") else None
    with tempfile.TemporaryDirectory(prefix="sahara-editor-") as tmp, sync_playwright() as playwright:
        root = Path(tmp)
        browser = playwright.chromium.launch(
            executable_path=str(chrome) if chrome else None, headless=True, downloads_path=str(root),
            args=["--disable-background-networking", "--disable-component-update", "--disable-sync",
                  "--no-proxy-server", "--host-resolver-rules=MAP * ~NOTFOUND"],
        )
        cli = Compiler(binary, root)
        try:
            desktop = Editor(browser, root, 1360)
            malformed_files(desktop)
            edit_device(desktop, cli)
            edition_chain(desktop, cli)
            desktop.close()
            medium = Editor(browser, root, 390)
            responsive_editor(medium)
            medium.close()
            narrow = Editor(browser, root, 320)
            narrow_editor(narrow, cli)
            narrow.close()
            require(approved_binary() == binary, "candidate changed after compiler checks")
        finally:
            browser.close()
    print("PASS offline scenario editor: 1360 + 390 + 320 px, three templates, r1/r2, "
          f"{cli.steps} local compiler checks including expected refusals")


if __name__ == "__main__":
    main()
