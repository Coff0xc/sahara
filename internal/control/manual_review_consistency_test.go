package control

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func TestManualReviewRefusesChangedNormalSensorEvidence(t *testing.T) {
	f := newControlFixture(t)
	event := normalReviewEvidence(t, f, 0)
	var session string
	if err := f.server.Store.DB.QueryRow(`SELECT session_id FROM events WHERE id=?`, event).Scan(&session); err != nil {
		t.Fatal(err)
	}
	heartbeat := func(pending int) error {
		res := f.request(t, "POST", "/internal/v1/heartbeat", f.node, heartbeatInput{SensorID: "edge-01-http", Pending: pending})
		if res.Code != 200 {
			return fmt.Errorf("normal heartbeat returned %d", res.Code)
		}
		var current int
		if err := f.server.Store.DB.QueryRow(`SELECT pending FROM sensors WHERE id='edge-01-http'`).Scan(&current); err != nil || current != pending {
			return fmt.Errorf("normal sensor watermark was not committed: %d, %v", current, err)
		}
		return nil
	}
	if err := heartbeat(0); err != nil {
		t.Fatal(err)
	}
	capture := &manualReceiptCapture{managementRepository: f.server.managementStore(), BeforeCommit: func() error {
		return heartbeat(7)
	}}
	f.server.management = capture
	path := "/api/v1/sessions/" + session + "/review"
	confirmation := map[string]bool{"confirm": true}
	response := f.request(t, "POST", path, f.admin, confirmation)
	var original reviewResult
	if json.Unmarshal(capture.Raw, &original) != nil || original.Pending != 0 || original.Sync != "clear" {
		t.Fatal("initial review did not read the actual normal sensor state")
	}
	var reviews int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='session_reviewed'`).Scan(&reviews); err != nil {
		t.Fatal(err)
	}
	if response.Code != 503 || reviews != 0 {
		t.Fatalf("changed normal sensor evidence returned status=%d signed_reviews=%d", response.Code, reviews)
	}
	capture.BeforeCommit = nil
	result, receipt := verifyManualReceipt(t, f, automationRequest(t, f, "POST", path, f.admin, confirmation, 200), capture)
	if result.Pending != 7 || result.Sync != "pending" || receipt.Source != "deterministic" || receipt.ModelOutcome != "not_requested" {
		t.Fatal("fresh confirmed review did not reflect actual changed sensor evidence")
	}
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='session_reviewed'`).Scan(&reviews); err != nil || reviews != 1 {
		t.Fatal("fresh report was not signed exactly once", reviews, err)
	}
}

func TestManualReviewRetainsOriginalNormalObservationCutoff(t *testing.T) {
	f := newControlFixture(t)
	event := normalReviewEvidence(t, f, 0)
	var session string
	if err := f.server.Store.DB.QueryRow(`SELECT session_id FROM events WHERE id=?`, event).Scan(&session); err != nil {
		t.Fatal(err)
	}
	capture := &manualReceiptCapture{managementRepository: f.server.managementStore(), BeforeCommit: func() error {
		newEvent := normalReviewEvidence(t, f, 0)
		var currentSession string
		if err := f.server.Store.DB.QueryRow(`SELECT session_id FROM events WHERE id=?`, newEvent).Scan(&currentSession); err != nil || currentSession != session {
			return fmt.Errorf("later normal observation was not appended to the same session: %v", err)
		}
		return nil
	}}
	f.server.management = capture
	path := "/api/v1/sessions/" + session + "/review"
	confirmation := map[string]bool{"confirm": true}
	result, receipt := verifyManualReceipt(t, f, automationRequest(t, f, "POST", path, f.admin, confirmation, 200), capture)
	if result.Steps != 1 || result.Retained != 1 || result.Sample != 1 || receipt.ModelOutcome != "not_requested" {
		t.Fatal("new normal observation rewrote the original review cutoff")
	}
	var steps int
	if err := f.server.Store.DB.QueryRow(`SELECT steps FROM sessions WHERE id=?`, session).Scan(&steps); err != nil || steps != 2 {
		t.Fatal("appended event did not actually advance current normal session", steps, err)
	}
}

func TestManualReviewRefusesChangedHumanAssociation(t *testing.T) {
	f := newControlFixture(t)
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	anchor, related := normalReviewEvidence(t, f, 0), normalReviewEvidence(t, f, 1)
	var record casework.Case
	if json.Unmarshal(automationRequest(t, f, "POST", "/api/v1/cases", analyst, map[string]string{"event_id": anchor}, 200), &record) != nil || record.Anchor != anchor {
		t.Fatal("normal evidence case was not created")
	}
	var session string
	if err := f.server.Store.DB.QueryRow(`SELECT session_id FROM events WHERE id=?`, anchor).Scan(&session); err != nil {
		t.Fatal(err)
	}
	change := store.CaseReviewInput{Operation: uuid.NewString(), Expected: record.Revision, Action: "associate", Event: related, Reason: "possible_common_context"}
	capture := &manualReceiptCapture{managementRepository: f.server.managementStore(), BeforeCommit: func() error {
		var receipt casework.Review
		response := f.request(t, "POST", "/api/v1/cases/"+record.ID+"/reviews", analyst, change)
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &receipt) != nil || receipt.ID != change.Operation {
			return fmt.Errorf("authorized human association returned %d without committed receipt", response.Code)
		}
		return nil
	}}
	f.server.management = capture
	path := "/api/v1/sessions/" + session + "/review"
	confirmation := map[string]bool{"confirm": true}
	automationRequest(t, f, "POST", path, f.admin, confirmation, 503)
	var previous reviewResult
	if json.Unmarshal(capture.Raw, &previous) != nil || previous.Manual != 0 {
		t.Fatal("initial report did not read actual absence of a human association")
	}
	var reviews int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='session_reviewed'`).Scan(&reviews); err != nil || reviews != 0 {
		t.Fatal("stale human association view was signed", reviews, err)
	}
	capture.BeforeCommit = nil
	result, receipt := verifyManualReceipt(t, f, automationRequest(t, f, "POST", path, f.admin, confirmation, 200), capture)
	if result.Manual != 1 || receipt.Source != "deterministic" || receipt.ModelOutcome != "not_requested" {
		t.Fatal("fresh review did not reflect the authorized human association")
	}
}
