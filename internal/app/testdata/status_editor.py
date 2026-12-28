"""Local, synthetic status editor checks. The caller verifies every export with Go."""
import base64
import hashlib
import json
import os
from pathlib import Path
import sys

from playwright.sync_api import expect, sync_playwright


STATES = ("ready", "maintenance", "degraded", "offline")
LOCALIZED = {"zh-CN": ("就绪", "维护", "降级", "离线"),
             "en": ("Ready", "Maintenance", "Degraded", "Offline")}


def compact(doc):
    return json.dumps(doc, separators=(",", ":")).encode()


def largest():
    # Twelve long identifiers, seven full changesets, loads at the limit.
    names = ["assembly-component-%05d" % n for n in range(12)]
    steps = [{"changes": [
        {"name": s, "state": "maintenance" if i % 2 else "offline", "jobs": 10000 - i}
        for s in names]} for i in range(7)]
    return {"schema": "sahara.status.v2", "service": "assembly-line",
            "version": "999.999.999", "components": [
                {"name": s, "state": "degraded", "jobs": 10000, "capacity": 10000}
                for s in names], "timeline": steps}


def verify_preview(page, data, digest):
    # Independently expand each phase and compare every simulated reply.
    lang = page.locator("html").get_attribute("lang")
    states = []
    components = {row["name"]: row.copy() for row in data["components"]}
    total = 1 + len(data["timeline"])
    service = data["service"]
    for number, step in enumerate([{"changes": []}] + data["timeline"], start=1):
        for change in step["changes"]:
            components[change["name"]].update(change)
        state = max((row["state"] for row in components.values()), key=STATES.index)
        states.append(state)
        lines = [
            f"200 schema=sahara.status.v2 phase={number}/{total} state={state}",
            f"200 {service} state={state} components={len(components)}",
            f"200 {service} " + data["version"],
            "200 " + " ".join(components),
        ]
        lines.extend("200 {name} state={state} jobs={jobs} capacity={capacity}".format(**row)
                     for row in components.values())
        page.locator(f"#phase-{number - 1}").click()
        assert page.locator("#wire").text_content() == "\n".join(lines)
        assert page.locator("#snapshot .total .signal").inner_text() == LOCALIZED[lang][STATES.index(state)]
        assert page.locator("#prev").is_disabled() == (number == 1)
        assert page.locator("#next").is_disabled() == (number == total)
    worst = max(states, key=STATES.index)
    assert page.locator("#initialState").inner_text() == LOCALIZED[lang][STATES.index(states[0])]
    assert page.locator("#worstState").inner_text() == LOCALIZED[lang][STATES.index(worst)]
    expect(page.locator("#fingerprint")).to_have_text(digest)
    return {"schema": "sahara.status.v2", "state": states[0], "worst_state": worst,
            "components": len(components), "sha256": digest, "phases": total}


