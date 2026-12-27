package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/insider"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
)

const testApprovalEvent = "0f5cc3e2-0d9a-47b1-88c1-ce7fa2ba2aa1"

func TestStrictEvidencePolicyRequiresNamedUsers(t *testing.T) {
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) {
		cfg.RequireEvidenceApproval = true
		cfg.ApproverToken = strings.Repeat("t", 48)
	})
	for _, path := range []string{
		"/sessions/{id}/report", "/sessions/{id}/source-identity", "/sessions/{id}/evidence",
		"/agent-events/{id}/evidence", "/ai-decoy/events/{id}/evidence", "/ssh-connections/{id}/evidence",
	} {
		resource := "/api/v1" + strings.Replace(path, "{id}", testApprovalEvent, 1)
		result := f.request(t, "POST", resource, f.admin, nil)
		if result.Code != 403 || !strings.Contains(result.Body.String(), "named_evidence_required") {
			t.Fatalf("%s: %d", path, result.Code)
		}
	}
	if res := f.request(t, "GET", "/api/v1/approvals/evidence", f.config.ApproverToken, nil); res.Code != 401 {
		t.Fatal("legacy approval opened personal scope")
	}
	if res := f.request(t, "GET", "/api/v1/approvals", f.config.ApproverToken, nil); res.Code != 200 {
		t.Fatal("legacy notifications approval", res.Code)
	}
	if res := f.request(t, "GET", "/api/v1/overview", f.admin, nil); res.Code != 200 || !strings.Contains(res.Body.String(), `"require_evidence_approval":true`) {
		t.Fatal("overview", res.Code)
	}
}

func pushApprovalFixture(t *testing.T, f *controlFixture) {
	t.Helper()
	sample := insider.Action{EventID: testApprovalEvent, AgentID: "synthetic-client", Principal: "fixture-observer", Action: "read", Resource: "/demo/review.md", ObservedAt: float64(time.Now().Unix())}
	if res := f.request(t, "POST", "/internal/v1/agent-actions", f.node, sample); res.Code != 202 {
		t.Fatal(res.Code, res.Body.String())
	}
}

