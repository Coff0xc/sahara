package enterprise

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestActivityClassificationVersionAndBounds(t *testing.T) {
	w, existing, now := classificationFixture()
	id := uuid.MustParse("01894e13-0f0f-7000-8000-000000000001")
	query := ActivityClassificationQuery{From: w.From, Until: w.Until, EventIDs: []string{id.String()}}
	item := ClassificationSample{Code: "activity_status", Risk: "unknown", Activity: existing.Activity}
	item.Activity.Observation = activityObservation(id, "edge-01")
	item.Activity.Origin = "operations"
	if !query.Valid(now) {
		t.Fatal("valid explicit closed query")
	}
	if _, err := ClassifyEvents(w, []ClassificationSample{item}, now); err == nil {
		t.Fatal("original mapping version accepted new activity code")
	}
	newWindow := w
	newWindow.Version = ActivityClassificationVersion
	newWindow.Coverage = nil
	if _, err := ClassifyEvents(newWindow, []ClassificationSample{existing}, now); err == nil {
		t.Fatal("activity mapping version accepted other event codes")
	}
	newWindow.Coverage = []ClassificationCoverage{{Category: "management", Status: "complete"}}
	if _, err := ClassifyEvents(newWindow, []ClassificationSample{item}, now); err == nil {
		t.Fatal("sample version accepted unsupported complete coverage")
	}
	report, err := ClassifyAcceptedActivities(w.Scope, query, []ClassificationSample{item}, now)
	if err != nil || report.Recorded == nil || *report.Recorded != 1 || report.SourceStatus != "sampled" || len(report.Groups) != 1 || report.Groups[0].Category != "management" {
		t.Fatal("valid explicit sample", report, err)
	}
	other := item
	other.Activity.Observation.EventID = uuid.MustParse("01894e13-0f0f-7000-8000-000000000002")
	if _, err := ClassifyAcceptedActivities(w.Scope, query, []ClassificationSample{other}, now); err == nil {
		t.Fatal("unrequested sample accepted")
	}
	for _, malformed := range []ActivityClassificationQuery{
		{From: query.From, Until: query.Until},
		{From: query.From, Until: query.Until, EventIDs: []string{id.String(), id.String()}},
		{From: query.From, Until: query.Until.Add(time.Second), EventIDs: query.EventIDs},
		{From: query.From, Until: now.Add(time.Minute), EventIDs: query.EventIDs},
	} {
		if malformed.Valid(now) {
			t.Fatal("invalid query accepted")
		}
	}
}
