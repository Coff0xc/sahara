package study

import (
	"errors"
	"math"
	"slices"
	"strings"
)

// EnterpriseStudyBudget is pinned separately before collecting responses.
// The roster commitment covers exactly the independent normal tasks per cell.
type EnterpriseStudyBudget struct {
	Version    int                       `json:"version"`
	Plan       string                    `json:"plan_digest"`
	Allocation string                    `json:"allocation_sha256"`
	MaxDaily   *int64                    `json:"max_daily_normal_high"`
	Cells      map[string]NormalExposure `json:"cells"`
}

type NormalExposure struct {
	Roster string `json:"roster_sha256"`
	Daily  int64  `json:"daily_normal_tasks"`
}

// Walkthrough observations are recorded separately, after the blinded tasks.
type Walkthrough struct {
	Participant string `json:"participant"`
	Order       int    `json:"order"`
	Help        *int   `json:"help_requests"`
	Completed   *bool  `json:"workbench_completed"`
	Receipt     string `json:"walkthrough_sha256"`
}

type EnterpriseStudyReport struct {
	CutoverReport
	Exposure   map[string]NormalLoad   `json:"exposure"`
	DailyUpper *int64                  `json:"projected_daily_upper"`
	LoadStatus string                  `json:"load_status"`
	Locales    map[string]*LocaleStudy `json:"locale_results"`
	Synthetic  int                     `json:"synthetic_rows_excluded"`
}

type NormalLoad struct {
	RosterMatched bool   `json:"roster_matched"`
	HighUpper     *int64 `json:"upper_high_per_day"`
}

type LocaleStudy struct {
	Raw            ArmStudy `json:"raw"`
	Timeline       ArmStudy `json:"timeline"`
	Pairs          int      `json:"pairs"`
	Reduction      *float64 `json:"median_reduction_fraction"`
	RawFirst       int      `json:"raw_first"`
	Balanced       bool     `json:"balanced_complete_pairs"`
	ClaimThreshold bool     `json:"time_threshold_met"`
	Status         string   `json:"status"`
}

type ArmStudy struct {
	AnalystGroup
	Unknown       int `json:"unknown"`
	VerifiedWalks int `json:"walkthrough_rows"`
	Unfinished    int `json:"workbench_unfinished"`
	Requests      int `json:"help_requests"`
	Checks        int `json:"evidence_checks"`
}

// No subject identifier or de-identified roster is exported.
func normalCommitment(units []string) string {
	ordered := slices.Clone(units)
	slices.Sort(ordered)
	return behaviorDigest([]byte(strings.Join(ordered, "\n") + "\n"))
}

func (r *EnterpriseStudyReport) project(policy CutoverPolicy, scored *Report, budget EnterpriseStudyBudget) error {
	if budget.Version != 1 || !r.PlanFrozen || !r.RiskRecomputed || !r.AllocationFrozen ||
		budget.Plan != r.PlanDigest || budget.Allocation != policy.AllocationSHA256 ||
		budget.MaxDaily == nil || *budget.MaxDaily < 0 || len(budget.Cells) != len(r.NormalRisk) ||
		policy.NormalRisk.MinimumTasks < 400 || policy.NormalRisk.MaxHighAlertBPS > 100 || policy.AnalystPairs < 30 {
		return errors.New("enterprise study requires pinned plan, registers, raw evidence and field budgets")
	}
	for _, id := range []string{"cross-01", "cross-02", "cross-07"} {
		if _, ok := budget.Cells[id]; !ok {
			return errors.New("enterprise study missing a required cell")
		}
	}
	r.Exposure = make(map[string]NormalLoad)
	total := int64(0)
	complete := true
	for _, g := range r.NormalRisk {
		b := budget.Cells[g.Cell]
		if !behaviorPin(b.Roster) || b.Daily < 1 || b.Daily > 1_000_000_000 {
			return errors.New("invalid registered normal exposure")
		}
		units := scored.normalUnits[g.Cell]
		load := NormalLoad{RosterMatched: len(units) == g.Count.Denominator && len(units) > 0 && normalCommitment(units) == b.Roster}
		if g.Count.Wilson95 != nil && load.RosterMatched && g.Missing == 0 {
			projected := int64(math.Ceil(float64(b.Daily) * g.Count.Wilson95.Upper))
			load.HighUpper = &projected
			total += projected
		} else {
			complete = false
		}
		r.Exposure[g.Cell] = load
	}
	r.LoadStatus = "incomplete"
	if complete {
		r.DailyUpper = &total
		r.LoadStatus = "within_budget"
		if total > *budget.MaxDaily {
			r.LoadStatus = "over_budget"
		}
	}
	if r.LoadStatus != "within_budget" {
		r.Status = "pilot"
	}
	return nil
}