def exercise(page, work, result):
    proofs = {}
    find = page.locator

    def click(name):
        find("#" + name).click()

    def upload(raw, name="fictional.json"):
        find("#file").set_input_files({"name": name, "mimeType": "application/json", "buffer": raw})

    def save(name, button="download"):
        with page.expect_download() as event:
            click(button)
        filename = work / (name + ".json")
        event.value.save_as(filename)
        raw = filename.read_bytes()
        doc = json.loads(raw)
        assert event.value.suggested_filename == f"sahara-{doc['service']}.status.json"
        assert raw == compact(doc) and 0 < len(raw) <= 8192
        assert find("#bytes").inner_text() == f"{len(raw)} / 8192 B"
        proofs[name] = verify_preview(page, doc, hashlib.sha256(raw).hexdigest())
        return doc

    def paused():
        assert find("#download").is_disabled() and find("#downloadBottom").is_disabled()
        assert not find("#fingerprint").text_content() and not find("#wire").text_content()
        assert find("#snapshot .empty").is_visible() and find("#problems button").count() > 0

    result["step"] = 1
    expect(find("#workspace")).to_be_visible()
    assert page.title() == "Sahara · 状态模板编辑器"
    assert find("script[src],iframe,link,img,form,video,object").count() == 0
    assert find("#undo").is_disabled() and find("#redo").is_disabled()
    assert "沿用" in find("#snapshot").inner_text()
    find("#responses summary").click()
    assert find("#wire").is_visible()
    original = save("print")
    assert proofs["print"]["sha256"] == "0c6ea3e9e22ba7c2fff3fa19b57137066af686aaf61405fd0b11e65020968f4d"

    result["step"] = 2
    # Keyboard navigation and editing. Empty or ambiguous drafts never keep
    # a stale digest, a live download button or previous read-only responses.
    find("#phase-3").press("Home")
    assert find("#phase-0").evaluate("el => el === document.activeElement")
    assert find("#phaseTools").is_hidden() and find("#initialNote").is_visible()
    page.keyboard.press("ArrowRight")
    assert find("#phase-1").get_attribute("aria-current") == "step"
    find("#service").fill("demo--queue")
    paused()
    find("#service").fill("demo-queue")
    find("#version").fill("010.0.0")
    paused()
    find("#version").fill("3.1.0")
    find("#c-0-name").fill("scheduler")
    paused()
    find("#c-0-name").fill("engine")
    assert find("#r-0-ref option:checked").inner_text() == "engine"
    find("#c-0-name").press("Control+z")
    assert find("#c-0-name").input_value() == "renderer"
    page.keyboard.press("Control+Shift+z")
    assert find("#c-0-name").input_value() == "engine"
    click("c-0-moveDown")
    assert find("#c-1-name").input_value() == "engine"
    assert find("#r-0-ref option:checked").inner_text() == "engine"

    result["step"] = 3
    find("#r-0-state").select_option("ready")
    find("#r-0-jobs").fill("2")
    paused()
    assert find("#r-0-state").get_attribute("aria-invalid") == "true"
    assert find("#phase-2 .pending").inner_text() == "待核对"
    assert find("#phase-0 .ready").inner_text() == "就绪"
    find("#r-0-jobs").fill("10")
    click("phase-3")
    find("#c-1-capacity").fill("5")
    paused()
    find("#problems button").first.click()
    assert find("#r-0-jobs").evaluate("el => el === document.activeElement")
    assert find("#phase-1").get_attribute("aria-current") == "step"
    find("#c-1-capacity").fill("12")
    click("phase-2")
    assert find("#r-0-ref option:disabled").count() == 1
    click("r-0-moveDown")
    assert find("#r-0-ref option:checked").inner_text() == "engine"
    click("earlier")
    assert find("#phase-1").get_attribute("aria-current") == "step"
    click("later")
    assert find("#phase-2").get_attribute("aria-current") == "step"
    assert find("#r-0-ref option:checked").inner_text() == "engine"
    assert find("#download").is_enabled()

    result["step"] = 4
    click("addComponent")
    find("#c-2-name").fill("feeder")
    click("c-2-moveUp")
    click("addPhase")
    assert find("#phase-3").get_attribute("aria-current") == "step"
    find("#r-0-ref").select_option(label="feeder")
    find("#r-0-jobs").fill("4")
    click("addChange")
    find("#r-1-state").select_option("offline")
    assert find("#r-1-ref option:checked").inner_text() == "scheduler"
    click("r-1-remove")
    click("c-1-remove")
    assert "1 项变更" in find("#explanation").inner_text()
    page.keyboard.press("Escape")
    assert find("#c-1-name").input_value() == "feeder"
    click("c-1-remove")
    click("accept")
    expect(find("#changes .fieldIssue")).to_be_visible()
    paused()
    click("undo")
    assert find("#r-0-ref option:checked").inner_text() == "feeder"
    click("deletePhase")
    click("accept")
    expect(find("#phaseCount")).to_have_text("4 / 8 个阶段")
    click("undo")
    assert find("#r-0-ref option:checked").inner_text() == "feeder"
    edited = save("edited")
    assert [c["name"] for c in edited["components"]] == ["scheduler", "feeder", "engine"]
    assert edited["timeline"][0]["changes"] == [{"name": "engine", "state": "ready", "jobs": 10}]
    assert [c["name"] for c in edited["timeline"][1]["changes"]] == ["engine", "scheduler"]
    assert edited["timeline"][2]["changes"][0]["name"] == "feeder"
    assert b"renderer" not in compact(edited) and b'"id"' not in compact(edited)

    result["step"] = 5
    # All denied files leave the edited draft intact. Never show file names,
    # invalid data, or an unconfirmed replacement in the page.
    click("en")
    assert page.title() == "Sahara · Status template editor"
    bad = json.loads((work / "invalid.json").read_text("utf-8"))
    for i, body in enumerate(bad + [None]):
        result["step"] = 100 + i
        find("#notice").evaluate("el => el.textContent = ''")
        if body is None:
            upload(compact(original), "never-render.txt")
        else:
            upload(base64.b64decode(body), "never-render.json")
        expect(find("#notice")).to_contain_text("Import rejected")
        assert "never-render" not in find("body").inner_text()
        assert find("#confirm").is_hidden()
        assert find("#fingerprint").text_content() == proofs["edited"]["sha256"]
        assert find("#service").input_value() == "demo-queue"

    result["step"] = 6
    upload(compact(original))
    click("cancel")
    assert find("#service").input_value() == "demo-queue"
    find("#preset").select_option("packing")
    click("load")
    click("accept")
    expect(find("#service")).to_have_value("packing-line")
    click("undo")
    assert find("#service").input_value() == "demo-queue"
    click("redo")
    assert find("#service").input_value() == "packing-line"
    save("packing", "downloadBottom")
    assert proofs["packing"]["sha256"] == "ecb63d8f671f37df3b9c6213c83be8a77673a134be9955660617b8306197bfe3"
    find("#preset").select_option("new")
    click("load")
    assert find("#c-0-remove").is_disabled() and find("#deletePhase").is_disabled()
    assert find("#addChange").is_disabled()
    click("r-0-remove")
    paused()
    click("addChange")
    assert find("#download").is_enabled()
    click("undo")
    click("undo")
    minimal = save("new")
    assert len(minimal["components"]) == len(minimal["timeline"]) == 1

    result["step"] = 7
    # A padded file with shuffled keys, escaped field spelling and negative
    # zero is valid exactly at 8192 bytes. Export uses the typed Go order.
    shuffled = dict(reversed(list(minimal.items())))
    raw = compact(shuffled).replace(b'"jobs":0', b'"jo\\u0062s":-0').ljust(8192)
    (work / "boundary.json").write_bytes(raw)
    upload(raw)
    expect(find("#notice")).to_contain_text("Local file loaded")
    assert save("normalized") == minimal
    upload(compact(edited))
    expect(find("#fingerprint")).to_have_text(proofs["edited"]["sha256"])
    assert find("#service").input_value() == "demo-queue"

    result["step"] = 8
    upload(compact(largest()))
    expect(find("#service")).to_have_value("assembly-line")
    for button in ("#addChange", "#addComponent", "#addPhase"):
        assert find(button).is_disabled()
    assert save("maximum") == largest()
    click("prev")
    assert find("#phase-6").get_attribute("aria-current") == "step"
    click("next")
    assert find("#phase-7").get_attribute("aria-current") == "step"
    assert find("#next").is_disabled()

    result["step"] = 9
    for lang in ("en", "zh"):
        click(lang)
        for width in (1440, 1024, 768, 390, 320):
            page.set_viewport_size({"width": width, "height": 900})
            assert find("html").evaluate("el => el.scrollWidth") <= width
            assert find(".card, .reading, #phases button").evaluate_all(
                "items => items.every(el => el.scrollWidth <= el.clientWidth + 1)"
            )
            preview, editor = [find(s).bounding_box() for s in ("#preview", ".editor")]
            if width >= 1024:
                assert editor["x"] + editor["width"] <= preview["x"]
            else:
                assert editor["y"] + editor["height"] <= preview["y"] + 1
        click("goPreview")
        assert find("#preview").evaluate("el => el === document.activeElement")
        click("goEdit")
        assert find("#service").evaluate("el => el === document.activeElement")
        click("goTimeline")
        assert find("#phase-7").evaluate("el => el === document.activeElement")
        assert "8 / 8" in find("#phaseBrief").text_content()

    result["step"] = 10
    # Start a real asynchronous File read, then edit in the same event loop
    # turn. The first completion must not replace or prompt over a newer edit.
    page.evaluate("""content => {
        const input = document.getElementById("file"), list = new DataTransfer();
        list.items.add(new File([content], "late.json", {type:"application/json"}));
        input.files = list.files;
        input.dispatchEvent(new Event("change"));
        const field = document.getElementById("service");
        field.value = "temporary-name";
        field.dispatchEvent(new Event("input"));
    }""", compact(original).decode())
    expect(find("#notice")).to_contain_text("读取期间草稿已变化")
    assert find("#confirm").is_hidden() and find("#service").input_value() == "temporary-name"
    assert page.evaluate("localStorage.length + sessionStorage.length") == 0
    page.reload()
    expect(find("#service")).to_have_value("print-queue")
    assert find("#undo").is_disabled()
    expect(find("#fingerprint")).to_have_text(proofs["print"]["sha256"])
    (work / "proofs.json").write_text(json.dumps(proofs), encoding="utf-8")


def run(source, work, result):
    with sync_playwright() as runner:
        browser = runner.chromium.launch(
            executable_path=os.getenv("SAHARA_UI_CHROMIUM"),
            args=["--disable-background-networking", "--disable-sync"],
        )
        try:
            context = browser.new_context(offline=True, service_workers="block", accept_downloads=True)
            page = context.new_page()
            page.set_default_timeout(4000)
            errors, requests = [], []
            page.on("request", lambda req: requests.append(req.url))
            page.on("pageerror", lambda _: errors.append("page"))
            page.on("console", lambda msg: errors.append("console") if msg.type == "error" else None)
            target = source.resolve().as_uri()
            page.goto(target)
            exercise(page, work, result)
            result["step"] = 11
            assert not errors and requests == [target, target]
            assert len(context.pages) == 1 and not context.cookies()
        finally:
            browser.close()


if __name__ == "__main__":
    result = {"step": 0, "ok": False}
    try:
        run(Path(sys.argv[1]), Path(sys.argv[2]), result)
        result["ok"] = True
    except Exception:
        pass
    print(json.dumps(result))
    sys.exit(0 if result["ok"] else 1)
