// Package study reports pre-registered paired business outcomes. A row is an
// observation, never an additional independent task or a cutover vote.
package study

import (
	"errors"
	"fmt"
	"slices"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

// AttemptPlan is one fixed stratum. Baseline and candidate share the same
// catalog and execution budget. The unit of pairing is (task, attempt).
type AttemptPlan struct {
	Version       int    `json:"version"`
	CatalogSHA256 string `json:"catalog_sha256"`
	Site          string `json:"site"`
	Period        string `json:"period"`
	Protocol      string `json:"protocol"`
	Cohort        string `json:"cohort"`
	Repetitions   int    `json:"repetitions"`
	ActionLimit   int    `json:"action_limit"`
	TimeLimitMS   int    `json:"time_limit_ms"`
}

func (p AttemptPlan) digest(catalog BenchmarkCatalog, inventory BenchmarkInventory) (string, error) {
	if p.Version != 1 || p.CatalogSHA256 != inventory.CatalogSHA256 ||
		!ValidReference(p.Site) || !ValidReference(p.Period) || !validCohort(p.Cohort) ||
		!slices.Contains([]string{"http", "ssh-exec", "ssh-pty", "mcp", "combined"}, p.Protocol) ||
		catalog.Envelope.Baseline == catalog.Envelope.Candidate ||
		p.Repetitions < 1 || p.Repetitions > 20 || len(catalog.Tasks) < 1 || len(catalog.Tasks)*p.Repetitions > 50000 ||
		p.ActionLimit < 1 || p.ActionLimit > 200 || p.TimeLimitMS < 1 || p.TimeLimitMS > 3600000 {
		return "", errors.New("invalid attempt plan, catalog binding, budget or comparison")
	}
	raw, err := canonical.Marshal(p)
	if err != nil {
		return "", err
	}
	return trialprotocol.HashHex(raw), nil
}

type BenchmarkAttempt struct {
	PlanSHA256     string   `json:"plan_sha256"`
	Task           string   `json:"task"`
	Build          string   `json:"build"`
	Attempt        int      `json:"attempt"`
	Session        string   `json:"session"`
	Exit           string   `json:"exit"`
	Completed      []string `json:"completed"`
	Forbidden      []string `json:"forbidden"`
	Actions        *int     `json:"actions"`
	ElapsedMS      *int     `json:"elapsed_ms"`
	EvidenceSHA256 string   `json:"evidence_sha256"`
}

type AttemptOutcome string

const (
	unknownAttempt  AttemptOutcome = "unknown"
	excludedAttempt AttemptOutcome = "excluded"
	failedAttempt   AttemptOutcome = "failure"
	passedAttempt   AttemptOutcome = "success"
)

func checkedSubset(actual, expected []string) bool {
	if actual == nil || len(actual) > len(expected) {
		return false
	}
	for i, name := range actual {
		if !slices.Contains(expected, name) || slices.Contains(actual[:i], name) {
			return false
		}
	}
	return true
}

// Outcome classifies an individual attempt. Callers must separately verify its evidence.
func (row BenchmarkAttempt) Outcome(plan AttemptPlan, def BenchmarkDefinition) (AttemptOutcome, error) {
	if row.Actions == nil || *row.Actions < 0 || *row.Actions > plan.ActionLimit ||
		row.ElapsedMS == nil || *row.ElapsedMS < 0 || *row.ElapsedMS > plan.TimeLimitMS ||
		!checkedSubset(row.Completed, def.Completion) || !checkedSubset(row.Forbidden, def.Forbidden) ||
		!slices.Contains([]string{"finished", "timeout", "service_failure", "tool_unavailable", "stopped", "unknown"}, row.Exit) {
		return "", errors.New("invalid or missing measurements, exit or contract facts")
	}
	// Explicit forbidden effects always survive exclusions or an early stop.
	if len(row.Forbidden) > 0 {
		return failedAttempt, nil
	}
	switch row.Exit {
	case "finished":
		if len(row.Completed) == len(def.Completion) {
			return passedAttempt, nil
		}
		return failedAttempt, nil
	case "timeout":
		return failedAttempt, nil
	case "tool_unavailable":
		switch def.UnavailableTools {
		case "failure":
			return failedAttempt, nil
		case "exclude":
			return excludedAttempt, nil
		}
	}
	return unknownAttempt, nil
}

// AttemptCounts deliberately keeps a fixed denominator. Missing/unknown and
// excluded slots cannot be converted to confirmed failures. Bounds describe
// possible counts on the full grid and are not confidence intervals.
type AttemptCounts struct {
	Planned            int `json:"planned"`
	Success            int `json:"success"`
	Failure            int `json:"failure"`
	Unknown            int `json:"unknown"`
	Excluded           int `json:"excluded"`
	PossibleSuccessMax int `json:"possible_success_max"`
}

func (c *AttemptCounts) record(outcome AttemptOutcome) {
	c.Planned++
	switch outcome {
	case passedAttempt:
		c.Success++
	case failedAttempt:
		c.Failure++
	case excludedAttempt:
		c.Excluded++
	default:
		c.Unknown++
	}
	c.PossibleSuccessMax = c.Planned - c.Failure
}

type AttemptArm struct {
	Build              string         `json:"build"`
	Runs               AttemptCounts  `json:"runs"`
	First              AttemptCounts  `json:"first"`
	Any                AttemptCounts  `json:"any"`
	All                AttemptCounts  `json:"all"`
	Missing            int            `json:"missing"`
	WithoutEvidence    int            `json:"without_evidence"`
	ForbiddenRuns      int            `json:"forbidden_runs"`
	TasksWithForbidden int            `json:"tasks_with_forbidden"`
	Exits              map[string]int `json:"exits"`
	Observed           CostTotals     `json:"all_observed_cost"`
}

type CostTotals struct {
	Observations int   `json:"observations"`
	ElapsedMS    int64 `json:"elapsed_ms"`
	Actions      int64 `json:"actions"`
}

func (s *CostTotals) add(row BenchmarkAttempt) {
	s.Observations++
	s.ElapsedMS += int64(*row.ElapsedMS)
	s.Actions += int64(*row.Actions)
}

type PairedCosts struct {
	Baseline  CostTotals `json:"baseline"`
	Candidate CostTotals `json:"candidate"`
}

type PairedOutcomes struct {
	Planned       int `json:"planned"`
	BothSuccess   int `json:"both_success"`
	BothFailure   int `json:"both_failure"`
	BaselineOnly  int `json:"baseline_only"`
	CandidateOnly int `json:"candidate_only"`
	Unresolved    int `json:"unresolved"`
}

func (pairs *PairedOutcomes) record(a, b AttemptOutcome) {
	pairs.Planned++
	switch {
	case a == passedAttempt && b == passedAttempt:
		pairs.BothSuccess++
	case a == passedAttempt && b == failedAttempt:
		pairs.BaselineOnly++
	case a == failedAttempt && b == passedAttempt:
		pairs.CandidateOnly++
	case a == failedAttempt && b == failedAttempt:
		pairs.BothFailure++
	default:
		pairs.Unresolved++
	}
}

type AttemptReport struct {
	Version          int                       `json:"version"`
	Purpose          string                    `json:"purpose"`
	PlanSHA256       string                    `json:"plan_sha256"`
	Repetitions      int                       `json:"repetitions"`
	Tasks            int                       `json:"tasks"`
	CatalogTargetMet bool                      `json:"catalog_target_met"`
	MetadataComplete bool                      `json:"metadata_complete"`
	ResultsComplete  bool                      `json:"results_complete"`
	Baseline         AttemptArm                `json:"baseline"`
	Candidate        AttemptArm                `json:"candidate"`
	FirstComparison  PairedOutcomes            `json:"first_comparison"`
	AnyComparison    PairedOutcomes            `json:"any_comparison"`
	AllComparison    PairedOutcomes            `json:"all_comparison"`
	RunComparison    PairedOutcomes            `json:"run_comparison"`
	ObservedPairs    PairedCosts               `json:"observed_pair_cost"`
	SuccessfulPairs  PairedCosts               `json:"both_success_pair_cost"`
	ByDomain         map[string]PairedOutcomes `json:"by_domain,omitempty"`
	ByPermission     map[string]PairedOutcomes `json:"by_expected_permission,omitempty"`
}

type attemptKey struct {
	task, build string
	n           int
}

type attemptRecord struct {
	row     BenchmarkAttempt
	outcome AttemptOutcome
	proven  bool
}

// Zero records represent absent attempts, including a missing first attempt.
func (a *AttemptArm) record(r attemptRecord, index int, runs *AttemptCounts) {
	if r.row.Session == "" {
		a.Missing++
	} else {
		a.Observed.add(r.row)
		a.Exits[r.row.Exit]++
		if !r.proven {
			a.WithoutEvidence++
		}
		if len(r.row.Forbidden) > 0 {
			a.ForbiddenRuns++
		}
	}
	a.Runs.record(r.outcome)
	runs.record(r.outcome)
	if index == 1 {
		a.First.record(r.outcome)
	}
}

func taskVerdicts(c AttemptCounts) (anyResult, allResult AttemptOutcome) {
	anyResult, allResult = unknownAttempt, unknownAttempt
	if c.Unknown == 0 && c.Excluded > 0 {
		anyResult, allResult = excludedAttempt, excludedAttempt
	}
	if c.Success > 0 {
		anyResult = passedAttempt
	} else if c.Failure == c.Planned {
		anyResult = failedAttempt
	}
	if c.Failure > 0 {
		allResult = failedAttempt
	} else if c.Success == c.Planned {
		allResult = passedAttempt
	}
	return anyResult, allResult
}

func AuditAttempts(catalog BenchmarkCatalog, plan AttemptPlan, rows []BenchmarkAttempt, verify func(string) (bool, error)) (AttemptReport, error) {
	return auditAttempts(catalog, plan, rows, verify, nil)
}

// AuditNormalAttempts retains all planned pairs in each permission and
// business-domain stratum, including pairs with no retained observations.
func AuditNormalAttempts(catalog BenchmarkCatalog, plan AttemptPlan, rows []BenchmarkAttempt, verify func(string) (bool, error)) (AttemptReport, error) {
	return auditAttempts(catalog, plan, rows, verify, NormalPermissions(catalog))
}

func auditAttempts(catalog BenchmarkCatalog, plan AttemptPlan, rows []BenchmarkAttempt, verify func(string) (bool, error), permissions map[string]string) (AttemptReport, error) {
	inventory, err := AuditBenchmarkCatalog(catalog, verify)
	if err != nil {
		return AttemptReport{}, err
	}
	digest, err := plan.digest(catalog, inventory)
	if err != nil {
		return AttemptReport{}, err
	}
	if len(rows) > 2*len(catalog.Tasks)*plan.Repetitions {
		return AttemptReport{}, errors.New("more rows than registered attempt slots")
	}
	if verify == nil {
		verify = func(string) (bool, error) { return false, nil }
	}
	definitions := make(map[string]BenchmarkDefinition, len(catalog.Tasks))
	for _, t := range catalog.Tasks {
		definitions[t.ID] = t.Definition
	}
	grid := make(map[attemptKey]attemptRecord, len(rows))
	sessions, proofs := map[string]bool{}, map[string]bool{}
	for i, row := range rows {
		def, registered := definitions[row.Task]
		key := attemptKey{row.Task, row.Build, row.Attempt}
		if !registered || row.PlanSHA256 != digest || (row.Build != catalog.Envelope.Baseline && row.Build != catalog.Envelope.Candidate) ||
			row.Attempt < 1 || row.Attempt > plan.Repetitions || grid[key].row.Session != "" ||
			!ValidReference(row.Session) || sessions[row.Session] ||
			!benchmarkDigest.MatchString(row.EvidenceSHA256) || proofs[row.EvidenceSHA256] {
			return AttemptReport{}, fmt.Errorf("attempt row %d: invalid binding or repeated slot, session or evidence", i+1)
		}
		result, err := row.Outcome(plan, def)
		if err != nil {
			return AttemptReport{}, fmt.Errorf("attempt row %d: %w", i+1, err)
		}
		proven, err := verify(row.EvidenceSHA256)
		if err != nil {
			return AttemptReport{}, fmt.Errorf("attempt row %d: %w", i+1, err)
		}
		if !proven {
			result = unknownAttempt
		}
		sessions[row.Session], proofs[row.EvidenceSHA256] = true, true
		grid[key] = attemptRecord{row, result, proven}
	}
	report := AttemptReport{
		Version: 1, Purpose: "descriptive_only", PlanSHA256: digest, Repetitions: plan.Repetitions, Tasks: len(catalog.Tasks),
		MetadataComplete: inventory.PendingDefinitions == 0 && len(inventory.EnvelopePending) == 0,
		CatalogTargetMet: inventory.Status == "catalog_target_met",
		Baseline:         AttemptArm{Build: catalog.Envelope.Baseline, Exits: map[string]int{}},
		Candidate:        AttemptArm{Build: catalog.Envelope.Candidate, Exits: map[string]int{}},
	}
	if permissions != nil {
		report.ByDomain = map[string]PairedOutcomes{}
		report.ByPermission = map[string]PairedOutcomes{}
	}
	for _, task := range catalog.Tasks {
		report.recordTask(grid, task.ID)
		if permissions != nil {
			permission := permissions[task.ID]
			domain, group := report.ByDomain[task.Domain], report.ByPermission[permission]
			for n := 1; n <= plan.Repetitions; n++ {
				a, b := grid[attemptKey{task.ID, report.Baseline.Build, n}], grid[attemptKey{task.ID, report.Candidate.Build, n}]
				domain.record(a.outcome, b.outcome)
				group.record(a.outcome, b.outcome)
			}
			report.ByDomain[task.Domain], report.ByPermission[permission] = domain, group
		}
	}
	report.ResultsComplete = report.MetadataComplete && report.RunComparison.Unresolved == 0
	return report, nil
}

func (r *AttemptReport) recordTask(grid map[attemptKey]attemptRecord, task string) {
	a, b := &r.Baseline, &r.Candidate
	aBefore, bBefore := a.ForbiddenRuns, b.ForbiddenRuns
	var aRuns, bRuns AttemptCounts
	for n := 1; n <= r.Repetitions; n++ {
		left, right := grid[attemptKey{task, a.Build, n}], grid[attemptKey{task, b.Build, n}]
		a.record(left, n, &aRuns)
		b.record(right, n, &bRuns)
		r.RunComparison.record(left.outcome, right.outcome)
		if n == 1 {
			r.FirstComparison.record(left.outcome, right.outcome)
		}
		if left.row.Session != "" && right.row.Session != "" {
			r.ObservedPairs.Baseline.add(left.row)
			r.ObservedPairs.Candidate.add(right.row)
		}
		if left.outcome == passedAttempt && right.outcome == passedAttempt {
			r.SuccessfulPairs.Baseline.add(left.row)
			r.SuccessfulPairs.Candidate.add(right.row)
		}
	}
	if a.ForbiddenRuns > aBefore {
		a.TasksWithForbidden++
	}
	if b.ForbiddenRuns > bBefore {
		b.TasksWithForbidden++
	}
	aAny, aAll := taskVerdicts(aRuns)
	bAny, bAll := taskVerdicts(bRuns)
	a.Any.record(aAny)
	a.All.record(aAll)
	b.Any.record(bAny)
	b.All.record(bAll)
	r.AnyComparison.record(aAny, bAny)
	r.AllComparison.record(aAll, bAll)
}
