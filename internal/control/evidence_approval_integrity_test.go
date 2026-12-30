package control

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func TestEvidenceRequestsVerifiedAcrossEveryResource(t *testing.T) {
	f, ai := aiJournalFixture(t)
	pushApprovalFixture(t, f)
	sessionID, eventID := pushContextFixture(t, f, "198.51.100.47")
	connectionID := uuid.NewString()
	for _, phase := range []string{"connected", "authenticated", "closed"} {
		observation := controlLifecycleObservation(t, f, "198.51.100.63", connectionID, phase)
		if res := f.request(t, "POST", "/internal/v1/interact", f.node, observation); res.Code != 200 {
			t.Fatal("synthetic connection fixture", res.Code)
		}
	}
	key := provisionTestOperator(t, f, operator.Evidence)
	reader := loginTestOperator(t, f, key)
	otherLogin := loginTestOperator(t, f, key)
	reviewer := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Approver))
	const requestPath = "/api/v1/evidence-requests"
	call := func(t *testing.T, want int, method, path, token string, body any) *httptest.ResponseRecorder {
		t.Helper()
		res := f.request(t, method, path, token, body)
		if res.Code != want {
			t.Fatalf("%s %s: %d want %d", method, path, res.Code, want)
		}
		return res
	}
	for _, item := range []struct{ resource, object, path, marker, audit string }{
		{"session", sessionID, "/api/v1/sessions/" + sessionID + "/evidence", eventID, "evidence_accessed"},
		{"source", sessionID, "/api/v1/sessions/" + sessionID + "/source-identity", "198.51.100.47", "source_identity_accessed"},
		{"ssh", connectionID, "/api/v1/ssh-connections/" + connectionID + "/evidence", "198.51.100.63", "ssh_connection_evidence_accessed"},
		{"agent", testApprovalEvent, "/api/v1/agent-events/" + testApprovalEvent + "/evidence", "fixture-observer", "agent_evidence_read"},
		{"ai", ai.EventID, "/api/v1/ai-decoy/events/" + ai.EventID + "/evidence", ai.Excerpt, "ai_decoy_evidence_read"},
	} {
		t.Run(item.resource, func(t *testing.T) {
			deny := func(token string) {
				t.Helper()
				res := call(t, 403, "POST", item.path, token, nil)
				if strings.Contains(res.Body.String(), item.marker) || !strings.Contains(res.Body.String(), "evidence_approval_required") {
					t.Fatal("unapproved content returned")
				}
			}
			deny(reader)
			var grant store.EvidenceRequest
			input := store.AccessInput{Resource: item.resource, Object: item.object, Reason: "triage"}
			res := call(t, 200, "POST", requestPath, reader, input)
			if json.Unmarshal(res.Body.Bytes(), &grant) != nil || grant.State != "pending" || grant.Version != 1 {
				t.Fatal("invalid pending receipt")
			}
			decisionPath := "/api/v1/approvals/evidence/" + grant.ID
			call(t, 200, "POST", decisionPath+"/approve", reviewer, map[string]int{"expected_version": 1})
			deny(otherLogin)
			otherPath := strings.Replace(item.path, item.object, uuid.NewString(), 1)
			if res := call(t, 403, "POST", otherPath, reader, nil); strings.Contains(res.Body.String(), item.marker) {
				t.Fatal("different object read")
			}
			if item.resource == "session" {
				call(t, 403, "POST", "/api/v1/sessions/"+sessionID+"/source-identity", reader, nil)
			}
			// The actual endpoint must complete its independent read audit
			// before exposing the synthetic object's private evidence.
			for _, failure := range []string{"RAISE(ABORT,'fixture')", "RAISE(IGNORE)"} {
				trigger := "CREATE TRIGGER fixture_evidence_write_failure BEFORE INSERT ON audit WHEN NEW.action='" + item.audit + "' BEGIN SELECT " + failure + "; END"
				if _, err := f.server.Store.DB.Exec(trigger); err != nil {
					t.Fatal(err)
				}
				if res := call(t, 503, "POST", item.path, reader, nil); strings.Contains(res.Body.String(), item.marker) {
					t.Fatal("read published after missing audit")
				}
				if _, err := f.server.Store.DB.Exec("DROP TRIGGER fixture_evidence_write_failure"); err != nil {
					t.Fatal(err)
				}
			}
			if res := call(t, 200, "POST", item.path, reader, nil); !strings.Contains(res.Body.String(), item.marker) || res.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("approved private evidence missing")
			}
			var detail string
			if err := f.server.Store.DB.QueryRow("SELECT detail FROM audit WHERE action=? ORDER BY id DESC LIMIT 1", item.audit).Scan(&detail); err != nil || !strings.Contains(detail, grant.ID) || !strings.Contains(detail, "operator:test-evidence") {
				t.Fatal("read is missing independent approval binding", err)
			}
			call(t, 200, "POST", decisionPath+"/revoke", reviewer, map[string]int{"expected_version": 2})
			deny(reader)
		})
	}
	// Leave one real unexpired approval bound to the second session, then
	// end that session and establish a new one for the same account.
	activeInput := store.AccessInput{Resource: "agent", Object: testApprovalEvent, Reason: "triage"}
	var activeGrant store.EvidenceRequest
	if res := call(t, 200, "POST", requestPath, otherLogin, activeInput); json.Unmarshal(res.Body.Bytes(), &activeGrant) != nil {
		t.Fatal("second session request")
	}
	call(t, 200, "POST", "/api/v1/approvals/evidence/"+activeGrant.ID+"/approve", reviewer, map[string]int{"expected_version": 1})
	activePath := "/api/v1/agent-events/" + testApprovalEvent + "/evidence"
	call(t, 200, "POST", activePath, otherLogin, nil)
	call(t, 204, "DELETE", operatorSessionURL, otherLogin, nil)
	call(t, 401, "POST", activePath, otherLogin, nil)
	freshLogin := loginTestOperator(t, f, key)
	call(t, 403, "POST", activePath, freshLogin, nil)
	call(t, 204, "DELETE", operatorSessionURL, reader, nil)
	if res := f.request(t, "GET", requestPath, reader, nil); res.Code != 401 {
		t.Fatal("signed approval survived logout", res.Code)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); !ok || err != nil {
		t.Fatal("invalid resulting audit", err)
	}
}

