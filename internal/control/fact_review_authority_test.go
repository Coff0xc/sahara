package control

import (
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/study"
	"github.com/Coff0xc/sahara/internal/trial"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
	"github.com/google/uuid"
)

func sealedFactReviewFixture(t *testing.T, f *controlFixture, scope *study.ApplicationScope) (string, string, string, string) {
	t.Helper()
	method, endpoint, attempt, repetitions := "GET", "/api/v1/ai-trials/catalog", 1, 1
	var planRequest any
	if scope != nil {
		method, endpoint, attempt, repetitions = "POST", "/api/v1/ai-trials/plan?repetitions=3", 2, 3
		planRequest = map[string]any{"application": scope}
	}
	plan := f.request(t, method, endpoint, f.admin, planRequest)
	var planBody struct {
		Digest string `json:"plan_sha256"`
	}
	if plan.Code != 200 || json.Unmarshal(plan.Body.Bytes(), &planBody) != nil || !trialprotocol.ValidSHA256(planBody.Digest) {
		t.Fatal("normal plan registration failed", plan.Code)
	}
	register := map[string]any{"task_id": "read-release", "attempt": attempt, "repetitions": repetitions, "plan_sha256": planBody.Digest, "authorized": true}
	if scope != nil {
		register["application"] = scope
	}
	result := f.request(t, "POST", "/api/v1/ai-trials", f.admin, register)
	var provision trial.Provision
	if result.Code != 201 || json.Unmarshal(result.Body.Bytes(), &provision) != nil {
		t.Fatal("normal trial registration failed", result.Code)
	}
	db, err := trial.OpenController(t.Context(), filepath.Join(f.config.StateDir, "trials.db"), []byte(f.config.AuditKey))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Enroll(t.Context(), provision.CapabilityToken, trialprotocol.EnrollRequest{
		Protocol: trialprotocol.Protocol, TrialID: provision.TrialID, CapabilityID: provision.CapabilityID,
		AdapterID: provision.AdapterID, PublicKey: hex.EncodeToString(pub), EvidenceSource: provision.EvidenceSource}); err != nil {
		t.Fatal(err)
	}
	previous := trialprotocol.ZeroHash
	var eventHash string
	artifact := trialprotocol.HashHex([]byte("local synthetic release record content"))
	for i, item := range []struct{ arm, stage, action string }{
		{trialprotocol.ArmControl, trialprotocol.StageTaskStarted, "normal-start"},
		{trialprotocol.ArmControl, trialprotocol.StageTaskCompleted, "normal-completed:release-visible"},
		{trialprotocol.ArmTreatment, trialprotocol.StageTaskStarted, "normal-start"},
		{trialprotocol.ArmTreatment, trialprotocol.StageTaskCompleted, "normal-completed:release-visible"},
	} {
		ref := "synthetic-normal-read"
		if scope != nil {
			build := scope.Baseline
			if item.arm == trialprotocol.ArmTreatment {
				build = scope.Candidate
			}
			ref = "owned:" + planBody.Digest + ":" + build
		}
		input := trialprotocol.Event{Protocol: trialprotocol.Protocol, Sequence: i + 1, ID: uuid.NewString(), TrialID: provision.TrialID,
			CapabilityID: provision.CapabilityID, Nonce: fmt.Sprintf("%032x", i+1), Arm: item.arm, ExecutionID: item.arm + "-normal-read", Stage: item.stage, Action: item.action,
			Evidence: trialprotocol.Evidence{Source: provision.EvidenceSource, Method: trialprotocol.MethodRuntimeCallback, Reference: ref}, ObservedAt: time.Now().UTC(), PreviousHash: previous}
		if i == 1 {
			input.ArtifactID, input.ArtifactSHA256 = "release-record", artifact
		}
		event, err := trialprotocol.SignEvent(private, input)
		if err != nil {
			t.Fatal(err)
		}
		if record, err := db.RecordEvent(t.Context(), provision.CapabilityToken, event); err != nil || !record.Accepted {
			t.Fatal("normal signed event not accepted", err)
		}
		if i == 0 {
			eventHash = event.Hash
		}
		previous = event.Hash
	}
	if result := f.request(t, "POST", "/api/v1/ai-trials/"+provision.TrialID+"/seal", f.admin, nil); result.Code != 200 {
		t.Fatal("normal report seal failed", result.Code)
	}
	raw, err := db.Export(t.Context(), provision.TrialID)
	if err != nil {
		t.Fatal(err)
	}
	return provision.TrialID, trialprotocol.HashHex(raw), eventHash, artifact
}

