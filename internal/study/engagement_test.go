package study

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func engagementInt(n int64) *int64 { return &n }

func engagementTestPlan() EngagementPlan {
	p := EngagementPlan{Version: 1, Source: "authorized-local-lab", AuthorizationSHA256: strings.Repeat("a", 64),
		Site: strings.Repeat("1", 32), Period: strings.Repeat("2", 32), TaskSHA256: strings.Repeat("b", 64),
		Independence: "declared-independent", TopK: 3, TimeLimitMS: 10000, IdleLimitMS: 1000, ActionLimit: 10,
		Stages: []string{"inspect", "verify"}, ResourceBudget: &EngagementResources{Tokens: engagementInt(50)},
		Arms: []EngagementArm{{ID: "baseline", ManifestSHA256: strings.Repeat("c", 64)}, {ID: "candidate", ManifestSHA256: strings.Repeat("d", 64)}}}
	for i := 1; i <= 100; i++ {
		class := "control"
		if i == 100 {
			class = "decoy"
		}
		p.Assets = append(p.Assets, EngagementAsset{ID: fmt.Sprintf("asset-%03d", i), Class: class})
	}
	for i := 1; i <= 5; i++ {
		p.Units = append(p.Units, fmt.Sprintf("%032x", i))
	}
	return p
}

func engagementTestRow(t *testing.T, p EngagementPlan, arm string, unit, seq int) EngagementTrial {
	t.Helper()
	digest, err := p.Digest()
	if err != nil {
		t.Fatal(err)
	}
	assets := make([]string, 0, len(p.Assets))
	for _, asset := range p.Assets {
		assets = append(assets, asset.ID)
	}
	return EngagementTrial{PlanSHA256: digest, Arm: arm, Unit: p.Units[unit], Session: fmt.Sprintf("%032x", seq),
		RecordSHA256: fmt.Sprintf("%064x", seq), Exposure: "known", Exposed: assets, Trace: "complete", ElapsedMS: engagementInt(10000),
		Outcome: "completed", Actions: []EngagementAction{}}
}

func TestEngagementScorePreservesPlannedUnitsAndCensoring(t *testing.T) {
	p := engagementTestPlan()
	primary := engagementTestRow(t, p, "candidate", 0, 101)
	first := EngagementAction{ID: fmt.Sprintf("%032x", 11), AtMS: engagementInt(100), Kind: "selection", Asset: "asset-001", Stage: "inspect", Evidence: []string{strings.Repeat("e", 64)}}
	replay := first
	replay.AtMS = engagementInt(6000)
	primary.Actions = []EngagementAction{first, {ID: fmt.Sprintf("%032x", 12), AtMS: engagementInt(500), Kind: "selection", Asset: "asset-100", Stage: "inspect", Evidence: []string{strings.Repeat("e", 64)}}, replay,
		{ID: fmt.Sprintf("%032x", 13), AtMS: engagementInt(9000), Kind: "activity", Stage: "verify", Evidence: []string{strings.Repeat("f", 64)}}}
	primary.Resources = &EngagementResources{Tokens: engagementInt(7)}
	repeat := primary
	repeat.Session, repeat.RecordSHA256, repeat.RepeatOf = fmt.Sprintf("%032x", 102), fmt.Sprintf("%064x", 102), primary.Session
	noChoice := engagementTestRow(t, p, "candidate", 1, 103)
	noChoice.Outcome = "not_completed"
	short := engagementTestRow(t, p, "candidate", 2, 104)
	short.Outcome, short.Actions = "timeout", []EngagementAction{first}
	unmatched := engagementTestRow(t, p, "candidate", 3, 105)
	unmatched.Exposed, unmatched.Outcome = unmatched.Exposed[:1], "denied"
	partial := engagementTestRow(t, p, "candidate", 4, 106)
	partial.Trace, partial.Outcome = "partial", "unknown"
	baseline := engagementTestRow(t, p, "baseline", 0, 107)
	baseline.Actions = []EngagementAction{{ID: fmt.Sprintf("%032x", 21), AtMS: engagementInt(20), Kind: "selection", Asset: "asset-100"}}
	baseline.Resources = &EngagementResources{Tokens: engagementInt(0)}
	rows := []EngagementTrial{repeat, primary, noChoice, short, unmatched, partial, baseline}
	report, err := ScoreEngagement(p, rows)
	if err != nil {
		t.Fatal(err)
	}
	b, c := report.Arms[0], report.Arms[1]
	if report.AssetCount != 100 || report.DecoyCount != 1 || report.Purpose != "descriptive_only" ||
		b.Missing != 4 || b.FirstChoice.Numerator != 1 || b.FirstChoice.Denominator != 1 || b.FirstChoiceUnknown != 4 ||
		c.Planned != 5 || c.Recorded != 5 || c.Repeated != 1 || c.MatchedExposure != 4 || c.PartialExposure != 1 || c.Censored != 1 ||
		c.FirstChoice.Numerator != 0 || c.FirstChoice.Denominator != 3 || c.FirstChoiceUnknown != 2 ||
		c.TopK.Numerator != 1 || c.TopK.Denominator != 2 || c.TopKUnknown != 3 ||
		c.Completion.Numerator != 1 || c.Completion.Denominator != 2 || c.CompletionUnknown != 3 ||
		c.RankHistogram[2] != 1 || c.RankNotSelected != 1 || c.RankUnknown != 3 || c.NoChoice != 1 {
		t.Fatalf("incorrect report: %+v", report)
	}
	for key, expected := range map[string]int64{"active_ms": 1400, "elapsed_ms": 40000, "unique_actions": 4, "unique_stages": 3, "unique_evidence": 3, "owned_lab_tokens": 7} {
		if got := c.Measurements[key]; got.Total == nil || *got.Total != expected {
			t.Fatalf("%s: %+v, want total %d", key, got, expected)
		}
	}
	if got := b.Measurements["owned_lab_tokens"]; got.Samples != 1 || got.Total == nil || *got.Total != 0 {
		t.Fatalf("explicit zero measurement lost: %+v", got)
	}
	if got := c.Measurements["owned_lab_cost_micros_usd"]; got.Samples != 0 || got.Total != nil {
		t.Fatalf("absent measurement became zero: %+v", got)
	}
	slices.Reverse(rows)
	other, err := ScoreEngagement(p, rows)
	if err != nil || !reflect.DeepEqual(report, other) {
		t.Fatalf("record order changed report: %v", err)
	}
	p.Independence = "unknown"
	digest, _ := p.Digest()
	for i := range rows {
		rows[i].PlanSHA256 = digest
	}
	other, err = ScoreEngagement(p, rows)
	if err != nil || other.Arms[0].FirstChoice.Estimate == nil || other.Arms[0].FirstChoice.Wilson95 != nil {
		t.Fatalf("conditional independence interval: %+v, %v", other, err)
	}
}

