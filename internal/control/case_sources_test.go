package control

import (
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/defensereview"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/siemimport"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func TestCaseSourceRegressionRequiresVerifiedArchivedCase(t *testing.T) {
	f := newControlFixture(t)
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	f.server.caseSigningKey = key
	c, _ := retainedRegressionCase(t, f)
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	approver := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Approver))
	auditor := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Auditor))
	request := func(method, path, token string, input any, want int) []byte {
		t.Helper()
		response := f.request(t, method, path, token, input)
		if response.Code != want {
			t.Fatalf("%s %s returned %d, expected %d", method, path, response.Code, want)
		}
		return response.Body.Bytes()
	}
	const regressionPath = "/api/v1/defense-regressions"
	var report defensereview.Regression
	if err := json.Unmarshal(request("POST", regressionPath, analyst, map[string]string{"case_id": c.ID, "candidate": "access-control"}, 200), &report); err != nil || report.Status != "pending" {
		t.Fatal("actual retained regression creation", err, report.Status)
	}
	for _, decision := range []struct{ token, action string }{{approver, "approve"}, {analyst, "run"}, {auditor, "verify"}, {approver, "signoff"}} {
		raw := request("POST", regressionPath+"/"+report.ID, decision.token, map[string]any{"action": decision.action, "revision": report.Revision}, 200)
		if err := json.Unmarshal(raw, &report); err != nil {
			t.Fatal(err)
		}
	}
	if report.Status != "signed" || report.Verdict != "pass" {
		t.Fatal("normal signing sequence did not complete", report.Status, report.Verdict)
	}
	path := "/api/v1/cases/" + c.ID + "/sources"
	decision := store.SourceDecision{Operation: uuid.NewString(), Revision: c.Revision, Action: "associate", Event: report.Selected, Kind: "regression", Record: report.ID, Digest: report.InputSHA}
	request("POST", path, analyst, decision, 201)
	request("GET", path, auditor, nil, 403)
	check := func(wants ...string) {
		t.Helper()
		var history struct {
			Items []store.SourceReceipt `json:"items"`
		}
		if err := json.Unmarshal(request("GET", path, analyst, nil, 200), &history); err != nil || len(history.Items) != len(wants) {
			t.Fatal("invalid source history", err)
		}
		for i, state := range wants {
			if history.Items[i].State != state {
				t.Fatal("incorrect source authenticity state", history.Items[i].State, state)
			}
		}
	}
	check("signed_input_verified")
	// Isolate a damaged stored archive in this synthetic local test. The
	// signed report and its original commitment have not changed; only the
	// archived normalized case content has been damaged.
	var original string
	if err := f.server.Store.DB.QueryRow("SELECT record FROM defense_regressions WHERE id=?", report.ID).Scan(&original); err != nil {
		t.Fatal(err)
	}
	var archive regressionArchive
	if err := json.Unmarshal([]byte(original), &archive); err != nil || len(archive.Case.Snapshot.Facts) == 0 {
		t.Fatal("original archive unavailable", err)
	}
	archive.Case.Snapshot.Facts[0].Received++
	changed, err := json.Marshal(archive)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.server.Store.DB.Exec("UPDATE defense_regressions SET record=? WHERE id=?", string(changed), report.ID); err != nil {
		t.Fatal(err)
	}
	check("regression_unavailable")
	bad := decision
	bad.Operation = uuid.NewString()
	if raw := request("POST", path, analyst, bad, 409); !strings.Contains(string(raw), "source_not_verified") {
		t.Fatal("unverified archived case did not stop the source assertion")
	}
	// A reviewer can withdraw the reference even if its archive is no
	// longer verifiable. Restoring the authentic source cannot revive it.
	withdraw := store.SourceDecision{Operation: uuid.NewString(), Revision: c.Revision, Action: "withdraw", Withdraws: decision.Operation}
	request("POST", path, analyst, withdraw, 201)
	check("withdrawal", "withdrawn")
	if _, err := f.server.Store.DB.Exec("UPDATE defense_regressions SET record=? WHERE id=?", original, report.ID); err != nil {
		t.Fatal(err)
	}
	check("withdrawal", "withdrawn")
	if valid, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !valid {
		t.Fatal("source audit invalid", err)
	}
}

