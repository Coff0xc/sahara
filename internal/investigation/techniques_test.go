package investigation

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/model"
)

func TestTechniqueReviewCountsAndRetention(t *testing.T) {
	f := newAssessmentFixture(t)
	first := f.interact(t, "config", model.SignalSensitivePath, model.SignalScanner)
	second := f.interact(t, "debug", model.SignalSensitivePath)
	f.interact(t, "root")
	_, report := f.summary(t)
	review := report["technique_review"].(techniqueReview)
	if review.Retained != 3 || review.Mapped != 1 || review.Unmapped != 2 || review.Invalid != 0 || review.Missing != 0 || len(review.Items) != 2 || review.RuleVersion != model.TechniqueRules {
		t.Fatalf("counts differ %+v", review)
	}
	for _, group := range review.Items {
		if group.Truncated || group.Count != 1 || len(group.Events) != 1 || group.Events[0].Seq != 1 || group.Events[0].ID != first || group.Events[0].Created <= 0 {
			t.Fatal("missing supporting row")
		}
	}
	// Historical session signals survive retention. They must never sustain
	// a technique label, nor can a login/diagnostics page substitute for a file.
	if _, err := f.database.DB.Exec("DELETE FROM events WHERE id=?", first); err != nil {
		t.Fatal(err)
	}
	s, report := f.summary(t)
	review = report["technique_review"].(techniqueReview)
	if review.Missing != 1 || review.Mapped != 0 || len(review.Items) != 0 || len(report["techniques"].([]map[string]string)) != 0 || len(s.SupportingEvidence) != 1 || s.SupportingEvidence[0].EventIDs[0] != second {
		t.Fatal("ghost technique mapping")
	}
	if _, err := f.database.DB.Exec(`UPDATE events SET signals='["sensitiveXpath"]' WHERE id=?`, second); err != nil {
		t.Fatal(err)
	}
	s, report = f.summary(t)
	if len(s.SupportingEvidence) != 0 {
		t.Fatal("an underscore in a signal must be literal")
	}
	if _, err := f.database.DB.Exec("UPDATE events SET signals='not an array' WHERE id=?", second); err != nil {
		t.Fatal(err)
	}
	_, report = f.summary(t)
	review = report["technique_review"].(techniqueReview)
	if review.Retained != 2 || review.Invalid != 1 || review.Unmapped != 1 || review.Missing != 1 || review.Mapped != 0 {
		t.Fatal("unreadable included as negative")
	}
	if _, err := f.database.DB.Exec("DELETE FROM events WHERE session_id=?", f.id); err != nil {
		t.Fatal(err)
	}
	_, report = f.summary(t)
	review = report["technique_review"].(techniqueReview)
	raw, err := json.Marshal(review)
	if err != nil || review.Missing != 3 || review.Retained != 0 || !strings.Contains(string(raw), `"items":[]`) {
		t.Fatal("empty history")
	}
}

func TestTechniqueReviewSamplesAndScope(t *testing.T) {
	f := newAssessmentFixture(t)
	f.obs.SensorID, f.obs.Transport, f.obs.Method = "lab-ssh", "ssh", "SSH"
	for range 23 {
		f.interact(t, "uname")
	}
	f.interact(t, "ls")
	if _, err := f.database.DB.Exec(`UPDATE events SET response='{"private":"PRIVATE RESPONSE"}' WHERE session_id=?`, f.id); err != nil {
		t.Fatal(err)
	}
	_, report := f.summary(t)
	review := report["technique_review"].(techniqueReview)
	if review.Mapped != 24 || review.Retained != 24 || review.Unmapped != 0 || len(review.Items) != 2 {
		t.Fatalf("missing target observations %+v", review)
	}
	item := review.Items[0]
	if item.ID != "T1082" || item.Count != 23 || !item.Truncated || len(item.Events) != 20 || item.Events[19].Seq != 20 || review.Items[1].Count != 1 {
		t.Fatal("wrong reference cap")
	}
	raw, _ := json.Marshal(review)
	for _, forbidden := range []string{"PRIVATE RESPONSE", f.obs.SessionKey, f.obs.PeerRef, "response", "sealed", "source_ref", "credential_id", "peer_ip"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatal("unsafe evidence projection")
		}
	}
}
