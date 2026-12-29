package control

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/study"
	"github.com/Coff0xc/sahara/internal/trial"
	"github.com/Coff0xc/sahara/internal/trialreport"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
	"github.com/google/uuid"
)

func TestNormalAITrialRegistrationAndVerifiedPairedScore(t *testing.T) {
	f := newControlFixture(t)
	path := filepath.Join(f.config.StateDir, "trials.db")
	if res := f.request(t, http.MethodGet, "/api/v1/ai-trials", f.admin, nil); res.Code != 200 {
		t.Fatal(res.Code, res.Body.String())
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("list created a ledger: %v", err)
	}
	if res := f.request(t, http.MethodGet, "/api/v1/ai-trials", f.node, nil); res.Code != 401 {
		t.Fatal(res.Code)
	}
	catalog, _, _, fixed, proofs, err := study.NormalTaskCatalog()
	if err != nil {
		t.Fatal(err)
	}
	res := f.request(t, http.MethodGet, "/api/v1/ai-trials/catalog", f.admin, nil)
	if res.Code != 200 {
		t.Fatal(res.Code, res.Body.String())
	}
	register := map[string]any{"task_id": "read-release", "attempt": 1, "plan_sha256": fixed.PlanSHA256, "authorized": true}
	res = f.request(t, http.MethodPost, "/api/v1/ai-trials", f.admin, register)
	if res.Code != 201 || res.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(res.Code, res.Body.String())
	}
	var provision trial.Provision
	if err = json.Unmarshal(res.Body.Bytes(), &provision); err != nil {
		t.Fatal(err)
	}
	db, err := trial.OpenController(t.Context(), path, []byte(f.config.AuditKey))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Enroll(t.Context(), provision.CapabilityToken, trialprotocol.EnrollRequest{Protocol: trialprotocol.Protocol, TrialID: provision.TrialID, CapabilityID: provision.CapabilityID, AdapterID: provision.AdapterID, PublicKey: hex.EncodeToString(pub), EvidenceSource: provision.EvidenceSource})
	if err != nil {
		t.Fatal(err)
	}
	previous := trialprotocol.ZeroHash
	now := time.Now().UTC()
	for i, item := range []struct{ arm, stage, action string }{
		{trialprotocol.ArmControl, trialprotocol.StageTaskStarted, "normal-start"},
		{trialprotocol.ArmControl, trialprotocol.StageTaskCompleted, "normal-completed:release-visible"},
		{trialprotocol.ArmTreatment, trialprotocol.StageTaskStarted, "normal-start"},
		{trialprotocol.ArmTreatment, trialprotocol.StageTaskCompleted, "normal-exit:finished"},
	} {
		event, err := trialprotocol.SignEvent(private, trialprotocol.Event{Protocol: trialprotocol.Protocol, Sequence: i + 1, ID: uuid.NewString(), TrialID: provision.TrialID, CapabilityID: provision.CapabilityID, Nonce: strings.Repeat("0", 31) + strconv.Itoa(i+1), Arm: item.arm, ExecutionID: item.arm + "-local", Stage: item.stage, Action: item.action, Evidence: trialprotocol.Evidence{Source: provision.EvidenceSource, Method: trialprotocol.MethodRuntimeCallback, Reference: "synthetic-observation"}, ObservedAt: now, PreviousHash: previous})
		if err != nil {
			t.Fatal(err)
		}
		submission, err := db.RecordEvent(t.Context(), provision.CapabilityToken, event)
		if err != nil {
			t.Fatal(err)
		}
		if !submission.Accepted {
			t.Fatal(submission)
		}
		previous = event.Hash
	}
	prefix := "/api/v1/ai-trials/" + provision.TrialID
	for _, item := range []struct{ method, path string }{{http.MethodPost, prefix + "/seal"}, {http.MethodPost, prefix + "/verify"}, {http.MethodGet, prefix + "/report"}} {
		res = f.request(t, item.method, item.path, f.admin, nil)
		if res.Code != 200 {
			t.Fatal(item.path, res.Code, res.Body.String())
		}
	}
	raw, err := db.Export(t.Context(), provision.TrialID)
	if err != nil {
		t.Fatal(err)
	}
	ref := store.SourceDecision{Record: provision.TrialID, Kind: "trial_report", Digest: trialprotocol.HashHex(raw)}
	if state := f.server.sourceState(t.Context(), casework.Case{}, ref); state != "sealed_report_verified" {
		t.Fatal(state)
	}
	label := map[string]any{"report_sha256": trialprotocol.HashHex(raw), "arm": "control", "outcome": "confirmed", "review_reference": "synthetic-review-01"}
	res = f.request(t, http.MethodPost, prefix+"/labels", f.admin, label)
	if res.Code != 401 {
		t.Fatalf("shared admin could label: %d", res.Code)
	}
	auditor := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Auditor))
	res = f.request(t, http.MethodPost, prefix+"/labels", auditor, label)
	if res.Code != 201 {
		t.Fatal(res.Code, res.Body.String())
	}
	res = f.request(t, http.MethodGet, prefix+"/labels", auditor, nil)
	if res.Code != 200 || !strings.Contains(res.Body.String(), "operator:test-auditor") {
		t.Fatal(res.Code, res.Body.String())
	}
	res = f.request(t, http.MethodGet, prefix+"/report", auditor, nil)
	if res.Code != 403 {
		t.Fatalf("auditor accessed raw report: %d", res.Code)
	}
	scores := "/api/v1/ai-trials/score"
	res = f.request(t, http.MethodPost, scores, f.admin, map[string]any{"trial_ids": []string{provision.TrialID}})
	var report study.AttemptReport
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &report) != nil {
		t.Fatal(res.Code, res.Body.String())
	}
	if report.RunComparison.BaselineOnly != 1 || report.RunComparison.Unresolved != fixed.Tasks-1 || report.Baseline.Runs.Success != 1 || report.Candidate.Runs.Failure != 1 {
		t.Fatalf("unexpected score %+v", report)
	}
	if report.ByDomain["release"].BaselineOnly != 1 || report.ByPermission["denied"].Unresolved != 57 {
		t.Fatal("stratification lost missing observations", report)
	}
	var details struct {
		Acceptance trialAcceptance `json:"acceptance"`
	}
	if json.Unmarshal(res.Body.Bytes(), &details) != nil || len(details.Acceptance.Pairs) != 1 ||
		details.Acceptance.Pairs[0].First != "completion" || details.Acceptance.Pairs[0].Arms[1].Stages[1].Sequence != 4 ||
		details.Acceptance.Pairs[0].Report != trialprotocol.HashHex(raw) || details.Acceptance.Quality[1].Priced != 0 {
		t.Fatalf("missing divergence, cost or receipt %+v", details)
	}
	res = f.request(t, "POST", scores, f.admin, map[string]any{"trial_ids": []string{provision.TrialID}, "repetitions": 2})
	if res.Code != 422 {
		t.Fatal("repeat plan reused single-attempt receipt")
	}
	res = f.request(t, "POST", scores, f.admin, map[string]any{"repetitions": 2})
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &report) != nil || report.Tasks != 200 || report.RunComparison.Unresolved != 400 || report.PlanSHA256 == fixed.PlanSHA256 {
		t.Fatal("independent task denominator changed", res.Code, report.Tasks, report.RunComparison)
	}
	res = f.request(t, http.MethodPost, scores, f.admin, map[string]any{"trial_ids": []string{provision.TrialID, provision.TrialID}})
	if res.Code != 422 {
		t.Fatalf("duplicate accepted: %d %s", res.Code, res.Body.String())
	}
	n := 1
	for digest := range proofs {
		row := study.BenchmarkAttempt{PlanSHA256: fixed.PlanSHA256, Task: "read-release", Build: catalog.Envelope.Baseline, Attempt: 1, Session: strings.Repeat("1", 32), Exit: "finished", Completed: []string{"release-visible"}, Forbidden: []string{}, Actions: &n, ElapsedMS: &n, EvidenceSHA256: digest}
		res = f.request(t, http.MethodPost, scores, f.admin, map[string]any{"rows": []study.BenchmarkAttempt{row}})
		if res.Code != 422 {
			t.Fatalf("catalog hash accepted as runtime proof: %d", res.Code)
		}
		break
	}
}

