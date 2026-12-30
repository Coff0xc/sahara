package control

import (
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/defensereview"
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

	// Exercise the normal management API using a case reconstructed from
	// real retained business fixture observations and encrypted evidence.
	c, deniedID := retainedRegressionCase(t, f)
	bundle, err := f.server.Store.ExportCase(t.Context(), c.ID, key)
	if err != nil {
		t.Fatal(err)
	}
	snap := bundle.Snapshot
	if len(snap.Facts) != 2 || snap.Facts[0].ID != c.Anchor || snap.Facts[1].ID != deniedID || len(snap.Gaps) != 0 {
		t.Fatal("retained source fixture", snap.Facts, snap.Gaps)
	}
	var r defensereview.Regression
	request("POST", path, analyst, map[string]string{"case_id": c.ID, "candidate": "access-control"}, 200, &r)
	if r.Status != "pending" || r.CaseSHA != bundle.Digest || r.CheckSignature(pub) != nil {
		t.Fatal("actual created case regression", r.Status, r.Reasons)
	}
	denial, err := defensereview.NewRegression(bundle, snap.Facts[1].ID, "access-control", uuid.NewString(), r.Events[0], key)
	if err != nil || denial.Controls == nil || len(denial.Controls.Operations) != 2 || denial.Controls.Operations[0].Evidence != c.Anchor ||
		denial.Controls.Operations[1].Evidence != denial.Denial || denial.Verify(t.Context(), bundle, pub) != nil {
		t.Fatal("could not recover denial controls", err, denial.Reasons)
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
	var analysis defensereview.Analysis
	request("GET", detail+"/analysis", auditor, nil, 200, &analysis)
	if !analysis.SourceCurrent || len(analysis.Suggestions) != 1 || analysis.Suggestions[0].Denied != snap.Facts[1].ID ||
		analysis.Suggestions[0].Normal == "" || len(analysis.Policies) != 3 || analysis.Elapsed == nil {
		t.Fatalf("analysis lost signed sources %+v", analysis)
	}
	expected := []map[string]string{{"id": r.ID, "input_sha256": r.InputSHA}}
	var check struct {
		Pass  bool
		Items []liveRegressionBuildCheck
	}
	request("POST", path+"/check", auditor, map[string]any{"entries": expected}, 403, nil)
	request("POST", path+"/check", analyst, map[string]any{"entries": expected}, 200, &check)
	if !check.Pass || len(check.Items) != 1 || check.Items[0].Actual != r.Details[0].SHA || check.Items[0].ArchiveStatus != "unchanged" || check.Items[0].CurrentSource != "matched" {
		t.Fatal("build did not reproduce", check)
	}
	expected[0]["expected_sha256"] = strings.Repeat("e", 64)
	request("POST", path+"/check", analyst, map[string]any{"entries": expected, "max_changed": 1}, 200, &check)
	if check.Pass || check.Items[0].Status != "outdated" {
		t.Fatal("different pinned outcome accepted", check)
	}
	expected[0]["expected_sha256"] = r.Details[0].SHA
	request("POST", path+"/check", analyst, map[string]any{"entries": expected}, 200, &check)
	if !check.Pass || check.Items[0].Expected != r.Details[0].SHA {
		t.Fatal("pinned outcome not checked", check)
	}
	// The final transaction must still see the precise archive that was
	// verified before it began, even when its revision number is unchanged.
	var verifiedRecord string
	if err := f.server.Store.DB.QueryRow("SELECT record FROM defense_regressions WHERE id=?", r.ID).Scan(&verifiedRecord); err != nil {
		t.Fatal(err)
	}
	required, edges := regressionEvidenceReferences(regressionArchive{bundle, r})
	verifiedArchive := regressionCheckedArchive{caseID: r.CaseID, revision: r.Revision, recordSHA: sha256.Sum256([]byte(verifiedRecord)), snapshot: bundle.Snapshot, required: required, edges: edges}
	rollback := errors.New("rollback isolated record replacement fixture")
	if err := f.server.Store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE defense_regressions SET record=record||' ' WHERE id=?", r.ID); err != nil {
			return err
		}
		current := liveRegressionBuildCheck{BuildCheck: defensereview.BuildCheck{ID: r.ID, Status: "unchanged"}, ArchiveStatus: "unchanged"}
		if err := f.server.verifyRegressionCurrent(t.Context(), tx, verifiedArchive, &current); err != nil {
			return err
		}
		if current.Status != "invalid" || current.CurrentSource != "invalid" || current.ArchiveStatus != "unchanged" {
			t.Fatal("same-revision archive replacement accepted", current)
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatal("isolated replacement transaction", err)
	}
	// A locally damaged evidence projection may lose a source without
	// changing the case revision. The frozen archive remains independently
	// reproducible, but the current workflow cannot confirm that source.
	var sealed, decision string
	db := f.server.Store.DB
	if err := db.QueryRow("SELECT sealed FROM event_evidence WHERE event_id=?", deniedID).Scan(&sealed); err != nil || sealed == "" {
		t.Fatal("missing original fixture evidence", err)
	}
	if _, err := db.Exec("UPDATE event_evidence SET sealed='' WHERE event_id=?", deniedID); err != nil {
		t.Fatal(err)
	}
	request("POST", path+"/check", analyst, map[string]any{"entries": expected}, 200, &check)
	if check.Pass || check.Items[0].Status != "insufficient" || check.Items[0].ArchiveStatus != "unchanged" || check.Items[0].CurrentSource != "unavailable" {
		t.Fatal("missing live evidence was accepted", check)
	}
	if _, err := db.Exec("UPDATE event_evidence SET sealed=? WHERE event_id=?", sealed, deniedID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT decision FROM event_risk WHERE event_id=?", deniedID).Scan(&decision); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE event_risk SET decision=json_set(decision,'$.reason','service_unavailable') WHERE event_id=?", deniedID); err != nil {
		t.Fatal(err)
	}
	request("POST", path+"/check", analyst, map[string]any{"entries": expected}, 200, &check)
	if check.Pass || check.Items[0].Status != "outdated" || check.Items[0].ArchiveStatus != "unchanged" || check.Items[0].CurrentSource != "changed" {
		t.Fatal("changed live fact was accepted", check)
	}
	if _, err := db.Exec("UPDATE event_risk SET decision=? WHERE event_id=?", decision, deniedID); err != nil {
		t.Fatal(err)
	}
	request("POST", path+"/check", analyst, map[string]any{"entries": expected}, 200, &check)
	if !check.Pass || check.Items[0].CurrentSource != "matched" {
		t.Fatal("restored authentic source did not match", check)
	}
	setSource := func(revision int) {
		t.Helper()
		if _, err := f.server.Store.DB.ExecContext(t.Context(), "UPDATE investigation_cases SET revision=? WHERE id=?", revision, c.ID); err != nil {
			t.Fatal(err)
		}
	}
	setSource(2)
	analysis = defensereview.Analysis{}
	request("GET", detail+"/analysis", analyst, nil, 200, &analysis)
	if analysis.SourceCurrent || len(analysis.Suggestions) != 0 {
		t.Fatal("stale evidence generated advice")
	}
	expected = append(expected, map[string]string{"id": uuid.NewString(), "input_sha256": r.InputSHA})
	request("POST", path+"/check", analyst, map[string]any{"entries": expected, "max_changed": 2}, 200, &check)
	if check.Pass || len(check.Items) != 2 || check.Items[0].Status != "outdated" || check.Items[1].Status != "missing" {
		t.Fatal("stale or missing accepted", check)
	}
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
	// The actual automatic retention transaction removes the aged business
	// observations without rewriting the case header or archive. Verify
	// the archive independently and reject the current source afterward.
	if removed, err := f.server.Store.Prune(t.Context(), 7); err != nil || removed != 2 {
		t.Fatal("actual retained-source deletion", removed, err)
	}
	request("POST", path+"/check", analyst, map[string]any{"entries": expected[:1]}, 200, &check)
	if check.Pass || check.Items[0].Status != "insufficient" || check.Items[0].ArchiveStatus != "unchanged" || check.Items[0].CurrentSource != "unavailable" {
		t.Fatal("retired source was accepted online", check)
	}
	if offline, err := restored.CheckBuild(t.Context(), frozen, pub); err != nil || offline.Status != "unchanged" {
		t.Fatal("legitimate frozen archive lost offline reproducibility", offline.Status, err)
	}
	if valid, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !valid {
		t.Fatal("invalid audit", err)
	}
	if _, err = f.server.Store.DB.ExecContext(t.Context(), "UPDATE defense_regressions SET revision=revision+1 WHERE id=?", r.ID); err != nil {
		t.Fatal(err)
	}
	request("GET", detail, analyst, nil, 409, nil)
}