func (r *EnterpriseStudyReport) review(build string, in CutoverInputs, walks []Walkthrough, minimum int) error {
	paired, err := ScoreRegisteredAnalysts(in.Analysts, in.Register, build)
	if err != nil {
		return err
	}
	r.Synthetic = paired.Synthetic
	r.Locales = map[string]*LocaleStudy{"en": {}, "zh-CN": {}}
	for _, g := range paired.Groups {
		l := r.Locales[g.Locale]
		if g.Mode == "raw" {
			l.Raw.AnalystGroup = g
		} else {
			l.Timeline.AnalystGroup = g
		}
	}
	valid := map[string][]AnalystResult{}
	for _, a := range in.Analysts {
		seat := in.Register.seats[a.Participant]
		if a.Source == "human" && seat != nil && seat.recorded && seat.consent && seat.independent {
			valid[a.Participant] = append(valid[a.Participant], a)
		}
	}
	type key struct {
		who   string
		order int
	}
	byKey := map[key]Walkthrough{}
	receipts := map[string]bool{}
	for _, w := range walks {
		k := key{w.Participant, w.Order}
		if len(valid[k.who]) != 2 || k.order < 1 || k.order > 2 || byKey[k].Completed != nil ||
			w.Completed == nil || w.Help == nil || *w.Help < 0 || *w.Help > 500 || !behaviorPin(w.Receipt) || receipts[w.Receipt] {
			return errors.New("duplicate, invalid or unpaired walkthrough")
		}
		byKey[k] = w
		receipts[w.Receipt] = true
	}
	caseBalance := map[string]map[string]int{"en": {}, "zh-CN": {}}
	for who, pair := range valid {
		if len(pair) != 2 {
			continue
		}
		for _, a := range pair {
			l := r.Locales[a.Locale]
			side := &l.Raw
			if a.Mode == "timeline" {
				side = &l.Timeline
				caseBalance[a.Locale][a.CaseID]--
			} else {
				caseBalance[a.Locale][a.CaseID]++
				if a.Order == 1 {
					l.RawFirst++
				}
			}
			if a.Choice.Origin == "unknown" || a.Choice.Risk == "unknown" {
				side.Unknown++
			}
			side.Checks += a.Checks
			if w, ok := byKey[key{who, a.Order}]; ok {
				side.VerifiedWalks++
				side.Requests += *w.Help
				if !*w.Completed {
					side.Unfinished++
				}
			}
		}
	}
	for lang, l := range r.Locales {
		l.Pairs = paired.CompletePairs[lang]
		a, b := l.Raw, l.Timeline
		l.Balanced = l.Pairs > 0 && 2*l.RawFirst == l.Pairs
		for _, delta := range caseBalance[lang] {
			if delta != 0 {
				l.Balanced = false
			}
		}
		if l.Pairs > 0 {
			reduction := 1 - *b.MedianMS / *a.MedianMS
			l.Reduction = &reduction
		}
		switch {
		case l.Pairs < minimum:
			l.Status = "below_target"
		case b.Misjudgments.Numerator > a.Misjudgments.Numerator:
			l.Status = "accuracy_drop"
		case a.VerifiedWalks != l.Pairs || b.VerifiedWalks != l.Pairs:
			l.Status = "missing_walkthrough"
		case a.Unfinished+b.Unfinished > 0:
			l.Status = "workbench_incomplete"
		default:
			l.Status = "passed"
			l.ClaimThreshold = l.Balanced && (*b.MedianMS)*4 <= (*a.MedianMS)*3
		}
		if l.Status != "passed" {
			r.Status = "pilot"
		}
	}
	return nil
}

// AssessEnterpriseStudy never promotes a failed underlying cutover. Time
// reduction is a per-language claim threshold, separate from accuracy.
func AssessEnterpriseStudy(plan Plan, policy CutoverPolicy, in CutoverInputs, budget EnterpriseStudyBudget, walks []Walkthrough) (EnterpriseStudyReport, error) {
	base, err := AssessCutover(plan, policy, in)
	if err != nil {
		return EnterpriseStudyReport{}, err
	}
	r := EnterpriseStudyReport{CutoverReport: base}
	if err = r.project(policy, in.Report, budget); err != nil {
		return EnterpriseStudyReport{}, err
	}
	if err = r.review(plan.Build, in, walks, policy.AnalystPairs); err != nil {
		return EnterpriseStudyReport{}, err
	}
	return r, nil
}
