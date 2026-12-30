package control

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/siemimport"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

type intelCaseBindingFixture struct {
	f                 *controlFixture
	analyst, key, url string
	packet            intelReview
	cases             []casework.Case
	links             []store.SourceDecision
	observed          time.Time
}

func newIntelCaseBindingFixture(t *testing.T) intelCaseBindingFixture {
	t.Helper()
	f := newControlFixture(t)
	key := provisionTestOperator(t, f, operator.Analyst)
	analyst := loginTestOperator(t, f, key)
	now := time.Now().UTC()
	batch := siemimport.Batch{Version: 1, Source: obsSource, Authorization: obsAuth, First: 1, Through: 2, Events: []siemimport.Event{
		{ID: obsEvent, Sequence: 1, Observed: now, Protocol: "http", Outcome: "success"},
		{ID: obsEvent2, Sequence: 2, Observed: now, Protocol: "http", Outcome: "success"},
	}}
	automationRequest(t, f, "POST", externalBase+"/import?source="+obsSource+"&authorization="+obsAuth+"&approved=true", f.admin, batch, 201)
	url := externalBase + "/intelligence"
	var packet intelReview
	if err := json.Unmarshal(automationRequest(t, f, "POST", url, f.admin, map[string]any{"action": "trial", "scope": "operations", "days": 7, "refs": []intelRef{{obsSource, obsEvent, false}, {obsSource, obsEvent2, false}}}, 200), &packet); err != nil {
		t.Fatal(err)
	}
	fixture := intelCaseBindingFixture{f: f, analyst: analyst, key: key, url: url, packet: packet, observed: now}
	for i, event := range batch.Events {
		anchor := normalReviewEvidence(t, f, i)
		var c casework.Case
		if err := json.Unmarshal(automationRequest(t, f, "POST", "/api/v1/cases", analyst, map[string]string{"event_id": anchor}, 200), &c); err != nil {
			t.Fatal(err)
		}
		ref, err := siemimport.Lookup(t.Context(), f.server.externalDirectory(), obsSource, event.ID)
		if err != nil {
			t.Fatal(err)
		}
		link := store.SourceDecision{Operation: uuid.NewString(), Revision: c.Revision, Action: "associate", Event: anchor, Kind: "external_observation", Source: obsSource, Record: event.ID, Digest: ref.Receipt.SHA256}
		automationRequest(t, f, "POST", "/api/v1/cases/"+c.ID+"/sources", analyst, link, 201)
		fixture.cases = append(fixture.cases, c)
		fixture.links = append(fixture.links, link)
	}
	return fixture
}

