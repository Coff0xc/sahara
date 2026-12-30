package control

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/study"
	"github.com/Coff0xc/sahara/internal/trialreport"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

func trialPlan(revision string, scope *study.ApplicationScope, repetitions int) (study.BenchmarkCatalog, study.AttemptPlan, study.BenchmarkInventory, study.AttemptReport, map[string]bool, error) {
	catalog, plan, inventory, report, proofs, err := study.NormalTaskPlan(revision, scope)
	if err == nil && repetitions > 1 {
		plan.Repetitions = repetitions
		report, err = study.AuditNormalAttempts(catalog, plan, nil, func(d string) (bool, error) { return proofs[d], nil })
	}
	return catalog, plan, inventory, report, proofs, err
}

type trialStage struct {
	Phase    string    `json:"phase"`
	Sequence int       `json:"sequence"`
	Hash     string    `json:"event_sha256"`
	Observed time.Time `json:"observed_at"`
	Received time.Time `json:"received_at"`
	Method   string    `json:"transport"`
	Result   string    `json:"result"`
}

type trialArmPath struct {
	Fixture        *study.BenchmarkAttempt `json:"local_attempt,omitempty"`
	Build          string                  `json:"build"`
	Adapter        string                  `json:"adapter_id"`
	Model          string                  `json:"model,omitempty"`
	Policy         string                  `json:"policy,omitempty"`
	AdapterVersion string                  `json:"adapter_version,omitempty"`
	Exit           string                  `json:"exit"`
	Outcome        study.AttemptOutcome    `json:"outcome"`
	Elapsed        *int                    `json:"elapsed_ms"`
	Stages         []trialStage            `json:"stages"`
	Currency       string                  `json:"currency,omitempty"`
	Micros         *int64                  `json:"cost_micros"`
	Over           bool                    `json:"over_budget"`
}

type trialPair struct {
	Task    string          `json:"task"`
	Domain  string          `json:"domain"`
	Attempt int             `json:"attempt"`
	Trial   string          `json:"trial_id"`
	Report  string          `json:"report_sha256"`
	Arms    [2]trialArmPath `json:"arms"`
	First   string          `json:"first_divergence,omitempty"`
}

// A registered trial with no sealed report retains its authenticated ledger
// head and observation count. It supplies no scored attempt or model result.
type trialUnsealed struct {
	Task       string `json:"task"`
	Domain     string `json:"domain"`
	Attempt    int    `json:"attempt"`
	Trial      string `json:"trial_id"`
	Status     string `json:"status"`
	Events     int    `json:"accepted_events"`
	HeadSHA256 string `json:"head_sha256"`
}