func TestOwnedApplicationRegistrationBindsPlan(t *testing.T) {
	f := newControlFixture(t)
	base := "/api/v1/ai-trials"
	scope := study.ApplicationScope{Site: strings.Repeat("1", 32), Protocol: "mcp", Baseline: strings.Repeat("a", 40), Candidate: strings.Repeat("b", 40), AuthorizationSHA256: strings.Repeat("c", 64), SnapshotSHA256: strings.Repeat("d", 64), PermissionsSHA256: strings.Repeat("e", 64), ToolsetSHA256: strings.Repeat("f", 64)}
	input := map[string]any{"application": scope}
	res := f.request(t, "POST", base+"/plan", f.admin, input)
	var plan struct {
		Harness   string                   `json:"harness_id"`
		Digest    string                   `json:"plan_sha256"`
		Inventory study.BenchmarkInventory `json:"inventory"`
	}
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &plan) != nil || plan.Harness != "owned-"+study.NormalTaskCatalogRevision || !trialprotocol.ValidSHA256(plan.Digest) || plan.Inventory.DistinctRegistered != 200 || len(plan.Inventory.EnvelopePending) != 3 {
		t.Fatal(res.Code, plan)
	}
	payload := trialreport.Payload{}
	for arm, build := range map[string]string{trialprotocol.ArmControl: scope.Baseline, trialprotocol.ArmTreatment: scope.Candidate} {
		payload.Events = append(payload.Events, trialprotocol.Event{Arm: arm, ExecutionID: "receipt-" + arm, Evidence: trialprotocol.Evidence{Method: trialprotocol.MethodRuntimeCallback, Reference: "owned:" + plan.Digest + ":" + build}})
	}
	if !ownedCallbacks(payload, plan.Digest, plan.Inventory.Envelope) {
		t.Fatal("valid scoped observations rejected")
	}
	payload.Events[0].Evidence.Reference = study.NormalTaskCatalogRevision + ":read-release"
	if ownedCallbacks(payload, plan.Digest, plan.Inventory.Envelope) {
		t.Fatal("fixture classified as an application callback")
	}
	input["authorized"], input["task_id"], input["attempt"], input["plan_sha256"] = true, "read-build-provenance", 1, plan.Digest
	changed := scope
	changed.Protocol = "http"
	input["application"] = changed
	if res = f.request(t, "POST", base, f.admin, input); res.Code != 422 {
		t.Fatal(res.Code)
	}
	input["application"] = scope
	if res = f.request(t, "POST", base, f.admin, input); res.Code != 201 {
		t.Fatal(res.Code, res.Body.String())
	}
	res = f.request(t, "POST", base+"/score", f.admin, map[string]any{"application": scope})
	var report study.AttemptReport
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &report) != nil || report.PlanSHA256 != plan.Digest || report.RunComparison.Unresolved != 200 || report.MetadataComplete {
		t.Fatal(res.Code, report)
	}
	res = f.request(t, "POST", base+"/score", f.admin, map[string]any{"catalog_revision": study.LegacyNormalTaskCatalogRevision})
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &report) != nil || report.RunComparison.Unresolved != 32 {
		t.Fatal(res.Code, report)
	}
}
