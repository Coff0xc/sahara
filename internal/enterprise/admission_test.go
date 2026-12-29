package enterprise

import (
	"encoding/json"
	"testing"
)

func TestAdmissionLocalTemplateLifecycle(t *testing.T) {
	for _, name := range []string{"shipment-review", "training-review"} {
		t.Run(name, func(t *testing.T) {
			trial, err := RunTemplateTrial(name)
			if err != nil {
				t.Fatal(err)
			}
			if !trial.Positive.Visible || trial.Negative.Visible || trial.Expired.Visible || !trial.Restored || !trial.Purged || trial.Reactivated || len(trial.Roles) != 3 {
				t.Fatal("incomplete lifecycle")
			}
			_, obj, err := admissionCompile(name)
			if err != nil {
				t.Fatal(err)
			}
			pin := digest(obj)
			obj.Input.Seed++
			edited, _ := json.Marshal(obj)
			if _, err = admissionReload(edited, pin); err == nil {
				t.Fatal("changed frozen input")
			}
			if _, err = admissionReload(edited, digest(obj)); err == nil {
				t.Fatal("self-approved replacement")
			}
			t.Logf("domain=%s revisions=%d/%d/%d recovered=%t removed=%t", name, trial.Positive.Revision, trial.Negative.Revision, trial.Expired.Revision, trial.Restored, trial.Purged)
		})
	}
	for _, v := range []string{"", "../templates", "unapproved", "high-interaction", "purchase-review"} {
		if _, err := RunTemplateTrial(v); err == nil {
			t.Fatal("invalid candidate")
		}
	}
}

func TestAdmissionNoUnpricedRecommendation(t *testing.T) {
	batch, err := SyntheticValueBatch()
	if err != nil {
		t.Fatal(err)
	}
	report, err := CompareAdmissionValue(batch)
	if err != nil || len(report.Lines) != 2 || report.Decision != "no_dominant_line" || report.Preferred != "" {
		t.Fatal(report, err)
	}
	for _, line := range report.Lines {
		if line.Tasks != 100 || line.Correct != 40 || line.Verified != 861500 || line.Other != 12000 || line.PerClose == nil || *line.PerClose != 21837.5 {
			t.Fatal(line)
		}
	}
	batch.Events[0].Cost.Review++
	// All exact replays share the same synthetic operation and fee.
	better, err := CompareAdmissionValue(batch)
	if err != nil || better.Decision != "deepen_existing" || better.Preferred != "artifact-search" {
		t.Fatal(better, err)
	}
	for i, e := range batch.Events {
		if e.Kind == "work" && e.Template == "artifact-search" {
			batch.Events[i].Cost = nil
		}
	}
	missing, err := CompareAdmissionValue(batch)
	if err != nil || missing.Decision != "insufficient" || missing.Lines[1].PerClose != nil || missing.Preferred != "" {
		t.Fatal(missing, err)
	}
}

func BenchmarkAdmissionLocalProjection(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if report, err := RunTemplateTrial("shipment-review"); err != nil || !report.Purged {
			b.Fatal(err)
		}
	}
}