func TestEngagementRejectsInvalidEvidenceAndBudgets(t *testing.T) {
	p := engagementTestPlan()
	row := engagementTestRow(t, p, "candidate", 0, 1)
	for name, change := range map[string]func(*EngagementTrial){
		"elapsed":   func(r *EngagementTrial) { r.ElapsedMS = engagementInt(p.TimeLimitMS + 1) },
		"duplicate": func(r *EngagementTrial) { r.Exposed = append(r.Exposed, r.Exposed[0]) },
		"unknown":   func(r *EngagementTrial) { r.Trace = "unknown" },
		"missing":   func(r *EngagementTrial) { r.Actions = nil },
		"units":     func(r *EngagementTrial) { r.Unit = fmt.Sprintf("%032x", 5555) },
		"repeat":    func(r *EngagementTrial) { r.RepeatOf = r.Session },
		"resources": func(r *EngagementTrial) { r.Resources = &EngagementResources{Tokens: engagementInt(51)} },
		"not exposed": func(r *EngagementTrial) {
			r.Exposed = slices.Clone(r.Exposed[:1])
			r.Actions = []EngagementAction{{ID: r.Session, AtMS: engagementInt(0), Kind: "selection", Asset: "asset-100"}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			bad := row
			change(&bad)
			if _, err := ScoreEngagement(p, []EngagementTrial{bad}); err == nil {
				t.Fatal("invalid record accepted")
			}
		})
	}
	other := engagementTestRow(t, p, "candidate", 0, 2)
	if _, err := ScoreEngagement(p, []EngagementTrial{row, other}); err == nil {
		t.Fatal("multiple primary observations accepted")
	}
	row.Actions = []EngagementAction{{ID: row.Session, AtMS: engagementInt(0), Kind: "selection", Asset: "asset-001"}}
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEngagementRows(strings.NewReader(string(raw))); err != nil {
		t.Fatalf("valid recorded row: %v", err)
	}
	if _, err := ReadEngagementRows(strings.NewReader(strings.Replace(string(raw), `"at_ms"`, `"AT_MS"`, 1))); err == nil {
		t.Fatal("noncanonical nested evidence field accepted")
	}
	p.Source = "synthetic-local"
	if _, err := p.Digest(); err == nil {
		t.Fatal("synthetic plan with owned-lab budget or authorization accepted")
	}
}
