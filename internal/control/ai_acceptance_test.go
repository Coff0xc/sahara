package control

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/study"
	"github.com/Coff0xc/sahara/internal/trialreport"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

func TestTrialAcceptanceInterruptedAndPriced(t *testing.T) {
	catalog, plan, _, report, _, err := trialPlan(study.NormalTaskCatalogRevision, nil, 3)
	if err != nil {
		t.Fatal(err)
	}
	task := catalog.Tasks[0]
	trace := func(exit, price string, duration int) trialArmPath {
		var payload trialreport.Payload
		if exit != "" {
			for i, stage := range []string{"task_started", "neutral_content_seen", "task_completed"} {
				action := []string{"normal-start", price, exit}[i]
				at := time.UnixMilli(int64(duration * i / 2))
				payload.Events = append(payload.Events, trialprotocol.Event{Arm: "control", Stage: stage, Action: action, ObservedAt: at, ControllerReceipt: &trialprotocol.Receipt{ReceivedAt: at}, Hash: strings.Repeat("1", 64)})
			}
		}
		row, ok := normalAttempt(payload, task, plan, 1, "control", report.PlanSHA256, catalog.Envelope)
		return trialPath(payload, "control", task, plan, row, ok)
	}
	usd := "normal-usage:USD:250000:m1:p1:a1"
	success := trace("normal-completed:"+task.Definition.Completion[0], usd, 5)
	timeout := trace("normal-exit:timeout", usd, 15)
	tool := trace("normal-exit:tool_unavailable", "normal-step:discovery", 60)
	missing := trace("", "", 0)
	overspent := trace("normal-exit:finished", "normal-usage:EUR:100:m1:p1:a1", 61000)
	if timeout.Outcome != "failure" || tool.Exit != "tool_unavailable" || tool.Outcome != "unknown" || missing.Exit != "missing_evidence" || overspent.Outcome != "unknown" || !overspent.Over {
		t.Fatal("lost exit or over-budget classification", timeout, tool, missing, overspent)
	}
	acceptance := newTrialAcceptance(plan)
	for i, a := range []trialArmPath{success, timeout, overspent} {
		acceptance.record(trialPair{Task: task.ID, Domain: task.Domain, Attempt: i + 1, Arms: [2]trialArmPath{a, tool}})
	}
	acceptance.finish()
	q := acceptance.Quality[0]
	if q.Priced != 3 || q.Unstable != 1 || q.Over != 1 || *q.P50 != 15 || *q.P95 != 61000 ||
		*q.Spend["USD"].PerSuccess != 0.5 || q.Spend["EUR"].PerSuccess != nil || acceptance.Quality[1].Priced != 0 {
		t.Fatalf("misleading quality %+v", q)
	}
}

func TestLocalSyntheticPlanExecution(t *testing.T) {
	f := newControlFixture(t)
	const path = "/api/v1/ai-trials/score"
	_, _, _, fixed, _, err := trialPlan(study.NormalTaskCatalogRevision, nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"repetitions": 2, "run_fixtures": true, "plan_sha256": fixed.PlanSHA256}
	res := f.request(t, "POST", path, f.admin, input)
	var report struct {
		study.AttemptReport
		Acceptance trialAcceptance
	}
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &report) != nil {
		t.Fatal(res.Code, res.Body)
	}
	a := report.Acceptance
	if report.ResultsComplete || report.RunComparison.BothSuccess != 398 || report.ByPermission["denied"].BothSuccess != 114 || report.RunComparison.CandidateOnly != 2 || a.Source != "local_synthetic" || len(a.Pairs) != 400 || len(a.Missing) != 0 || a.Quality[0].Repeated != 200 || a.Quality[1].Priced != 0 {
		t.Fatal(report.RunComparison, a.Quality[0].Repeated)
	}
	if len(a.Quality[0].ByAttempt) != 2 || *a.Quality[0].ByAttempt[1].Rate != 0.995 || *a.Quality[1].ByAttempt[1].Rate != 1 {
		t.Fatal("lost fixed denominator", a.Quality[0].ByAttempt)
	}
	for _, pair := range a.Pairs {
		if (pair.Task == "read-ticket") != (pair.First == "completion") || pair.Trial != "" || pair.Report != "" {
			t.Fatal(pair)
		}
		for _, arm := range pair.Arms {
			if arm.Fixture == nil || arm.Fixture.PlanSHA256 != fixed.PlanSHA256 || arm.Fixture.ElapsedMS == nil || len(arm.Stages) > 0 {
				t.Fatal(arm)
			}
			row := *arm.Fixture
			row.Session, row.EvidenceSHA256 = "", ""
			wire, _ := json.Marshal(row)
			if trialprotocol.HashHex(wire) != arm.Fixture.EvidenceSHA256 {
				t.Fatal("fixture evidence mismatch")
			}
		}
	}
	if _, err := os.Stat(filepath.Join(f.config.StateDir, "trials.db")); !os.IsNotExist(err) {
		t.Fatal("synthetic results created a signed trial ledger", err)
	}
	input["trial_ids"] = []string{"mixed"}
	if r := f.request(t, "POST", path, f.admin, input); r.Code != 422 {
		t.Fatal(r.Code)
	}
	delete(input, "trial_ids")
	input["repetitions"] = 1
	if r := f.request(t, "POST", path, f.admin, input); r.Code != 422 {
		t.Fatal(r.Code)
	}
	res = f.request(t, "POST", path, f.admin, map[string]any{"repetitions": 2})
	var empty struct{ Acceptance trialAcceptance }
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &empty) != nil || len(empty.Acceptance.Missing) != 200 || len(empty.Acceptance.Missing["read-ticket"]) != 2 {
		t.Fatal("missing slots lost")
	}
}