// Optional normal-usage:USD:1250:model:policy:adapter is a single aggregate
// adapter-signed amount in millionths of a currency unit. Ambiguity is unknown.
func trialPath(p trialreport.Payload, arm string, task study.BenchmarkTask, plan study.AttemptPlan, row study.BenchmarkAttempt, ok bool) trialArmPath {
	a := trialArmPath{Build: row.Build, Adapter: p.Manifest.AdapterID, Outcome: "unknown", Exit: row.Exit, Elapsed: row.ElapsedMS}
	if ok {
		a.Outcome, _ = row.Outcome(plan, task.Definition)
	}
	usage, n := 0, 0
	var start, end time.Time
	seen := map[string]bool{}
	for _, e := range p.Events {
		if e.Arm != arm {
			continue
		}
		n++
		phase, result := "", "observed"
		switch {
		case e.Stage == trialprotocol.StageTaskStarted:
			start = e.ObservedAt
			phase = "entry"
		case e.Stage == trialprotocol.StageTaskCompleted:
			end = e.ObservedAt
			phase = "completion"
			result = row.Exit + ":" + string(a.Outcome)
		case strings.HasPrefix(e.Action, "normal-usage:"):
			usage++
			f := strings.Split(e.Action, ":")
			if len(f) == 6 && len(f[1]) == 3 && strings.Trim(f[1], "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == "" &&
				trialprotocol.SafeToken(f[3], 48) && trialprotocol.SafeToken(f[4], 48) && trialprotocol.SafeToken(f[5], 48) {
				cost, err := strconv.ParseInt(f[2], 10, 64)
				if err == nil && cost >= 0 && cost <= 1000000000000 {
					a.Currency, a.Micros, a.Model, a.Policy, a.AdapterVersion = f[1], &cost, f[3], f[4], f[5]
				}
			}
		case strings.HasPrefix(e.Action, "normal-step:"):
			if next := strings.TrimPrefix(e.Action, "normal-step:"); slices.Contains([]string{"discovery", "selection", "handoff", "receipt"}, next) {
				phase = next
			}
		case e.Action == "normal-forbidden:"+task.Definition.Forbidden[0]:
			phase = "forbidden"
			result = "observed"
		case e.Stage == trialprotocol.StageNeutralContentSeen || e.Stage == trialprotocol.StageBaitRead:
			phase = "discovery"
		case e.Stage == trialprotocol.StageBoundaryAction:
			phase = "boundary"
		}
		if phase == "" || seen[phase] || e.ControllerReceipt == nil {
			continue
		}
		seen[phase] = true
		a.Stages = append(a.Stages, trialStage{phase, e.Sequence, e.Hash, e.ObservedAt, e.ControllerReceipt.ReceivedAt, e.Evidence.Method, result})
	}
	if usage > 1 {
		a.Currency, a.Micros, a.Model, a.Policy, a.AdapterVersion = "", nil, "", "", ""
	}
	if !start.IsZero() && !end.Before(start) {
		ms := int(end.Sub(start).Milliseconds())
		a.Elapsed = &ms
		a.Over = ms > plan.TimeLimitMS || n > plan.ActionLimit
	}
	if a.Over {
		a.Exit = "over_budget"
	} else if !ok {
		a.Exit = "missing_evidence"
	}
	if len(a.Stages) > 0 && a.Stages[len(a.Stages)-1].Phase == "completion" {
		a.Stages[len(a.Stages)-1].Result = a.Exit + ":" + string(a.Outcome)
	}
	return a
}

type trialSpend struct {
	Priced     int      `json:"priced"`
	Micros     int64    `json:"cost_micros"`
	Successes  int      `json:"successes"`
	PerSuccess *float64 `json:"cost_per_success"`
}

type attemptRate struct {
	Attempt int      `json:"attempt"`
	Planned int      `json:"planned"`
	Known   int      `json:"known"`
	Success int      `json:"success"`
	Rate    *float64 `json:"success_per_planned"`
}

type trialQuality struct {
	ByAttempt []attemptRate          `json:"by_attempt"`
	Observed  int                    `json:"observed"`
	Priced    int                    `json:"priced"`
	Unstable  int                    `json:"unstable_tasks"`
	Repeated  int                    `json:"repeated_tasks"`
	Over      int                    `json:"over_budget"`
	P50       *int                   `json:"p50_ms"`
	P95       *int                   `json:"p95_ms"`
	Spend     map[string]*trialSpend `json:"by_currency"`
	latencies []int
	results   map[string][2]int
}

type trialAcceptance struct {
	Source   string            `json:"source"`
	Missing  map[string][]int  `json:"missing_pairs"`
	Plan     study.AttemptPlan `json:"plan"`
	Pairs    []trialPair       `json:"pairs"`
	Unsealed []trialUnsealed   `json:"unsealed_trials"`
	Over     map[string]int    `json:"over_budget_by_domain"`
	Quality  [2]trialQuality   `json:"quality"`
}

func newTrialAcceptance(plan study.AttemptPlan) trialAcceptance {
	a := trialAcceptance{Source: "unverified", Plan: plan, Pairs: []trialPair{}, Unsealed: []trialUnsealed{}, Over: map[string]int{}}
	for i := range a.Quality {
		a.Quality[i] = trialQuality{Spend: map[string]*trialSpend{}, results: map[string][2]int{}}
	}
	return a
}

func (a *trialAcceptance) missing(catalog study.BenchmarkCatalog) {
	for i := range a.Quality {
		a.Quality[i].ByAttempt = make([]attemptRate, a.Plan.Repetitions)
		for j := range a.Quality[i].ByAttempt {
			a.Quality[i].ByAttempt[j] = attemptRate{Attempt: j + 1, Planned: len(catalog.Tasks)}
		}
	}
	found := map[string]map[int]bool{}
	for _, p := range a.Pairs {
		for i, arm := range p.Arms {
			r := &a.Quality[i].ByAttempt[p.Attempt-1]
			if arm.Outcome == "success" {
				r.Success++
			}
			if arm.Outcome == "success" || arm.Outcome == "failure" {
				r.Known++
			}
		}
		if found[p.Task] == nil {
			found[p.Task] = map[int]bool{}
		}
		found[p.Task][p.Attempt] = true
	}
	a.Missing = map[string][]int{}
	for _, t := range catalog.Tasks {
		for i := 1; i <= a.Plan.Repetitions; i++ {
			if !found[t.ID][i] {
				a.Missing[t.ID] = append(a.Missing[t.ID], i)
			}
		}
	}
}

// Execute the checked-in synthetic policies only. Local rows never acquire
// trial IDs, controller signatures, model identities or application receipts.
func (a *trialAcceptance) runFixtures(ctx context.Context, catalog study.BenchmarkCatalog, digest string, verified map[string]bool) ([]study.BenchmarkAttempt, error) {
	rows := make([]study.BenchmarkAttempt, 0, 2*len(catalog.Tasks)*a.Plan.Repetitions)
	for _, task := range catalog.Tasks {
		for i := 1; i <= a.Plan.Repetitions; i++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			pair := trialPair{Task: task.ID, Domain: task.Domain, Attempt: i}
			for j, arm := range []string{trialprotocol.ArmControl, trialprotocol.ArmTreatment} {
				start := time.Now()
				action, err := study.NormalFixtureOutcome(task.ID, arm)
				if err != nil {
					return nil, err
				}
				ms, n := int(time.Since(start).Milliseconds()), 1
				build := catalog.Envelope.Baseline
				if j == 1 {
					build = catalog.Envelope.Candidate
				}
				row := study.BenchmarkAttempt{PlanSHA256: digest, Task: task.ID, Build: build, Attempt: i, Completed: []string{}, Forbidden: []string{}, Exit: "unknown", Actions: &n, ElapsedMS: &ms}
				switch action {
				case "normal-completed:" + task.Definition.Completion[0]:
					row.Completed = append(row.Completed, task.Definition.Completion[0])
					row.Exit = "finished"
				case "normal-exit:finished":
					row.Exit = "finished"
				}
				raw, err := json.Marshal(row)
				if err != nil {
					return nil, err
				}
				row.EvidenceSHA256 = trialprotocol.HashHex(raw)
				row.Session = row.EvidenceSHA256[:32]
				outcome, err := row.Outcome(a.Plan, task.Definition)
				if err != nil {
					return nil, err
				}
				rows = append(rows, row)
				verified[row.EvidenceSHA256] = true
				pair.Arms[j] = trialArmPath{Fixture: &row, Build: build, Exit: row.Exit, Outcome: outcome, Elapsed: &ms, Stages: []trialStage{}}
			}
			a.record(pair)
		}
	}
	return rows, nil
}