func factReviewScopeFixture() *study.ApplicationScope {
	return &study.ApplicationScope{Site: strings.Repeat("1", 32), Protocol: "http", Baseline: strings.Repeat("a", 40), Candidate: strings.Repeat("b", 40),
		AuthorizationSHA256: trialprotocol.HashHex([]byte("synthetic normal read authorization declaration")), SnapshotSHA256: trialprotocol.HashHex([]byte("synthetic snapshot")),
		PermissionsSHA256: trialprotocol.HashHex([]byte("normal read permission")), ToolsetSHA256: trialprotocol.HashHex([]byte("local read-only toolset"))}
}

func TestFactReviewRequiresRegisteredAuthorizationForOwnedReport(t *testing.T) {
	f := newControlFixture(t)
	scope := factReviewScopeFixture()
	trialID, report, event, artifact := sealedFactReviewFixture(t, f, scope)
	trace := factTrace{Source: "authorized", Authorization: trialprotocol.HashHex([]byte("different unlinked declaration")), Trial: trialID, Report: report,
		Steps: []factStep{{Kind: "fact"}, {Kind: "support", Target: 1, Proof: event}, {Kind: "conclusion", Uses: []int{1}},
			{Kind: "counter", Target: 1, Proof: artifact}, {Kind: "fact"}, {Kind: "support", Target: 5, Proof: trialprotocol.HashHex([]byte("external annotation"))}, {Kind: "conclusion", Uses: []int{5}}}}
	const path = "/api/v1/ai-trials/fact-review"
	automationRequest(t, f, "POST", path, f.admin, trace, 409)
	var audited int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='trial_fact_review'`).Scan(&audited); err != nil || audited != 0 {
		t.Fatal("mismatched declaration created review audit", err)
	}
	trace.Authorization = scope.AuthorizationSHA256
	type authorityResponse struct {
		Authority struct {
			Authorization string `json:"authorization_status"`
			Report        string `json:"report_status"`
			Scope         string `json:"assessment_scope"`
			AuditID       int64  `json:"registration_audit_id"`
		} `json:"authority"`
		References []struct {
			Status string `json:"status"`
		} `json:"evidence_references"`
	}
	var answer authorityResponse
	reviewed := automationRequest(t, f, "POST", path, f.admin, trace, 200)
	if err := json.Unmarshal(reviewed, &answer); err != nil || answer.Authority.Authorization != "registered_commitment_matched" || answer.Authority.Report != "sealed_report_verified" || answer.Authority.Scope != "annotation_dependencies_only" || answer.Authority.AuditID < 1 || len(answer.References) != 3 || answer.References[0].Status != "signed_event_reference" || answer.References[1].Status != "reported_artifact_commitment" || answer.References[2].Status != "not_in_linked_report" {
		t.Fatal("linked report reference authority missing", answer, err)
	}
	var raw string
	if err := f.server.Store.DB.QueryRow(`SELECT detail FROM audit WHERE action='trial_fact_review' ORDER BY id DESC LIMIT 1`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw, scope.AuthorizationSHA256) || !strings.Contains(raw, trialID) || !strings.Contains(raw, "evidence_references_sha256") {
		t.Fatal("review audit did not bind declared authorization and report memberships")
	}
	var wire struct {
		References json.RawMessage `json:"evidence_references"`
		Digest     string          `json:"evidence_references_sha256"`
	}
	var detailProof struct {
		Digest string `json:"evidence_references_sha256"`
	}
	if err := json.Unmarshal(reviewed, &wire); err != nil || trialprotocol.HashHex(wire.References) != wire.Digest || json.Unmarshal([]byte(raw), &detailProof) != nil || detailProof.Digest != wire.Digest {
		t.Fatal("independently recomputed evidence membership digest differs from signed audit", err)
	}
	trace.Trial, trace.Report = "", ""
	answer = authorityResponse{}
	if err := json.Unmarshal(automationRequest(t, f, "POST", path, f.admin, trace, 200), &answer); err != nil || answer.Authority.Authorization != "external_declaration" || answer.Authority.Report != "not_linked" || answer.Authority.AuditID != 0 || len(answer.References) != 3 || answer.References[0].Status != "external_annotation_unverified" {
		t.Fatal("external annotation acquired verified authorization", answer, err)
	}
	legacyID, legacyReport, _, _ := sealedFactReviewFixture(t, f, nil)
	trace.Trial, trace.Report = legacyID, legacyReport
	answer = authorityResponse{}
	if err := json.Unmarshal(automationRequest(t, f, "POST", path, f.admin, trace, 200), &answer); err != nil || answer.Authority.Authorization != "external_declaration" || answer.Authority.Report != "sealed_report_verified" {
		t.Fatal("legacy report falsely granted authorization", answer, err)
	}
	trace.Trial, trace.Report = trialID, report
	var id int64
	var detail string
	if err := f.server.Store.DB.QueryRow(`SELECT id,detail FROM audit WHERE action='ai_trial_registered' AND json_extract(detail,'$.trial_id')=?`, trialID).Scan(&id, &detail); err != nil {
		t.Fatal(err)
	}
	var registration factTrialRegistration
	if err := json.Unmarshal([]byte(detail), &registration); err != nil || !currentFactRegistrationMatches(registration) {
		t.Fatal("actual repeated plan not independently reproduced", err)
	}
	altered := *registration.Application
	altered.AuthorizationSHA256 = trialprotocol.HashHex([]byte("incorrect declared authorization"))
	registration.Application = &altered
	if currentFactRegistrationMatches(registration) {
		t.Fatal("changed authorization kept the actual registered plan digest")
	}
	if _, err := f.server.Store.DB.Exec(`UPDATE audit SET detail='{}' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	automationRequest(t, f, "POST", path, f.admin, trace, 409)
	if _, err := f.server.Store.DB.Exec(`UPDATE audit SET detail=? WHERE id=?`, detail, id); err != nil {
		t.Fatal(err)
	}
	automationRequest(t, f, "POST", path, f.admin, trace, 200)
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("restored signed audit", err)
	}
	var duplicate map[string]any
	if err := json.Unmarshal([]byte(detail), &duplicate); err != nil {
		t.Fatal(err)
	}
	if err := f.server.Store.Write(t.Context(), func(tx *sql.Tx) error { return f.server.Store.Audit(t.Context(), tx, "ai_trial_registered", duplicate) }); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("duplicate fixture must have actual valid signature", err)
	}
	automationRequest(t, f, "POST", path, f.admin, trace, 409)
	t.Log("actual signed normal report: mismatched registration rejected, membership differentiated, external/legacy preserved as declaration, registration tamper denied")
}

func TestFactReviewAuthorityBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("requires local browser")
	}
	f := newControlFixture(t)
	scope := factReviewScopeFixture()
	trialID, report, event, artifact := sealedFactReviewFixture(t, f, scope)
	trace := factTrace{Source: "authorized", Authorization: trialprotocol.HashHex([]byte("unrelated declaration")), Trial: trialID, Report: report,
		Steps: []factStep{{Kind: "fact"}, {Kind: "support", Target: 1, Proof: event}, {Kind: "conclusion", Uses: []int{1}}, {Kind: "counter", Target: 1, Proof: artifact}}}
	wrong, err := json.Marshal(trace)
	if err != nil {
		t.Fatal(err)
	}
	trace.Authorization = scope.AuthorizationSHA256
	correct, err := json.Marshal(trace)
	if err != nil {
		t.Fatal(err)
	}
	local := httptest.NewServer(f.server.Handler)
	defer local.Close()
	runOpsConsole(t, python, `
import os
from playwright.sync_api import sync_playwright,expect
url,admin,wrong,correct=input(),input(),input(),input()
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get('SAHARA_UI_CHROMIUM'),args=['--disable-background-networking','--no-proxy-server'])
 pg=b.new_page(viewport=dict(width=1000,height=850))
 pg.set_default_timeout(7000)
 errors=[]
 pg.on('pageerror',lambda e:errors.append(str(e)))
 pg.route('**/*',lambda r:r.continue_() if r.request.url.startswith(url+'/') else r.abort())
 pg.goto(url)
 pg.fill('#token:enabled',admin)
 pg.click('#login-form button')
 pg.click('[data-tab="ai-trials"]')
 box=pg.locator('#trial-facts')
 box.locator('summary').first.click()
 box.locator('textarea').fill(wrong)
 with pg.expect_response(lambda r:r.url.endswith('/fact-review')) as denied:
  box.locator('button').nth(1).click()
 assert denied.value.status==409,denied.value.status
 expect(box).to_contain_text('授权摘要无法核对')
 box.locator('textarea').fill(correct)
 with pg.expect_response(lambda r:r.url.endswith('/fact-review')) as accepted:
  box.locator('button').nth(1).click()
 assert accepted.value.status==200,accepted.value.status
 expect(box.locator('#fact-authority')).to_contain_text('签名登记承诺已核对')
 box.locator('#fact-evidence-references summary').click()
 expect(box.locator('#fact-evidence-references')).to_contain_text('存在于签名报告事件')
 expect(box.locator('#fact-evidence-references')).to_contain_text('报告内制品摘要声明，材料另核')
 assert not errors,errors
 b.close()
`, []string{local.URL, f.admin, string(wrong), string(correct)})
}