func TestCaseSourcesRetainedConflictPrunedAndWithdrawn(t *testing.T) {
	f := newControlFixture(t)
	c := queueCase(t, f)
	path := "/api/v1/cases/" + c.ID + "/sources"
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	auditor := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Auditor))
	request := func(method, url, token string, body any, status int) []byte {
		t.Helper()
		response := f.request(t, method, url, token, body)
		if response.Code != status {
			t.Fatalf("%s %s returned %d, expected %d: %s", method, url, response.Code, status, response.Body.String())
		}
		return response.Body.Bytes()
	}
	request("GET", path, auditor, nil, 403)
	request("POST", path, f.admin, nil, 401)
	request("GET", path+"?limit=51", analyst, nil, 422)
	now := time.Now()
	batch := siemimport.Batch{Version: 1, Source: obsSource, Authorization: obsAuth, First: 1, Through: 1, Events: []siemimport.Event{{ID: obsEvent, Sequence: 1, Observed: now, Protocol: "http", Outcome: "success"}}}
	request("POST", externalBase+"/import?source="+obsSource+"&authorization="+obsAuth+"&approved=true", f.admin, batch, 201)
	ref, err := siemimport.Lookup(t.Context(), f.server.externalDirectory(), obsSource, obsEvent)
	if err != nil {
		t.Fatal(err)
	}
	d := store.SourceDecision{Operation: uuid.NewString(), Revision: c.Revision, Action: "associate", Event: c.Anchor, Kind: "external_observation", Source: obsSource, Record: obsEvent, Digest: ref.Receipt.SHA256}
	bad := d
	bad.Event = uuid.NewString()
	request("POST", path, analyst, bad, 409)
	bad = d
	bad.Revision++
	request("POST", path, analyst, bad, 409)
	bad = d
	bad.Digest = strings.Repeat("1", 64)
	request("POST", path, analyst, bad, 409)
	request("POST", path, analyst, d, 201)
	request("POST", path, analyst, d, 409)
	bad = d
	bad.Operation = uuid.NewString()
	request("POST", path, analyst, bad, 409)
	check := func(offset int, state string) {
		t.Helper()
		var page struct {
			Items []store.SourceReceipt `json:"items"`
			Valid bool                  `json:"audit_valid"`
		}
		url := path + "?limit=1"
		if offset != 0 {
			url += "&offset=1"
		}
		raw := request("GET", url, analyst, nil, 200)
		if json.Unmarshal(raw, &page) != nil || !page.Valid || len(page.Items) != 1 || page.Items[0].State != state || page.Items[0].Actor != "operator:test-analyst" || len(page.Items[0].Hash) != 64 || page.Items[0].At == 0 {
			t.Fatalf("wanted %s, got %s", state, raw)
		}
	}
	check(0, "retained_digest_verified")
	if _, err := f.server.pruneExternal(t.Context(), now.AddDate(0, 0, f.config.RetentionDays+1)); err != nil {
		t.Fatal(err)
	}
	check(0, "retention_pruned")
	withdraw := store.SourceDecision{Operation: uuid.NewString(), Revision: c.Revision, Action: "withdraw", Withdraws: d.Operation}
	request("POST", path, analyst, withdraw, 201)
	check(0, "withdrawal")
	check(1, "withdrawn")
	request("POST", path, analyst, withdraw, 409)
	analysis := casework.AnalysisReport{Format: "sahara-static-analysis-v1", ID: uuid.NewString(), Case: c.ID, Event: c.Anchor, Analyst: uuid.NewString(), Sample: strings.Repeat("2", 64), At: now.UnixMilli(), Result: "benign"}
	sample := store.SourceDecision{Operation: uuid.NewString(), Revision: c.Revision, Action: "associate", Event: c.Anchor, Kind: "sample_analysis", Record: analysis.ID, Source: analysis.Analyst, Digest: analysis.Sample, Analysis: &analysis}
	analysis.Case = uuid.NewString()
	request("POST", path, analyst, sample, 422)
	analysis.Case = c.ID
	request("POST", path, analyst, sample, 201)
	check(0, "custody_unverified")
	bad = store.SourceDecision{Operation: uuid.NewString(), Revision: c.Revision, Action: "associate", Event: c.Anchor, Kind: "trial_report", Record: uuid.NewString(), Digest: strings.Repeat("0", 64)}
	request("POST", path, analyst, bad, 403)
	var conflicts int
	if err := f.server.Store.DB.QueryRow("SELECT count(*) FROM audit WHERE action='case_source_conflict' AND json_extract(detail,'$.case_id')=?", c.ID).Scan(&conflicts); err != nil || conflicts != 6 {
		t.Fatal("missing conflict audit", conflicts, err)
	}
	if _, err := f.server.Store.DB.Exec("UPDATE audit SET hash='invalid' WHERE action='case_source_decision'"); err != nil {
		t.Fatal(err)
	}
	request("GET", path, analyst, nil, 409)
}