func readIntelCaseReferences(t *testing.T, f intelCaseBindingFixture, token, id string) store.IntelligenceCaseReferences {
	t.Helper()
	var result store.IntelligenceCaseReferences
	if err := json.Unmarshal(automationRequest(t, f.f, "GET", f.url+"?id="+id, token, nil, 200), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestIntelligenceCaseReferencesRequireCurrentSignedRetainedFacts(t *testing.T) {
	x := newIntelCaseBindingFixture(t)
	f, a, b, id := x.f, x.cases[0], x.cases[1], x.packet.Packet.ID
	get := func() store.IntelligenceCaseReferences { return readIntelCaseReferences(t, x, x.analyst, id) }
	if current := get(); current.Status != "verified_current" || len(current.Cases) != 2 || !slices.Contains(current.Cases, a.ID) || !slices.Contains(current.Cases, b.ID) {
		t.Fatal("initial current explicit references not independently verified", current)
	}
	auditor := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Auditor))
	if current := readIntelCaseReferences(t, x, auditor, id); current.Status != "not_applicable" || len(current.Cases) != 0 {
		t.Fatal("existing auditor permission boundary changed", current)
	}
	if current := readIntelCaseReferences(t, x, x.analyst, ""); current.Status != "not_applicable" || len(current.Cases) != 0 {
		t.Fatal("general history added case linkage", current)
	}
	edit := store.CaseReviewInput{Operation: uuid.NewString(), Expected: a.Revision, Action: "associate", Event: b.Anchor, Reason: "possible_common_context"}
	automationRequest(t, f, "POST", "/api/v1/cases/"+a.ID+"/reviews", x.analyst, edit, 200)
	if current := get(); current.Status != "partial" || current.UnverifiedCases != 1 || current.UnavailableSources != 0 || !slices.Equal(current.Cases, []string{b.ID}) {
		t.Fatal("actual revised case was still claimed as current", current)
	}
	// The original signed human decision can be withdrawn and a new explicit
	// association made at the actual current revision.
	path := "/api/v1/cases/" + a.ID + "/sources"
	automationRequest(t, f, "POST", path, x.analyst, store.SourceDecision{Operation: uuid.NewString(), Revision: a.Revision + 1, Action: "withdraw", Withdraws: x.links[0].Operation}, 201)
	link := x.links[0]
	link.Operation, link.Revision = uuid.NewString(), a.Revision+1
	automationRequest(t, f, "POST", path, x.analyst, link, 201)
	if current := get(); current.Status != "verified_current" || len(current.Cases) != 2 {
		t.Fatal("actual renewed association was not verified", current)
	}
	// Retention removes an actual case fact while preserving its signed history.
	if err := f.server.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE events SET created=? WHERE id=?`, time.Now().AddDate(0, 0, -30).Unix(), a.Anchor)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if removed, err := f.server.Store.Prune(t.Context(), 7); err != nil || removed != 1 {
		t.Fatal("actual case fact was not pruned", removed, err)
	}
	if current := get(); current.Status != "partial" || current.UnverifiedCases != 1 || !slices.Equal(current.Cases, []string{b.ID}) {
		t.Fatal("missing actual fact still generated a reference", current)
	}
	if removed, err := f.server.pruneExternal(t.Context(), x.observed.AddDate(0, 0, f.config.RetentionDays+1)); err != nil || removed.Records != 2 {
		t.Fatal("actual independent source retention did not execute", removed, err)
	}
	if current := get(); current.Status != "partial" || current.UnavailableSources != 2 || len(current.Cases) != 0 {
		t.Fatal("pruned source was counted current", current)
	}
	automationRequest(t, f, "POST", x.url, f.admin, map[string]any{"id": id, "expected": 1, "action": "withdraw"}, 200)
	if current := get(); current.Status != "packet_withdrawn" || len(current.Cases) != 0 {
		t.Fatal("withdrawn packet returned current relationships", current)
	}
	if valid, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !valid {
		t.Fatal("ordinary audit history invalid", valid, err)
	}
	t.Log("actual current references verified, old revision omitted, renewed association verified, fact/source retention kept distinct, withdrawn packet history retained, existing auditor and list boundary intact")
}

func TestIntelligenceCaseReferencesDistinguishLegacyAndRejectCorruption(t *testing.T) {
	x := newIntelCaseBindingFixture(t)
	f, id := x.f, x.packet.Packet.ID
	// Use private synthetic copies of the exact accepted source references with
	// an old audit shape and a signed expired-clock fixture. These are historical
	// compatibility inputs, not newly approved evidence or production writes.
	seed := func(expired bool) string {
		t.Helper()
		review := x.packet
		review.Packet.ID = uuid.NewString()
		if expired {
			review.Packet.Expires = time.Now().Add(-time.Hour).Unix()
		}
		if err := f.server.intelEvidence(t.Context(), &review); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(review)
		if err != nil {
			t.Fatal(err)
		}
		if err = f.server.Store.Write(t.Context(), func(tx *sql.Tx) error {
			if _, err := tx.Exec(`INSERT INTO intelligence_versions VALUES(?,?,?,?)`, review.Packet.ID, 1, raw, "legacy:admin"); err != nil {
				return err
			}
			detail := map[string]any{"id": review.Packet.ID, "version": 1, "action": "trial"}
			if expired {
				detail["record_sha256"] = fmt.Sprintf("%x", sha256.Sum256(raw))
			}
			return f.server.Store.Audit(t.Context(), tx, "intelligence_revision", detail)
		}); err != nil {
			t.Fatal(err)
		}
		return review.Packet.ID
	}
	if legacy := readIntelCaseReferences(t, x, x.analyst, seed(false)); legacy.Status != "packet_unbound" || len(legacy.Cases) != 0 {
		t.Fatal("old unbound reference promoted to current", legacy)
	}
	if expired := readIntelCaseReferences(t, x, x.analyst, seed(true)); expired.Status != "packet_expired" || len(expired.Cases) != 0 {
		t.Fatal("expired bound packet returned current references", expired)
	}
	// Modify only a private test database row; the genuine signed record hash
	// remains the authority. A cosmetic field change must also be detected.
	var raw []byte
	if err := f.server.Store.DB.QueryRow(`SELECT record FROM intelligence_versions WHERE id=? AND version=1`, id).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	altered := x.packet
	altered.Packet.Scope = "other"
	corrupt, err := json.Marshal(altered)
	if err != nil {
		t.Fatal(err)
	}
	replace := func(body []byte) {
		t.Helper()
		if err := f.server.Store.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.Exec(`UPDATE intelligence_versions SET record=? WHERE id=? AND version=1`, body, id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	replace(corrupt)
	path := x.url + "?id=" + id
	if result := automationRequest(t, f, "GET", path, x.analyst, nil, 409); !strings.Contains(string(result), "intel_reference_integrity") || strings.Contains(string(result), x.cases[0].ID) {
		t.Fatal("invalid packet was served or leaked case identifier")
	}
	replace(raw)
	if current := readIntelCaseReferences(t, x, x.analyst, id); current.Status != "verified_current" || len(current.Cases) != 2 {
		t.Fatal("original signed packet failed verification", current)
	}
	if err := f.server.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE audit SET hash=? WHERE id=(SELECT min(id) FROM audit WHERE action='case_source_decision')`, strings.Repeat("0", 64))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if result := automationRequest(t, f, "GET", path, x.analyst, nil, 409); !strings.Contains(string(result), "intel_reference_integrity") || strings.Contains(string(result), x.cases[0].ID) {
		t.Fatal("broken audit was served or leaked case identifier")
	}
	t.Log("legacy and expired signed fixtures remained historical, altered packet bytes and corrupt audit chain rejected")
}

func TestIntelligenceCaseReferenceStatusBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("requires local Chrome")
	}
	x := newIntelCaseBindingFixture(t)
	f := x.f
	f.server.ManagedLocal = true
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	runOpsConsole(t, python, intelligenceCaseReferenceConsole, []string{site.URL, x.key, testOperatorPass, x.packet.Packet.ID, x.cases[0].ID, x.cases[1].ID, x.cases[1].Anchor})
}

const intelligenceCaseReferenceConsole = `
import json,os,uuid
from playwright.sync_api import sync_playwright,expect
url,key,password,packet,case_a,case_b,anchor_b=[input() for _ in range(7)]
with sync_playwright() as p:
    browser=p.chromium.launch(executable_path=os.environ.get("SAHARA_UI_CHROMIUM"),downloads_path=os.environ["TEMP"],
        args=["--disable-background-networking","--disable-sync","--no-proxy-server","--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
    page=browser.new_page(viewport={"width":1100,"height":780})
    page.set_default_timeout(8000)
    errors=[]
    page.on("pageerror",lambda e: errors.append(str(e)))
    page.route("**/*",lambda r:r.continue_() if r.request.url.startswith(url+"/") else r.abort())
    page.goto(url)
    page.locator("#token:enabled").fill(key)
    page.locator("#operator-password").fill(password)
    with page.expect_response(lambda r:r.url.endswith('/api/v1/operator/session') and r.request.method=='POST',timeout=15000) as login:
        page.locator("#login-form button").click()
    token=login.value.json()['token']
    page.locator('[data-tab="external-observations"]').click()
    panel=page.locator("#intelligence")
    def open_packet():
        panel.locator('input[placeholder="情报包 UUID"]').fill(packet)
        panel.get_by_role("button",name="按编号查版本").click()
    open_packet()
    expect(panel).to_contain_text("已核对当前案件引用")
    expect(panel).to_contain_text(case_a)
    expect(panel).to_contain_text(case_b)
    response=page.request.post(url+"/api/v1/cases/"+case_a+"/reviews",headers={"Authorization":"Bearer "+token},data={"operation_id":str(uuid.uuid4()),"expected_revision":1,"action":"associate","event_id":anchor_b,"reason":"possible_common_context"})
    assert response.status==200,response.text()
    open_packet()
    expect(panel).to_contain_text("引用核对不完整")
    expect(panel).to_contain_text("未核对通过的案件 1")
    expect(panel).not_to_contain_text(case_a)
    expect(panel).to_contain_text(case_b)
    assert not errors,errors
    browser.close()
`
