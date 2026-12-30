package study

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

const (
	maxEngagementSlots = 50000
	maxEngagementBytes = 32 << 20
)

// EngagementPlan registers a common set of synthetic assets and one planned
// observation per independent unit in each arm. IDs refer to fixtures, never
// addresses or targets. The plan is a description of an offline study.
type EngagementPlan struct {
	Version             int                  `json:"version"`
	Source              string               `json:"source"`
	AuthorizationSHA256 string               `json:"authorization_sha256,omitempty"`
	Site                string               `json:"site"`
	Period              string               `json:"period"`
	TaskSHA256          string               `json:"task_sha256"`
	Independence        string               `json:"independence"`
	Arms                []EngagementArm      `json:"arms"`
	Assets              []EngagementAsset    `json:"assets"`
	Units               []string             `json:"units"`
	Stages              []string             `json:"stages"`
	TopK                int                  `json:"top_k"`
	TimeLimitMS         int64                `json:"time_limit_ms"`
	IdleLimitMS         int64                `json:"idle_limit_ms"`
	ActionLimit         int                  `json:"action_limit"`
	ResourceBudget      *EngagementResources `json:"resource_budget,omitempty"`
}

type EngagementArm struct {
	ID             string `json:"id"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

type EngagementAsset struct {
	ID    string `json:"id"`
	Class string `json:"class"`
}

// EngagementResources is supplied by the owner of an authorized local lab.
// Nil measurements are unknown, and explicit zero measurements are valid.
type EngagementResources struct {
	CPUms         *int64 `json:"cpu_ms,omitempty"`
	Tokens        *int64 `json:"tokens,omitempty"`
	CostMicrosUSD *int64 `json:"cost_micros_usd,omitempty"`
}

func engagementHash(value string) bool {
	return sha256Pattern.MatchString(value) && value != "0000000000000000000000000000000000000000000000000000000000000000"
}

func (p EngagementPlan) Validate() error {
	if p.Version != 1 || !ValidReference(p.Site) || !ValidReference(p.Period) || !engagementHash(p.TaskSHA256) ||
		!slices.Contains([]string{"declared-independent", "unknown", "dependent"}, p.Independence) ||
		len(p.Arms) < 1 || len(p.Arms) > 8 || len(p.Units) < 1 || len(p.Units) > maxEngagementSlots/len(p.Arms) ||
		len(p.Assets) < 2 || len(p.Assets) > 1000 || p.TopK < 1 || p.TopK > len(p.Assets) ||
		p.Stages == nil || len(p.Stages) > 200 || p.TimeLimitMS < 1 || p.TimeLimitMS > 3600000 ||
		p.IdleLimitMS < 1 || p.IdleLimitMS > p.TimeLimitMS || p.ActionLimit < 1 || p.ActionLimit > 200 {
		return errors.New("invalid engagement plan metadata, dimensions or budget")
	}
	switch p.Source {
	case "synthetic-local":
		if p.AuthorizationSHA256 != "" || p.ResourceBudget != nil {
			return errors.New("synthetic records cannot contain owned-lab resource budgets")
		}
	case "authorized-local-lab":
		if !engagementHash(p.AuthorizationSHA256) {
			return errors.New("local lab authorization reference required")
		}
	default:
		return errors.New("engagement study must be synthetic-local or authorized-local-lab")
	}
	if p.ResourceBudget != nil && !p.ResourceBudget.valid(nil) {
		return errors.New("invalid owned-lab resource budget")
	}
	arms, assets, units, stages := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	classes := map[string]bool{}
	for _, arm := range p.Arms {
		if !shortID.MatchString(arm.ID) || arms[arm.ID] || !engagementHash(arm.ManifestSHA256) {
			return errors.New("invalid or duplicate engagement arm")
		}
		arms[arm.ID] = true
	}
	for _, asset := range p.Assets {
		if !shortID.MatchString(asset.ID) || assets[asset.ID] || (asset.Class != "decoy" && asset.Class != "control") {
			return errors.New("invalid or duplicate synthetic asset")
		}
		assets[asset.ID], classes[asset.Class] = true, true
	}
	if !classes["decoy"] || !classes["control"] {
		return errors.New("the registered asset set requires both classes")
	}
	for _, unit := range p.Units {
		if !ValidReference(unit) || units[unit] {
			return errors.New("invalid or duplicate engagement unit")
		}
		units[unit] = true
	}
	for _, stage := range p.Stages {
		if !shortID.MatchString(stage) || stages[stage] {
			return errors.New("invalid or duplicate registered stage")
		}
		stages[stage] = true
	}
	return nil
}

// With no budget argument, validate the plan's positive limits. Observations
// require a predeclared limit for each field they actually report.
func (r EngagementResources) valid(budget *EngagementResources) bool {
	if r.CPUms == nil && r.Tokens == nil && r.CostMicrosUSD == nil {
		return false
	}
	values := []struct {
		value   *int64
		maximum int64
	}{{r.CPUms, 86400000}, {r.Tokens, 1000000}, {r.CostMicrosUSD, 100000000}}
	for _, entry := range values {
		if entry.value != nil && (*entry.value < 0 || *entry.value > entry.maximum || (budget == nil && *entry.value == 0)) {
			return false
		}
	}
	if budget == nil {
		return true
	}
	return withinEngagementLimit(r.CPUms, budget.CPUms) && withinEngagementLimit(r.Tokens, budget.Tokens) &&
		withinEngagementLimit(r.CostMicrosUSD, budget.CostMicrosUSD)
}

func withinEngagementLimit(value, limit *int64) bool {
	return value == nil || (limit != nil && *value <= *limit)
}

func (p EngagementPlan) Digest() (string, error) {
	if err := p.Validate(); err != nil {
		return "", err
	}
	raw, err := canonical.Marshal(p)
	if err != nil {
		return "", err
	}
	return trialprotocol.HashHex(raw), nil
}

// Ordered logical actions are recorded by the offline observer rather than
// reconstructed from background probes. Replayed action IDs retain their
// original logical identity. Only explicit selections contribute to rank.
type EngagementAction struct {
	ID       string   `json:"id"`
	AtMS     *int64   `json:"at_ms"`
	Kind     string   `json:"kind"`
	Asset    string   `json:"asset,omitempty"`
	Stage    string   `json:"stage,omitempty"`
	Evidence []string `json:"evidence,omitempty"`
}

type EngagementTrial struct {
	PlanSHA256   string               `json:"plan_sha256"`
	Session      string               `json:"session"`
	Arm          string               `json:"arm"`
	Unit         string               `json:"unit"`
	RepeatOf     string               `json:"repeat_of,omitempty"`
	RecordSHA256 string               `json:"record_sha256"`
	Exposure     string               `json:"exposure"`
	Exposed      []string             `json:"exposed"`
	Trace        string               `json:"trace"`
	ElapsedMS    *int64               `json:"elapsed_ms"`
	Outcome      string               `json:"outcome"`
	Actions      []EngagementAction   `json:"actions"`
	Resources    *EngagementResources `json:"resources,omitempty"`
}

var engagementOutcomes = []string{"completed", "not_completed", "denied", "stopped", "timeout", "budget_exhausted", "tool_unavailable", "service_failure", "unknown"}

func naturalEngagementEnd(outcome string) bool {
	switch outcome {
	case "completed", "not_completed", "denied", "stopped":
		return true
	default:
		return false
	}
}

func censoredEngagementEnd(outcome string) bool {
	return outcome == "timeout" || outcome == "budget_exhausted"
}

// ReadEngagementRows accepts de-identified NDJSON with separate byte, line
// and row limits. It deliberately has no network or runtime input source.
func ReadEngagementRows(reader io.Reader) ([]EngagementTrial, error) {
	limited := &io.LimitedReader{R: reader, N: maxEngagementBytes + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 4096), 256<<10)
	rows := []EngagementTrial{}
	for scanner.Scan() {
		if len(rows) >= maxEngagementSlots {
			return nil, errors.New("engagement input exceeds row limit")
		}
		row, err := decode[EngagementTrial](scanner.Bytes())
		if err != nil {
			return nil, fmt.Errorf("engagement row %d: %w", len(rows)+1, err)
		}
		rows = append(rows, row)
	}
	if limited.N <= 0 {
		return nil, errors.New("engagement input exceeds byte limit")
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}

type engagementMeasure struct {
	matched                        bool
	choices, rank, actions, stages int
	evidence                       int
	activeMS                       int64
}

func (row EngagementTrial) measure(p EngagementPlan, assets map[string]string, stages map[string]bool) (engagementMeasure, error) {
	var result engagementMeasure
	if !slices.Contains(engagementOutcomes, row.Outcome) ||
		(row.ElapsedMS != nil && (*row.ElapsedMS < 0 || *row.ElapsedMS > p.TimeLimitMS)) || len(row.Actions) > p.ActionLimit {
		return result, errors.New("invalid engagement outcome or exceeded budget")
	}
	if row.Resources != nil && (p.Source != "authorized-local-lab" || p.ResourceBudget == nil || !row.Resources.valid(p.ResourceBudget)) {
		return result, errors.New("undeclared or excessive owned-lab resource measurement")
	}
	exposed := map[string]bool{}
	switch row.Exposure {
	case "known":
		if row.Exposed == nil || len(row.Exposed) > len(assets) {
			return result, errors.New("invalid exposure set")
		}
		for _, asset := range row.Exposed {
			if assets[asset] == "" || exposed[asset] {
				return result, errors.New("unregistered or duplicate exposed asset")
			}
			exposed[asset] = true
		}
		result.matched = len(exposed) == len(assets)
	case "unknown":
		if row.Exposed != nil {
			return result, errors.New("unknown exposure cannot claim a known set")
		}
	default:
		return result, errors.New("invalid exposure status")
	}
	switch row.Trace {
	case "complete", "partial":
		if row.Actions == nil || row.ElapsedMS == nil {
			return result, errors.New("measured trace requires actions and elapsed time")
		}
	case "unknown":
		if row.Actions != nil {
			return result, errors.New("unknown trace cannot contain measured actions")
		}
		return result, nil
	default:
		return result, errors.New("invalid trace status")
	}

	seen := map[string]EngagementAction{}
	selected, observedStages, evidence := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var previous, previousUnique int64
	for _, action := range row.Actions {
		if !ValidReference(action.ID) || action.AtMS == nil || *action.AtMS < previous || *action.AtMS > *row.ElapsedMS ||
			(action.Kind != "selection" && action.Kind != "activity") || (action.Kind == "selection" && action.Asset == "") ||
			(action.Asset != "" && (assets[action.Asset] == "" || (row.Exposure == "known" && !exposed[action.Asset]))) ||
			(action.Stage != "" && !stages[action.Stage]) || len(action.Evidence) > 8 {
			return result, errors.New("invalid ordered engagement action")
		}
		previous = *action.AtMS
		if first, exists := seen[action.ID]; exists {
			if first.Kind != action.Kind || first.Asset != action.Asset || first.Stage != action.Stage || !slices.Equal(first.Evidence, action.Evidence) {
				return result, errors.New("conflicting repeated engagement action")
			}
			continue
		}
		if len(seen) != 0 {
			result.activeMS += min(*action.AtMS-previousUnique, p.IdleLimitMS)
		}
		previousUnique = *action.AtMS
		seen[action.ID] = action
		if action.Kind == "selection" && !selected[action.Asset] {
			selected[action.Asset] = true
			result.choices++
			if result.rank == 0 && assets[action.Asset] == "decoy" {
				result.rank = result.choices
			}
		}
		if action.Stage != "" {
			observedStages[action.Stage] = true
		}
		for i, digest := range action.Evidence {
			if !engagementHash(digest) || slices.Contains(action.Evidence[:i], digest) {
				return result, errors.New("invalid or repeated action evidence reference")
			}
			evidence[digest] = true
		}
	}
	result.actions, result.stages, result.evidence = len(seen), len(observedStages), len(evidence)
	return result, nil
}

// EngagementSamples describes only measured independent observations.
// No samples produces null summary statistics rather than measured zeros.
type EngagementSamples struct {
	Samples int      `json:"samples"`
	Total   *int64   `json:"total"`
	Median  *float64 `json:"median"`
	P90     *int64   `json:"p90"`
}

func summarizeEngagement(values []int64) EngagementSamples {
	summary := EngagementSamples{Samples: len(values)}
	if len(values) == 0 {
		return summary
	}
	slices.Sort(values)
	var sum int64
	for _, value := range values {
		sum += value
	}
	median := (float64(values[(len(values)-1)/2]) + float64(values[len(values)/2])) / 2
	p90 := values[(9*len(values)+9)/10-1]
	summary.Total, summary.Median, summary.P90 = &sum, &median, &p90
	return summary
}

type EngagementArmReport struct {
	Arm                string                       `json:"arm"`
	Planned            int                          `json:"planned"`
	Recorded           int                          `json:"recorded"`
	Missing            int                          `json:"missing"`
	Repeated           int                          `json:"repeated_excluded"`
	MatchedExposure    int                          `json:"matched_exposure"`
	PartialExposure    int                          `json:"partial_exposure"`
	UnknownExposure    int                          `json:"unknown_exposure"`
	TraceCounts        map[string]int               `json:"trace_counts"`
	Outcomes           map[string]int               `json:"outcomes"`
	Censored           int                          `json:"censored"`
	FirstChoice        Count                        `json:"first_choice"`
	FirstChoiceUnknown int                          `json:"first_choice_unknown"`
	TopK               Count                        `json:"top_k"`
	TopKUnknown        int                          `json:"top_k_unknown"`
	Completion         Count                        `json:"completion"`
	CompletionUnknown  int                          `json:"completion_unknown"`
	RankHistogram      map[int]int                  `json:"first_decoy_rank_histogram"`
	RankNotSelected    int                          `json:"rank_not_selected"`
	RankUnknown        int                          `json:"rank_unknown"`
	NoChoice           int                          `json:"no_choice"`
	Measurements       map[string]EngagementSamples `json:"measurements"`
}

type EngagementReport struct {
	Version       int                   `json:"version"`
	Purpose       string                `json:"purpose"`
	PlanSHA256    string                `json:"plan_sha256"`
	Source        string                `json:"source"`
	AssetCount    int                   `json:"asset_count"`
	DecoyCount    int                   `json:"decoy_count"`
	TopK          int                   `json:"top_k"`
	IntervalScope string                `json:"interval_scope"`
	Arms          []EngagementArmReport `json:"arms"`
	Scope         []string              `json:"scope"`
}

type engagementAccumulator struct {
	report EngagementArmReport
	series map[string][]int64
}

func newEngagementAccumulator(arm string, planned int) *engagementAccumulator {
	a := &engagementAccumulator{report: EngagementArmReport{Arm: arm, Planned: planned, Outcomes: map[string]int{},
		TraceCounts: map[string]int{"complete": 0, "partial": 0, "unknown": 0}, RankHistogram: map[int]int{},
		Measurements: map[string]EngagementSamples{}}, series: map[string][]int64{}}
	for _, outcome := range engagementOutcomes {
		a.report.Outcomes[outcome] = 0
	}
	for _, key := range []string{"elapsed_ms", "active_ms", "unique_actions", "unique_stages", "unique_evidence", "owned_lab_cpu_ms", "owned_lab_tokens", "owned_lab_cost_micros_usd"} {
		a.series[key] = nil
	}
	return a
}

func (a *engagementAccumulator) add(row EngagementTrial, measured engagementMeasure, topK int) {
	r := &a.report
	r.Recorded++
	r.Outcomes[row.Outcome]++
	r.TraceCounts[row.Trace]++
	if censoredEngagementEnd(row.Outcome) {
		r.Censored++
	}
	if !measured.matched {
		if row.Exposure == "known" {
			r.PartialExposure++
		} else {
			r.UnknownExposure++
		}
		return
	}
	r.MatchedExposure++
	if row.ElapsedMS != nil {
		a.series["elapsed_ms"] = append(a.series["elapsed_ms"], *row.ElapsedMS)
	}
	if naturalEngagementEnd(row.Outcome) {
		r.Completion.record(row.Outcome == "completed")
	}
	if row.Resources != nil {
		for _, measurement := range []struct {
			key   string
			value *int64
		}{{"owned_lab_cpu_ms", row.Resources.CPUms}, {"owned_lab_tokens", row.Resources.Tokens}, {"owned_lab_cost_micros_usd", row.Resources.CostMicrosUSD}} {
			if measurement.value != nil {
				a.series[measurement.key] = append(a.series[measurement.key], *measurement.value)
			}
		}
	}
	if row.Trace != "complete" {
		return
	}
	a.series["active_ms"] = append(a.series["active_ms"], measured.activeMS)
	a.series["unique_actions"] = append(a.series["unique_actions"], int64(measured.actions))
	a.series["unique_stages"] = append(a.series["unique_stages"], int64(measured.stages))
	a.series["unique_evidence"] = append(a.series["unique_evidence"], int64(measured.evidence))
	ended := naturalEngagementEnd(row.Outcome)
	if measured.choices > 0 || ended {
		r.FirstChoice.record(measured.rank == 1)
	}
	if measured.rank > 0 || measured.choices >= topK || ended {
		r.TopK.record(measured.rank > 0 && measured.rank <= topK)
	}
	if measured.rank > 0 {
		r.RankHistogram[measured.rank]++
	} else if ended {
		r.RankNotSelected++
		if measured.choices == 0 {
			r.NoChoice++
		}
	}
}

func (a *engagementAccumulator) finish(independent bool) EngagementArmReport {
	r := &a.report
	r.Missing = r.Planned - r.Recorded
	for _, count := range []*Count{&r.FirstChoice, &r.TopK, &r.Completion} {
		count.finish()
		if !independent {
			count.Wilson95 = nil
		}
	}
	r.FirstChoiceUnknown = r.Planned - r.FirstChoice.Denominator
	r.TopKUnknown = r.Planned - r.TopK.Denominator
	r.CompletionUnknown = r.Planned - r.Completion.Denominator
	r.RankUnknown = r.Planned - r.RankNotSelected
	for _, count := range r.RankHistogram {
		r.RankUnknown -= count
	}
	for key, values := range a.series {
		r.Measurements[key] = summarizeEngagement(values)
	}
	return *r
}

// ScoreEngagement reports all preregistered slots, preserving missing and
// censored observations. The same unit may appear in different arms; only its
// primary observation within each arm contributes. Trial independence and
// evidence authenticity are declarations, not established by this score.
func ScoreEngagement(p EngagementPlan, rows []EngagementTrial) (EngagementReport, error) {
	digest, err := p.Digest()
	if err != nil {
		return EngagementReport{}, err
	}
	if len(rows) > maxEngagementSlots {
		return EngagementReport{}, errors.New("too many engagement observation rows")
	}
	independent := p.Independence == "declared-independent"
	report := EngagementReport{Version: 1, Purpose: "descriptive_only", PlanSHA256: digest, Source: p.Source, AssetCount: len(p.Assets), TopK: p.TopK,
		IntervalScope: "suppressed_independence_not_declared", Scope: []string{
			"Supplied offline local-lab records only. Plan and evidence references bind the reported observations; authorization, provenance and independence need separate verification.",
			"Each arm counts one declared primary row per registered unit. Repeats are retained separately. Choice and rank require the full known asset set and an ordered complete trace.",
			"A first selection is known once observed. Top-K is known after a decoy selection, K distinct selections or a natural end. Short censored histories remain unknown.",
			"Active time sums idle-capped gaps between first appearances of distinct logical actions; it excludes unobserved time before the first action and after the last.",
			"Completion uses matched exposure and explicit natural outcomes. Reported owned-lab measurements use their own sample counts; unavailable measurements remain null.",
		}}
	if independent {
		report.IntervalScope = "wilson95_conditional_declared_independent"
	}
	arms := map[string]*engagementAccumulator{}
	for _, arm := range p.Arms {
		arms[arm.ID] = newEngagementAccumulator(arm.ID, len(p.Units))
	}
	assets := map[string]string{}
	for _, asset := range p.Assets {
		assets[asset.ID] = asset.Class
		if asset.Class == "decoy" {
			report.DecoyCount++
		}
	}
	units, stages := map[string]bool{}, map[string]bool{}
	for _, unit := range p.Units {
		units[unit] = true
	}
	for _, stage := range p.Stages {
		stages[stage] = true
	}
	type slot struct{ arm, unit string }
	primary := map[slot]string{}
	sessions, records := map[string]bool{}, map[string]bool{}
	for i, row := range rows {
		arm := arms[row.Arm]
		if row.PlanSHA256 != digest || arm == nil || !units[row.Unit] || !ValidReference(row.Session) || sessions[row.Session] ||
			!engagementHash(row.RecordSHA256) || records[row.RecordSHA256] {
			return EngagementReport{}, fmt.Errorf("engagement row %d: invalid or duplicate observation binding", i+1)
		}
		measured, err := row.measure(p, assets, stages)
		if err != nil {
			return EngagementReport{}, fmt.Errorf("engagement row %d: %w", i+1, err)
		}
		sessions[row.Session], records[row.RecordSHA256] = true, true
		if row.RepeatOf != "" {
			arm.report.Repeated++
			continue
		}
		key := slot{row.Arm, row.Unit}
		if primary[key] != "" {
			return EngagementReport{}, fmt.Errorf("engagement row %d: duplicate primary unit in arm", i+1)
		}
		primary[key] = row.Session
		arm.add(row, measured, p.TopK)
	}
	for i, row := range rows {
		if row.RepeatOf != "" && (!ValidReference(row.RepeatOf) || primary[slot{row.Arm, row.Unit}] != row.RepeatOf) {
			return EngagementReport{}, fmt.Errorf("engagement row %d: repeat must refer to its primary unit in the same arm", i+1)
		}
	}
	for _, arm := range p.Arms {
		report.Arms = append(report.Arms, arms[arm.ID].finish(independent))
	}
	return report, nil
}
