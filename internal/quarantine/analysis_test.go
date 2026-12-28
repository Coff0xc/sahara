package quarantine

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/google/uuid"
)

func TestQuarantineStaticAnalysisAndExpiry(t *testing.T) {
	f := newExercise(t)
	intake := f.request("import")
	intake.Custodian = uuid.NewString()
	sample := f.ok(intake).Sample
	report := casework.AnalysisReport{Format: "sahara-static-analysis-v1", ID: uuid.NewString(), Case: uuid.NewString(), Event: f.event, Sample: sample.SHA256, Analyst: uuid.NewString(), At: f.now.UnixMilli(), Result: "benign"}
	request := func(a casework.AnalysisReport) Request {
		t.Helper()
		raw, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		q := f.request("analysis")
		q.ID = f.item
		q.Input = filepath.Join(filepath.Dir(f.input), uuid.NewString()+".analysis.json")
		q.SHA256 = digest(raw)
		q.Custodian = intake.Custodian
		if err = privatefile.WriteExclusive(q.Input, raw); err != nil {
			t.Fatal(err)
		}
		return q
	}
	q := request(report)
	wrong := q
	wrong.Custodian = uuid.NewString()
	f.fails(wrong, ErrRequest)
	wrong = q
	wrong.SHA256 = sample.SHA256
	f.fails(wrong, ErrDigest)
	for _, alter := range []func(*casework.AnalysisReport){
		func(a *casework.AnalysisReport) { a.Event = uuid.NewString() },
		func(a *casework.AnalysisReport) { a.Sample = digest([]byte("other")) },
		func(a *casework.AnalysisReport) { a.Analyst = intake.Custodian },
		func(a *casework.AnalysisReport) { a.At++ },
		func(a *casework.AnalysisReport) { a.Result = "unexpected" },
	} {
		invalid := report
		alter(&invalid)
		f.fails(request(invalid), ErrDigest)
	}
	got := f.ok(q)
	if got.Sample.Review != "pending" || got.Pending != 1 || got.Sample.LatestAnalysis == nil || got.Sample.LatestAnalysis.Report != report {
		t.Fatal("analysis changed local review or was lost")
	}
	f.fails(request(report), ErrAnalysisDuplicate)
	f.now = sample.Due
	f.fails(f.request("expire"), ErrRetain)
	f.ok(f.request("review"))
	f.ok(f.request("expire"))
	f.fails(request(report), ErrState)
	show := f.ok(f.request("show"))
	if len(show.History) != 4 || show.History[1].Analysis.SHA256 != q.SHA256 || show.History[1].Custodian != intake.Custodian || !show.Sample.Expired || show.BodiesVerified != 0 {
		t.Fatal("missing retained analysis history")
	}
}