func TestEvidenceAccessRequiresSeparateSessionBoundApproval(t *testing.T) {
	f := newControlFixture(t)
	pushApprovalFixture(t, f)
	actorKey := provisionTestOperator(t, f, operator.Evidence)
	actor := loginTestOperator(t, f, actorKey)
	second := loginTestOperator(t, f, actorKey)
	reviewer := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Approver))
	endpoint := "/api/v1/agent-events/" + testApprovalEvent + "/evidence"
	call := func(code int, method, path, token string, body any) *httptest.ResponseRecorder {
		t.Helper()
		r := f.request(t, method, path, token, body)
		if r.Code != code {
			t.Fatalf("%s %s got %d want %d", method, path, r.Code, code)
		}
		return r
	}
	denied := call(403, "POST", endpoint, actor, nil)
	if !strings.Contains(denied.Body.String(), "evidence_approval_required") || strings.Contains(denied.Body.String(), "fixture-observer") {
		t.Fatal("approval prompt disclosure")
	}
	call(403, "POST", endpoint, reviewer, nil)
	const requests = "/api/v1/evidence-requests"
	input := store.AccessInput{Resource: "agent", Object: testApprovalEvent, Reason: "triage"}
	call(403, "POST", requests, reviewer, input)
	call(422, "POST", requests, actor, store.AccessInput{Resource: "agent", Object: testApprovalEvent, Reason: "unspecified"})
	var grant store.EvidenceRequest
	if err := json.Unmarshal(call(200, "POST", requests, actor, input).Body.Bytes(), &grant); err != nil || grant.Version != 1 || grant.State != "pending" || grant.ID == "" {
		t.Fatal("invalid request", err)
	}
	if !strings.Contains(call(200, "POST", requests, actor, input).Body.String(), grant.ID) {
		t.Fatal("non-idempotent request")
	}
	if strings.Contains(call(200, "GET", requests, second, nil).Body.String(), grant.ID) {
		t.Fatal("approval leaked to another login")
	}
	const approvals = "/api/v1/approvals/evidence"
	if !strings.Contains(call(200, "GET", approvals, reviewer, nil).Body.String(), grant.ID) {
		t.Fatal("missing approval")
	}
	decide := approvals + "/" + grant.ID
	version := map[string]int{"expected_version": 1}
	call(403, "POST", decide+"/approve", actor, version)
	call(200, "POST", decide+"/approve", reviewer, version)
	call(409, "POST", decide+"/reject", reviewer, version)
	call(403, "POST", endpoint, second, nil)
	call(403, "POST", "/api/v1/sessions/"+testApprovalEvent+"/source-identity", actor, nil)
	if !strings.Contains(call(200, "POST", endpoint, actor, nil).Body.String(), "fixture-observer") {
		t.Fatal("approved evidence missing")
	}
	var detail string
	if err := f.server.Store.DB.QueryRow("SELECT detail FROM audit WHERE action='agent_evidence_read' ORDER BY id DESC LIMIT 1").Scan(&detail); err != nil || !strings.Contains(detail, grant.ID) || !strings.Contains(detail, "operator:test-evidence") {
		t.Fatal("incomplete read receipt", err)
	}
	call(200, "POST", decide+"/revoke", reviewer, map[string]int{"expected_version": 2})
	call(403, "POST", endpoint, actor, nil)
	call(200, "POST", endpoint, f.admin, nil)
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal(ok, err)
	}
}
func TestEvidenceExpiryAndConcurrentRevocation(t *testing.T) {
	f := newControlFixture(t)
	db := f.server.Store
	actor := store.WithActor(t.Context(), "operator:researcher", "evidence", "fixture-ref")
	reviewer := store.WithActor(t.Context(), "operator:reviewer", "approver", "reviewer-ref")
	item := store.AccessInput{Resource: "session", Object: testApprovalEvent, Reason: "integrity_check"}
	now := time.Now().UTC().Truncate(time.Second)
	a, err := db.RequestEvidenceAccess(actor, item, now.Add(-20*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.DecideEvidence(reviewer, a.ID, "approve", 1, now); !errors.Is(err, store.ErrStateConflict) {
		t.Fatal(err)
	}
	a, err = db.RequestEvidenceAccess(actor, item, now.Add(-12*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.DecideEvidence(reviewer, a.ID, "approve", 1, now.Add(-11*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := db.CheckEvidenceAccess(actor, item.Resource, item.Object); !errors.Is(err, store.ErrEvidenceApproval) {
		t.Fatal("expired grant", err)
	}
	a, err = db.RequestEvidenceAccess(actor, item, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.DecideEvidence(reviewer, a.ID, "approve", 1, now); err != nil {
		t.Fatal(err)
	}
	if err := db.CheckEvidenceAccess(actor, item.Resource, item.Object); err != nil {
		t.Fatal(err)
	}
	// Simulate a revocation committed between admission and the read's audit transaction.
	if _, err := db.DecideEvidence(reviewer, a.ID, "revoke", 2, now); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(actor, func(tx *sql.Tx) error {
		return db.Audit(actor, tx, "evidence_accessed", map[string]any{"session_id": item.Object})
	}); !errors.Is(err, store.ErrEvidenceApproval) {
		t.Fatal("lost revocation", err)
	}
}
func TestEvidenceApprovalConsole(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON to run the evidence console browser test")
	}
	f := newControlFixture(t)
	pushApprovalFixture(t, f)
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	cmd := exec.CommandContext(t.Context(), python, "-B", "testdata/evidence_approval_console.py")
	cmd.Stdin = strings.NewReader(strings.Join([]string{hub.URL, testOperatorPass, provisionTestOperator(t, f, operator.Evidence), provisionTestOperator(t, f, operator.Approver)}, "\n") + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("evidence console: %v\n%s", err, out)
	}
}