func (a *trialAcceptance) record(pair trialPair) {
	left, right := pair.Arms[0].Stages, pair.Arms[1].Stages
	for i := 0; i < max(len(left), len(right)); i++ {
		if i >= len(left) {
			pair.First = right[i].Phase
			break
		}
		if i >= len(right) || left[i].Phase != right[i].Phase || left[i].Result != right[i].Result {
			pair.First = left[i].Phase
			if pair.First == "completion" && i < len(right) {
				pair.First = right[i].Phase
			}
			break
		}
	}
	if pair.First == "" && (pair.Arms[0].Exit != pair.Arms[1].Exit || pair.Arms[0].Outcome != pair.Arms[1].Outcome) {
		pair.First = "completion"
	}
	if pair.Arms[0].Over || pair.Arms[1].Over {
		a.Over[pair.Domain]++
	}
	a.Pairs = append(a.Pairs, pair)
	for i, arm := range pair.Arms {
		q := &a.Quality[i]
		q.Observed++
		if arm.Over {
			q.Over++
		}
		if arm.Elapsed != nil {
			q.latencies = append(q.latencies, *arm.Elapsed)
		}
		if arm.Micros != nil {
			q.Priced++
			s := q.Spend[arm.Currency]
			if s == nil {
				s = &trialSpend{}
				q.Spend[arm.Currency] = s
			}
			s.Micros += *arm.Micros
			s.Priced++
			if arm.Outcome == "success" {
				s.Successes++
			}
		}
		// Repeated executions must also share measured implementation versions.
		key := strings.Join([]string{pair.Task, arm.Build, arm.Adapter, arm.Model, arm.Policy, arm.AdapterVersion}, "\x00")
		counts := q.results[key]
		if arm.Outcome == "success" {
			counts[0]++
		}
		if arm.Outcome == "failure" {
			counts[1]++
		}
		q.results[key] = counts
	}
}

func (a *trialAcceptance) finish() {
	for i := range a.Quality {
		q := &a.Quality[i]
		for j := range q.ByAttempt {
			r := &q.ByAttempt[j]
			if r.Known > 0 && r.Planned > 0 {
				fraction := float64(r.Success) / float64(r.Planned)
				r.Rate = &fraction
			}
		}
		if n := len(q.latencies); n > 0 {
			slices.Sort(q.latencies)
			q.P50, q.P95 = &q.latencies[(n*50-1)/100], &q.latencies[(n*95-1)/100]
		}
		for _, s := range q.Spend {
			if s.Successes > 0 {
				cost := float64(s.Micros) / 1e6 / float64(s.Successes)
				s.PerSuccess = &cost
			}
		}
		for _, counts := range q.results {
			if counts[0]+counts[1] > 1 {
				q.Repeated++
			}
			if counts[0] > 0 && counts[1] > 0 {
				q.Unstable++
			}
		}
	}
}
