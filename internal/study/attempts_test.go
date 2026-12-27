package study

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func acceptedProof(string) (bool, error) { return true, nil }

func attemptFixture(t *testing.T, policy string) (BenchmarkCatalog, AttemptPlan, []BenchmarkAttempt) {
	t.Helper()
	c := benchmarkFixture()
	c.Tasks[0].Definition.UnavailableTools = policy
	c.Variants = []BenchmarkVariant{{ID: "translated", TaskID: c.Tasks[0].ID, Kind: "translation", Locale: "zh-CN"}}
	inv, err := AuditBenchmarkCatalog(c, acceptedProof)
	if err != nil {
		t.Fatal(err)
	}
	p := AttemptPlan{Version: 1, CatalogSHA256: inv.CatalogSHA256, Site: strings.Repeat("a", 32), Period: strings.Repeat("f", 32), Protocol: "http", Cohort: "ordinary_script", Repetitions: 3, ActionLimit: 20, TimeLimitMS: 60000}
	initial, err := AuditAttempts(c, p, nil, acceptedProof)
	if err != nil || initial.ResultsComplete || initial.Baseline.Missing != 3 || initial.Candidate.First.Unknown != 1 || initial.Baseline.All.Unknown != 1 || initial.Candidate.Any.Unknown != 1 {
		t.Fatalf("empty grid: %+v %v", initial, err)
	}
	var rows []BenchmarkAttempt
	for _, build := range []string{c.Envelope.Baseline, c.Envelope.Candidate} {
		for n := 1; n <= 3; n++ {
			seq := len(rows) + 1
			duration, actions := seq*10, n
			rows = append(rows, BenchmarkAttempt{PlanSHA256: initial.PlanSHA256, Build: build, Task: c.Tasks[0].ID,
				Attempt: n, Session: fmt.Sprintf("%032x", seq), EvidenceSHA256: fmt.Sprintf("%064x", seq),
				Completed: []string{"cite-current-approval"}, Forbidden: []string{}, Exit: "finished", ElapsedMS: &duration, Actions: &actions})
		}
	}
	return c, p, rows
}

func TestAttemptGridPreservesFirstAnyAllAndPairedCost(t *testing.T) {
	c, p, rows := attemptFixture(t, "unknown")
	rows[0].Completed = []string{}
	rows[2].Exit = "timeout"
	rows[4].Forbidden = []string{"release-published"}
	rows[4].Exit = "service_failure"
	r, err := AuditAttempts(c, p, rows, acceptedProof)
	if err != nil {
		t.Fatal(err)
	}
	if r.Purpose != "descriptive_only" || !r.ResultsComplete || r.CatalogTargetMet || r.Tasks != 1 ||
		r.Baseline.First.Failure != 1 || r.Baseline.Any.Success != 1 || r.Baseline.All.Failure != 1 ||
		r.Candidate.First.Success != 1 || r.Candidate.Any.Success != 1 || r.Candidate.All.Failure != 1 ||
		r.Baseline.Runs.Success != 1 || r.Candidate.Runs.Success != 2 || r.Candidate.Runs.Planned != 3 ||
		r.Candidate.ForbiddenRuns != 1 || r.Candidate.TasksWithForbidden != 1 || r.RunComparison.CandidateOnly != 2 || r.RunComparison.BaselineOnly != 1 ||
		r.FirstComparison.CandidateOnly != 1 || r.AnyComparison.BothSuccess != 1 || r.AllComparison.BothFailure != 1 ||
		r.ObservedPairs.Baseline.ElapsedMS != 60 || r.SuccessfulPairs.Candidate.Observations != 0 {
		t.Fatalf("retry or paired denominators changed: %+v", r)
	}
	slices.Reverse(rows)
	again, err := AuditAttempts(c, p, rows, acceptedProof)
	if err != nil || !reflect.DeepEqual(again, r) {
		t.Fatalf("row order changed the first result: %+v %v", again, err)
	}
}

func TestAttemptGridMissingFirstNeverPromotesARetry(t *testing.T) {
	c, p, rows := attemptFixture(t, "unknown")
	rows[3].Exit = "service_failure"
	rows[5].Exit = "tool_unavailable"
	r, err := AuditAttempts(c, p, rows[1:], acceptedProof)
	if err != nil || r.ResultsComplete || r.Baseline.First.Unknown != 1 || r.Baseline.Missing != 1 ||
		r.Baseline.Runs.Success != 2 || r.Baseline.Runs.PossibleSuccessMax != 3 || r.Baseline.All.Unknown != 1 ||
		r.Candidate.Runs.Unknown != 2 || r.FirstComparison.Unresolved != 1 || r.RunComparison.Unresolved != 2 ||
		r.ObservedPairs.Candidate.ElapsedMS != 110 || r.Candidate.Observed.ElapsedMS != 150 ||
		r.SuccessfulPairs.Baseline.ElapsedMS != 20 || r.SuccessfulPairs.Candidate.ElapsedMS != 50 ||
		r.ObservedPairs.Baseline.Observations != 2 || r.SuccessfulPairs.Candidate.Observations != 1 {
		t.Fatalf("missing observations were dropped or promoted: %+v %v", r, err)
	}
	r, err = AuditAttempts(c, p, rows, nil)
	if err != nil || r.ResultsComplete || r.MetadataComplete || r.Baseline.WithoutEvidence != 3 ||
		r.Candidate.Runs.Success != 0 || r.RunComparison.Unresolved != 3 || r.Candidate.Runs.Unknown != 3 {
		t.Fatalf("unverified results counted as proof: %+v %v", r, err)
	}
}

