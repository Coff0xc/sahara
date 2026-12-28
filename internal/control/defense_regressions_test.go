package control

import (
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/defensereview"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func TestDefenseRegressionsAPI(t *testing.T) {
	f := newControlFixture(t)
	c := queueCase(t, f)
	const path = "/api/v1/defense-regressions"
	request := func(method, url, token string, input any, status int, out any) {
		t.Helper()
		response := f.request(t, method, url, token, input)
		if response.Code != status {
			t.Fatalf("%s %s: got %d want %d %s", method, url, response.Code, status, response.Body.String())
		}
		if status == 200 && response.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("cacheable result")
		}
		if out != nil && json.Unmarshal(response.Body.Bytes(), out) != nil {
			t.Fatal("invalid JSON")
		}
	}
	var list struct {
		Items   []defensereview.Summary `json:"items"`
		Signing bool                    `json:"signing_available"`
	}
	f.server.caseSigningKey = nil
	request("GET", path, f.admin, nil, 200, &list)
	if list.Signing || len(list.Items) > 0 {
		t.Fatal("missing signer reported ready")
	}
	request("POST", path, f.admin, map[string]string{"case_id": c.ID}, 503, nil)
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	f.server.caseSigningKey = key
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	approver := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Approver))
	auditor := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Auditor))
	request("GET", path, f.node, nil, 401, nil)
	request("GET", path+"?limit=500", analyst, nil, 422, nil)
	request("POST", path, approver, map[string]string{"case_id": c.ID}, 403, nil)
	request("POST", path, analyst, map[string]string{"case_id": c.ID, "candidate": "unsupported"}, 422, nil)
	var gap defensereview.Regression
	request("POST", path, analyst, map[string]string{"case_id": c.ID}, 200, &gap)
	if gap.Status != "unknown" || gap.CaseID != c.ID || gap.CheckSignature(pub) != nil {
		t.Fatal("unexpected gap record", gap.Status)
	}
	var duplicate defensereview.Regression
	request("POST", path, analyst, map[string]string{"case_id": c.ID, "candidate": "access-control", "event_id": c.Anchor}, 200, &duplicate)
	if duplicate.ID != gap.ID || duplicate.Revision != gap.Revision {
		t.Fatal("duplicate task")
	}
	request("POST", path+"/"+gap.ID, approver, map[string]any{"action": "approve", "revision": 1}, 409, nil)
	request("GET", path+"?case_id="+c.ID, analyst, nil, 200, &list)
	if !list.Signing || len(list.Items) != 1 || list.Items[0].ID != gap.ID {
		t.Fatal("queue lookup", list)
	}

	// Supply a known, signed two-revision business fixture for the positive
	// path without depending on a running scenario or external endpoint.
	first := casework.BusinessProof{Site: "northwind", Asset: "asset-index", Generation: 1, Revision: 1, State: "approved",
		InventorySHA256: strings.Repeat("a", 64), SourceEvent: strings.Repeat("b", 64), EffectiveMS: 1000, SnapshotMS: 1000, ReplyStatus: 200}
	second := first
	second.SourceEvent, second.PreviousRevision, second.Revision = strings.Repeat("c", 64), first.SourceEvent, 2
	second.EffectiveMS, second.SnapshotMS, second.ReplyStatus = 2000, 2000, 403
	session := uuid.NewString()
	snap := casework.Snapshot{Case: c, Facts: []casework.Fact{
		{ID: c.Anchor, Session: session, Protocol: "http", Sequence: 1, Received: 1000, Action: job.Open, ScenarioVersion: "artifact-search@1", Business: &first},
		{ID: uuid.NewString(), Session: session, Protocol: "http", Sequence: 2, Received: 2000, Action: job.Submit, ScenarioVersion: "artifact-search@1", Business: &second, Decision: "validated_write_denied"},
	}}
	snap.Findings = casework.Evaluate(snap.Facts, nil, nil)
	bundle, err := casework.Sign(snap, key)
	if err != nil {
		t.Fatal(err)
	}
	r, err := defensereview.NewRegression(bundle, "", "access-control", uuid.NewString(), defensereview.Decision{
		Actor: "operator:test-analyst", Role: operator.Analyst, Action: "create", At: 1}, key)
	if err != nil || r.Status != "pending" {
		t.Fatal(err, r.Status, r.Reasons)
	}
	if err = f.server.saveRegression(t.Context(), &regressionArchive{bundle, r}); err != nil {
		t.Fatal(err)
	}
	detail := path + "/" + r.ID
	reference := store.SourceDecision{Action: "associate", Operation: uuid.NewString(), Revision: c.Revision, Kind: "regression", Event: r.Selected, Record: r.ID, Digest: r.InputSHA}
	request("POST", "/api/v1/cases/"+c.ID+"/sources", analyst, reference, 201, nil)
	if state := f.server.sourceState(t.Context(), c, reference); state != "signed_input_verified" {
		t.Fatal(state)
	}
	request("GET", detail+"/case", analyst, nil, 403, nil)
	var frozen casework.Bundle
	request("GET", detail+"/case", f.admin, nil, 200, &frozen)
	if frozen.Digest != r.CaseSHA {
		t.Fatal("wrong frozen case")
	}
	change := func(token, action string, revision, status int) {
		t.Helper()
		payload := map[string]any{"action": action, "revision": revision}
		if action == "release" {
			payload["release_id"] = uuid.NewString()
		}
		if action == "followup" {
			payload["observation"] = "confirmed"
		}
		var result defensereview.Regression
		request("POST", detail, token, payload, status, &result)
		if status == 200 {
			if result.Revision != revision+1 || result.CheckSignature(pub) != nil {
				t.Fatal("unsigned transition", action)
			}
			r = result
		}
	}
	change(analyst, "approve", 1, 403)
	change(f.admin, "approve", 1, 403)
	change(approver, "approve", 1, 200)
	change(analyst, "run", 1, 409)
	change(auditor, "run", 2, 403)
	change(analyst, "run", 2, 200)
	change(auditor, "verify", 3, 200)
	change(approver, "signoff", 4, 200)
	setSource := func(revision int) {
		t.Helper()
		if _, err := f.server.Store.DB.ExecContext(t.Context(), "UPDATE investigation_cases SET revision=? WHERE id=?", revision, c.ID); err != nil {
			t.Fatal(err)
		}
	}
	setSource(2)
	change(approver, "release", 5, 409)
	change(analyst, "run", 5, 409)
	setSource(1)
	change(approver, "release", 5, 200)
	change(analyst, "followup", 6, 200)
	var restored defensereview.Regression
	request("GET", detail, approver, nil, 200, &restored)
	if restored.Status != "reviewed" || restored.Verdict != "pass" || restored.Verify(t.Context(), frozen, pub) != nil {
		t.Fatal("verification failed")
	}
	if valid, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !valid {
		t.Fatal("invalid audit", err)
	}
	if _, err = f.server.Store.DB.ExecContext(t.Context(), "UPDATE defense_regressions SET revision=revision+1 WHERE id=?", r.ID); err != nil {
		t.Fatal(err)
	}
	request("GET", detail, analyst, nil, 409, nil)
}