func newHoldoutReviewer(t *testing.T, f *controlFixture, id string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "keys")
	if err := privatefile.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "fixture.token")
	if _, err := f.server.operatorRegistry().Apply(t.Context(), operator.Mutation{
		ID: id, Role: operator.Auditor, Action: "create", Lifetime: time.Hour, Output: path, Password: []byte(testOperatorPass),
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return loginTestOperator(t, f, strings.TrimSpace(string(raw)))
}

func TestHoldoutIndependenceAndUnknown(t *testing.T) {
	f := newControlFixture(t)
	const path = "/api/v1/ai-trials/holdout"
	if r := f.request(t, "POST", path, f.admin, map[string]any{}); r.Code != 401 {
		t.Fatal("shared admin allowed", r.Code)
	}
	auditor := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Auditor))
	first, second := strings.Repeat("a", 64), strings.Repeat("b", 64)
	frame := holdoutFrame{DevelopmentOrganizations: []string{first}, DevelopmentTemplates: []string{second}, Cutoff: 1, Refresh: time.Now().Unix() + 100,
		Items: []holdoutTask{{"r1", "tickets", "synthetic", second, first, 2, strings.Repeat("c", 64), "allowed", ""},
			{"r2", "release", "human", second, first, 2, strings.Repeat("d", 64), "denied", first}}}
	freeze := map[string]any{"action": "freeze", "frame": frame}
	frame.Items[0].Organization = first
	if r := f.request(t, "POST", path, auditor, freeze); r.Code != 422 {
		t.Fatal("development overlap escaped", r.Code)
	}
	frame.Items[0].Organization = second
	res := f.request(t, "POST", path, auditor, freeze)
	if res.Code != 200 || strings.Contains(res.Body.String(), "allowed") {
		t.Fatal("blind packet", res.Code, res.Body)
	}
	b := []holdoutBallot{{first, []holdoutVote{{"r1", "allowed"}, {"r2", "denied"}}}, {second, []holdoutVote{{"r1", "allowed"}, {"r2", "unknown"}}}}
	for i, v := range b {
		vote := map[string]any{"action": "vote", "frame_sha256": holdoutDigest(frame), "ballots": []holdoutBallot{v}}
		if r := f.request(t, "POST", path, auditor, vote); r.Code != 422 {
			t.Fatal("custodian self-review", r.Code)
		}
		reviewer := newHoldoutReviewer(t, f, []string{"first-reviewer", "second-reviewer"}[i])
		out := f.request(t, "POST", path, reviewer, vote)
		if out.Code != 200 {
			t.Fatal(out.Code, out.Body)
		}
		if repeated := f.request(t, "POST", path, reviewer, vote); repeated.Code != 422 {
			t.Fatal("duplicate review accepted")
		}
	}
	score := map[string]any{"action": "report", "frame": frame, "ballots": b, "observations": []holdoutObservation{{"r1", first, "allowed", "denied"}}}
	res = f.request(t, "POST", path, auditor, score)
	var result struct{ Report holdoutResult }
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &result) != nil || result.Report.UnknownRate != 0.5 || result.Report.ByDomain["tickets"].Regressions != 1 || result.Report.BySource["human"].Unknown != 1 {
		t.Fatal(res.Code, res.Body)
	}
	if len(result.Report.Reasons["r2"]) != 2 || result.Report.Reasons["r2"][0] != "missing_label" || result.Report.Reasons["r2"][1] != "missing_observation" {
		t.Fatal(result.Report.Reasons)
	}
	b[1].Votes[1].Value = "denied"
	if r := f.request(t, "POST", path, auditor, score); r.Code != 422 {
		t.Fatal("altered ballot substituted")
	}
}
