"""Exercise the offline investigator packets and scorer with synthetic data only."""

import hashlib
import json
import os
import shutil
import subprocess
from pathlib import Path

from playwright.sync_api import sync_playwright

ROOT = Path(__file__).resolve().parents[2]


def run(*args):
    return subprocess.check_output(args, cwd=ROOT, timeout=120)  # noqa: S603


def submit_packet(page, html):
    # Fulfil the sole document request in memory. No listener or real site is used.
    url = "http://127.0.0.1/packet.html"
    page.route(
        url,
        lambda route: route.fulfill(body=html, content_type="text/html; charset=utf-8"),
        times=1,
    )
    page.goto(url)
    assert not page.locator("#case").is_visible()
    page.locator("#enrollment button").click()
    assert not page.locator("#case").is_visible()
    page.locator("#enrollment input").check()
    page.locator("#enrollment button").click()
    mode = page.locator("#case ol").get_attribute("class")
    facts = page.locator("#case li").evaluate_all(
        """rows => rows.map(row => [row.id, row.querySelector('strong').textContent,
        row.querySelector('time').textContent, row.querySelector('details').textContent])"""
    )
    for event in page.locator("#case summary").all():
        event.click()
    links = page.locator("#case .trace").all()
    assert not links or mode == "timeline"
    for link in links:
        target = link.get_attribute("href")[1:]
        assert target in {fact[0] for fact in facts}
        link.click()
        assert page.evaluate("document.activeElement.id") == target
    # Fixed choices exercise export and must never affect accuracy estimates.
    for name, value in (("origin", "http"), ("linkage", "verified"), ("risk", "low")):
        page.locator(f'select[name="{name}"]').select_option(value)
    with page.expect_download() as download:
        page.locator("#response button").click()
    text = download.value.path().read_text(encoding="utf-8")
    row = json.loads(text)
    assert row["mode"] == mode and row["consent_recorded"] is True
    assert row["evidence_checks"] == len(facts) + len(links)
    assert page.locator("#done").is_visible()
    return row, text, facts


def test_bilingual_analyst_packets(tmp_path):
    study = tmp_path / "study"
    go = shutil.which("go")
    assert go
    run(go, "build", "-o", study, "./eval/study")
    responses = tmp_path / "scripted.jsonl"
    exposures = {}
    errors = []
    total_checks = 0
    with sync_playwright() as playwright, responses.open("w", encoding="utf-8") as stream:
        browser = playwright.chromium.launch(executable_path=os.getenv("STUDY_CHROMIUM"))
        page = browser.new_page(accept_downloads=True, service_workers="block")
        page.on("pageerror", lambda error: errors.append(str(error)))
        page.route("**/*", lambda route: (errors.append("unexpected request"), route.abort()))
        for locale in ("en", "zh-CN"):
            for slot in range(1, 9):
                participant = hashlib.sha256(f"fixture:{locale}:{slot}".encode()).hexdigest()[:32]
                for order in (1, 2):
                    html = run(
                        study,
                        "analyst-packet",
                        "--fixture",
                        "--participant",
                        participant,
                        "--locale",
                        locale,
                        "--slot",
                        str(slot),
                        "--order",
                        str(order),
                    )
                    row, raw, facts = submit_packet(page, html)
                    assert row["source"] == "synthetic" and row["participant"] == participant
                    assert (row["locale"], row["slot"], row["order"]) == (locale, slot, order)
                    key = (locale, row["case_id"], row["mode"], order)
                    assert key not in exposures and facts
                    exposures[key] = facts
                    total_checks += row["evidence_checks"]
                    stream.write(raw)
        browser.close()
    assert not errors
    assert len(exposures) == 32 and total_checks == 128
    for (locale, case, _, _), facts in exposures.items():
        assert facts == exposures[locale, case, "raw", 1] == exposures[locale, case, "timeline", 2]
    result = json.loads(run(study, "analyst-score", "--responses", responses))
    assert result["synthetic_rows_excluded"] == 32
    assert result["paired_participants_by_locale"] == {"en": 0, "zh-CN": 0}
    assert result["incomplete_participants"] == 0
    assert all(group["median_ms"] is None for group in result["groups"])