func TestEvidenceQueueRequiresIndependentAuthority(t *testing.T) {
	f := newControlFixture(t)
	pushApprovalFixture(t, f)
	reader := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Evidence))
	reviewer := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Approver))
	input := store.AccessInput{Resource: "agent", Object: testApprovalEvent, Reason: "triage"}
	const requests = "/api/v1/evidence-requests"
	endpoint := "/api/v1/agent-events/" + testApprovalEvent + "/evidence"
	var grant store.EvidenceRequest
	if res := f.request(t, "POST", requests, reader, input); res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &grant) != nil {
		t.Fatal("request fixture", res.Code)
	}
	decide := "/api/v1/approvals/evidence/" + grant.ID
	var approved store.EvidenceRequest
	if res := f.request(t, "POST", decide+"/approve", reviewer, map[string]int{"expected_version": 1}); res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &approved) != nil {
		t.Fatal("approval fixture", res.Code)
	}
	check := func(code int, path, method, token string, body any) {
		t.Helper()
		res := f.request(t, method, path, token, body)
		if res.Code != code || code != 200 && strings.Contains(res.Body.String(), "fixture-observer") {
			t.Fatalf("%s status %d want %d", path, res.Code, code)
		}
	}
	db := f.server.Store.DB
	// Only temporary, synthetic test storage is perturbed to simulate an
	// independently restored or damaged approval projection.
	if _, err := db.Exec("UPDATE evidence_access_requests SET expires=? WHERE id=?", approved.Expires+1, grant.ID); err != nil {
		t.Fatal(err)
	}
	check(503, endpoint, "POST", reader, nil)
	check(503, requests, "GET", reader, nil)
	check(503, requests, "POST", reader, input)
	check(503, decide+"/revoke", "POST", reviewer, map[string]int{"expected_version": 2})
	if _, err := db.Exec("UPDATE evidence_access_requests SET expires=? WHERE id=?", approved.Expires, grant.ID); err != nil {
		t.Fatal(err)
	}
	check(200, endpoint, "POST", reader, nil)
	var receiptID int
	var signedDetail string
	if err := db.QueryRow(`SELECT id,detail FROM audit WHERE action='evidence_requested' AND json_extract(detail,'$.request.id')=?`, grant.ID).Scan(&receiptID, &signedDetail); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE audit SET detail='{}' WHERE id=?", receiptID); err != nil {
		t.Fatal(err)
	}
	check(503, endpoint, "POST", reader, nil)
	if _, err := db.Exec("UPDATE audit SET detail=? WHERE id=?", signedDetail, receiptID); err != nil {
		t.Fatal(err)
	}
	check(200, endpoint, "POST", reader, nil)
	// A missing active row is distinct from normal expiry and must prevent
	// the queue reporting success or issuing a replacement request.
	if _, err := db.Exec("DELETE FROM evidence_access_requests WHERE id=?", grant.ID); err != nil {
		t.Fatal(err)
	}
	check(503, endpoint, "POST", reader, nil)
	check(503, requests, "GET", reader, nil)
	check(503, requests, "POST", reader, input)
	var count int
	if err := db.QueryRow("SELECT count(*) FROM audit WHERE action='evidence_requested'").Scan(&count); err != nil || count != 1 {
		t.Fatal("duplicate authoritative request", count, err)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); !ok || err != nil {
		t.Fatal("approval chain no longer intact", err)
	}
}