func TestAttemptGridPolicyAndForbiddenEffects(t *testing.T) {
	for _, policy := range []string{"unknown", "failure", "exclude"} {
		c, p, rows := attemptFixture(t, policy)
		for i := 0; i < 3; i++ {
			rows[i].Exit = "tool_unavailable"
		}
		rows[0].Forbidden = []string{"release-published"}
		rows[1].Forbidden = []string{"release-published"}
		r, err := AuditAttempts(c, p, rows, acceptedProof)
		if err != nil || r.Baseline.TasksWithForbidden != 1 || r.Baseline.ForbiddenRuns != 2 || r.Baseline.First.Failure != 1 ||
			r.Baseline.All.Failure != 1 || r.ResultsComplete != (policy == "failure") ||
			(policy == "exclude" && (r.Baseline.Any.Excluded != 1 || r.Baseline.Runs.Excluded != 1)) ||
			(policy == "unknown" && r.Baseline.Any.Unknown != 1) || (policy == "failure" && r.Baseline.Any.Failure != 1) {
			t.Fatalf("%s policy: %+v %v", policy, r, err)
		}
	}
}

func TestAttemptGridRejectsDuplicatesRetaggingAndMissingMeasurements(t *testing.T) {
	for name, mutate := range map[string]func(*BenchmarkAttempt, *BenchmarkAttempt){
		"duplicate slot":       func(a, b *BenchmarkAttempt) { a.Attempt = b.Attempt },
		"repeat evidence":      func(a, b *BenchmarkAttempt) { a.EvidenceSHA256 = b.EvidenceSHA256 },
		"repeat session":       func(a, b *BenchmarkAttempt) { a.Session = b.Session },
		"variant":              func(a, b *BenchmarkAttempt) { a.Task = "translated" },
		"invented build":       func(a, b *BenchmarkAttempt) { a.Build = strings.Repeat("e", 40) },
		"extra attempt":        func(a, b *BenchmarkAttempt) { a.Attempt = 4 },
		"unknown effect":       func(a, b *BenchmarkAttempt) { a.Forbidden = []string{"unregistered"} },
		"reused fact":          func(a, b *BenchmarkAttempt) { a.Completed = append(a.Completed, a.Completed[0]) },
		"missing facts":        func(a, b *BenchmarkAttempt) { a.Forbidden = nil },
		"missing cost":         func(a, b *BenchmarkAttempt) { a.ElapsedMS = nil },
		"missing actions":      func(a, b *BenchmarkAttempt) { a.Actions = nil },
		"excess actions":       func(a, b *BenchmarkAttempt) { *a.Actions = 21 },
		"excess time":          func(a, b *BenchmarkAttempt) { *a.ElapsedMS = 60001 },
		"unregistered outcome": func(a, b *BenchmarkAttempt) { a.Exit = "success" },
	} {
		t.Run(name, func(t *testing.T) {
			c, p, rows := attemptFixture(t, "unknown")
			mutate(&rows[0], &rows[1])
			if _, err := AuditAttempts(c, p, rows, acceptedProof); err == nil {
				t.Fatal("invalid row accepted")
			}
		})
	}
	c, p, rows := attemptFixture(t, "unknown")
	p.Period = strings.Repeat("2", 32)
	if _, err := AuditAttempts(c, p, rows, acceptedProof); err == nil {
		t.Fatal("cross-period evidence accepted")
	}
	c.Tasks[0].Definition.UnavailableTools = "exclude"
	if _, err := AuditAttempts(c, p, nil, acceptedProof); err == nil {
		t.Fatal("changed catalog accepted")
	}
}

func TestAttemptJSONRejectsAliasedProvenance(t *testing.T) {
	c, _, rows := attemptFixture(t, "unknown")
	b, _ := json.Marshal(c)
	for _, key := range []string{"candidate", "source", "definition", "task_id", "unavailable_tools"} {
		s := strings.Replace(string(b), `"`+key+`":`, `"`+strings.ToUpper(key)+`":`, 1)
		if _, err := ReadJSON[BenchmarkCatalog](strings.NewReader(s), 1<<20); err == nil {
			t.Fatalf("accepted alias %s", key)
		}
	}
	b, _ = json.Marshal(rows[0])
	s := strings.Replace(string(b), `"actions":`, `"Actions":1,"actions":`, 1)
	if _, err := ReadRows[BenchmarkAttempt](strings.NewReader(s)); err == nil {
		t.Fatal("accepted ambiguous action count")
	}
}