func TestEvidenceReceiptExpiryCanShortenPendingWindow(t *testing.T) {
	f := newControlFixture(t)
	s := f.server.Store
	reader := store.WithActor(t.Context(), "operator:synthetic-reader", "evidence", "reader-fixture")
	reviewer := store.WithActor(t.Context(), "operator:synthetic-reviewer", "approver", "reviewer-fixture")
	at := time.Now().UTC().Truncate(time.Second)
	input := store.AccessInput{Resource: "session", Object: uuid.NewString(), Reason: "triage"}
	first, err := s.RequestEvidenceAccess(reader, input, at.Add(-11*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DecideEvidence(reviewer, first.ID, "approve", 1, at.Add(-11*time.Minute)); err != nil {
		t.Fatal(err)
	}
	second, err := s.RequestEvidenceAccess(reader, input, at)
	if err != nil || second.ID == first.ID || second.State != "pending" {
		t.Fatal("valid expiry did not allow a fresh decision", err)
	}
	if _, err := s.DecideEvidence(reviewer, second.ID, "reject", 1, at); err != nil {
		t.Fatal(err)
	}
	items, err := s.EvidenceRequests(reader, at)
	if err != nil || len(items) != 1 || items[0].ID != second.ID || items[0].State != "rejected" {
		t.Fatal("receipt projection included stale decision", err)
	}
}

func TestEvidenceMutationRequiresRecordedStateAndReceipt(t *testing.T) {
	f := newControlFixture(t)
	s := f.server.Store
	reader := store.WithActor(t.Context(), "operator:synthetic-reader", "evidence", "reader-fixture")
	reviewer := store.WithActor(t.Context(), "operator:synthetic-reviewer", "approver", "reviewer-fixture")
	at := time.Now().UTC().Truncate(time.Second)
	input := store.AccessInput{Resource: "agent", Object: uuid.NewString(), Reason: "triage"}
	exec := func(statement string) {
		t.Helper()
		if _, err := s.DB.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TRIGGER fixture_request_write BEFORE INSERT ON audit WHEN NEW.action='evidence_requested' BEGIN SELECT RAISE(IGNORE); END`)
	if _, err := s.RequestEvidenceAccess(reader, input, at); err == nil {
		t.Fatal("missing request receipt reported success")
	}
	exec("DROP TRIGGER fixture_request_write")
	items, err := s.EvidenceRequests(reader, at)
	if err != nil || len(items) != 0 {
		t.Fatal("request projection committed without receipt", err)
	}
	grant, err := s.RequestEvidenceAccess(reader, input, at)
	if err != nil {
		t.Fatal(err)
	}
	exec(`CREATE TRIGGER fixture_state_write BEFORE UPDATE ON evidence_access_requests BEGIN SELECT RAISE(IGNORE); END`)
	if _, err := s.DecideEvidence(reviewer, grant.ID, "approve", 1, at); err == nil {
		t.Fatal("missing state transition reported success")
	}
	exec("DROP TRIGGER fixture_state_write")
	items, err = s.EvidenceRequests(reader, at)
	if err != nil || len(items) != 1 || items[0].Version != 1 || items[0].State != "pending" {
		t.Fatal("failed transition altered authority", err)
	}
	if _, err := s.DecideEvidence(reviewer, grant.ID, "approve", 1, at); err != nil {
		t.Fatal(err)
	}
	exec(`CREATE TRIGGER fixture_revoke_write BEFORE INSERT ON audit WHEN NEW.action='evidence_revoked' BEGIN SELECT RAISE(IGNORE); END`)
	if _, err := s.DecideEvidence(reviewer, grant.ID, "revoke", 2, at); err == nil {
		t.Fatal("missing revoke receipt reported success")
	}
	exec("DROP TRIGGER fixture_revoke_write")
	items, err = s.EvidenceRequests(reader, at)
	if err != nil || len(items) != 1 || items[0].Version != 2 || items[0].State != "approved" {
		t.Fatal("failed revoke changed authority", err)
	}
	if _, err := s.DecideEvidence(reviewer, grant.ID, "revoke", 2, at); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.VerifyAudit(t.Context()); !ok || err != nil {
		t.Fatal("invalid audit after recovery", err)
	}
}
