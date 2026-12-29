package study

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
)

// Product comparison is separate from the within-product analyst study.
// One investigator sees two equivalent but distinct cases. Each task is
// assigned equally often in both product orders before observations arrive.
type productBuild struct {
	Product string `json:"product"`
	Version string `json:"version"`
	Release string `json:"release_manifest_sha256"`
}

type productSeat struct {
	Investigator string `json:"investigator"`
	Task         string `json:"task"`
	First        string `json:"first_product"`
}

type ProductGoal struct {
	MinimumPairs     int     `json:"minimum_pairs"`
	MinimumReduction float64 `json:"minimum_time_reduction_fraction"`
	MaxAccuracyDrop  float64 `json:"max_accuracy_drop_fraction"`
}

type productPlan struct {
	Goal          *ProductGoal   `json:"goal,omitempty"`
	Version       int            `json:"version"`
	Source        string         `json:"source"`
	Hardware      string         `json:"hardware_sha256"`
	Authorization string         `json:"authorization_sha256"`
	Truth         string         `json:"truth_sha256"`
	Products      []productBuild `json:"products"`
	Seats         []productSeat  `json:"seats"`
	Limit         int            `json:"limit_ms"`
}

type productTask struct {
	ID       string   `json:"task"`
	Protocol string   `json:"protocol"`
	Rubric   string   `json:"rubric_sha256"`
	Cases    []string `json:"case_sha256"`
	Answers  []string `json:"answers"`
}

type productTruth struct {
	Adjudicator string        `json:"adjudicator"`
	Tasks       []productTask `json:"tasks"`
}

type productConsent struct {
	Investigator string `json:"investigator"`
	Consent      bool   `json:"consent"`
	Independent  bool   `json:"independent_human"`
	Proof        string `json:"verification_sha256"`
}

type productEnrollment struct {
	Plan     string           `json:"plan_sha256"`
	Source   string           `json:"source"`
	Register []productConsent `json:"register"`
}

type productObservation struct {
	Investigator string       `json:"investigator"`
	Task         string       `json:"task"`
	Build        productBuild `json:"build"`
	Hardware     string       `json:"hardware_sha256"`
	Order        int          `json:"order"`
	Case         string       `json:"case_sha256"`
	Status       string       `json:"status"`
	Answer       string       `json:"answer"`
	Elapsed      int          `json:"elapsed_ms"`
	Evidence     string       `json:"evidence_sha256"`
}
type productResponses struct {
	Plan   string               `json:"plan_sha256"`
	Source string               `json:"source"`
	Rows   []productObservation `json:"rows"`
}

type productMetrics struct {
	FalseMerges    int      `json:"false_merges"`
	FalseSplits    int      `json:"false_splits"`
	PairedErrors   int      `json:"paired_errors"`
	Assigned       int      `json:"assigned"`
	Ineligible     int      `json:"unverified_or_withdrawn"`
	Missing        int      `json:"unobserved"`
	Failure        int      `json:"failed"`
	NA             int      `json:"not_applicable"`
	Completed      int      `json:"completed"`
	Accuracy       Count    `json:"correct_among_completed"`
	Unknown        Count    `json:"unknown_among_completed"`
	PairedAccuracy Count    `json:"paired_correct"`
	PairedUnknown  Count    `json:"paired_unknown"`
	PairedMedian   *float64 `json:"paired_median_ms"`
	times          []int
}

type ProductComparison struct {
	LimitMS             int                                   `json:"limit_ms"`
	Goal                *ProductGoal                          `json:"goal,omitempty"`
	Gate                string                                `json:"gate"`
	AccuracyDelta       *float64                              `json:"paired_accuracy_delta,omitempty"`
	BaselineOnlyErrors  int                                   `json:"baseline_only_errors"`
	CandidateOnlyErrors int                                   `json:"candidate_only_errors"`
	Scope               string                                `json:"scope"`
	InputSHA256         map[string]string                     `json:"input_sha256"`
	Hardware            string                                `json:"hardware_sha256"`
	Builds              []productBuild                        `json:"builds"`
	Registered          int                                   `json:"registered_investigators"`
	VerifiedHumans      int                                   `json:"verified_human_investigators"`
	Pairs               int                                   `json:"complete_pairs"`
	Orders              map[string]int                        `json:"first_product_in_complete_pairs"`
	Balanced            bool                                  `json:"complete_pairs_balanced_by_task"`
	Results             map[string]*productMetrics            `json:"by_product"`
	ByTask              map[string]map[string]*productMetrics `json:"by_task_and_product"`
	Reduction           *float64                              `json:"paired_median_time_reduction_fraction"`
}

var productVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._+-]{0,63}$`)

func (m *productMetrics) record(eligible bool, row productObservation, truth string, paired bool) {
	m.Assigned++
	if !eligible {
		m.Ineligible++
		return
	}
	switch row.Status {
	case "":
		m.Missing++
	case "not_applicable":
		m.NA++
	case "failed":
		m.Failure++
	case "completed":
		m.Completed++
		m.Accuracy.record(row.Answer == truth)
		if row.Answer == "linked" && truth == "separate" {
			m.FalseMerges++
		}
		if row.Answer == "separate" && truth == "linked" {
			m.FalseSplits++
		}
		m.Unknown.record(row.Answer == "unknown")
		if paired {
			m.PairedAccuracy.record(row.Answer == truth)
			if row.Answer != "unknown" && row.Answer != truth {
				m.PairedErrors++
			}
			m.PairedUnknown.record(row.Answer == "unknown")
			m.times = append(m.times, row.Elapsed)
		}
	}
}

func (m *productMetrics) finish() {
	m.Accuracy.finish()
	m.Unknown.finish()
	m.PairedAccuracy.finish()
	m.PairedUnknown.finish()
	m.PairedMedian = median(m.times)
}

func CompareProducts(plan, truth, register, responses []byte, expected string, verify func(string) (bool, error)) (ProductComparison, error) {
	var p productPlan
	var labels productTruth
	var enrollment productEnrollment
	var answers productResponses
	var empty ProductComparison
	if !behaviorDecode(plan, &p) || !behaviorDecode(truth, &labels) || !behaviorDecode(register, &enrollment) || !behaviorDecode(responses, &answers) ||
		p.Version != 1 || !slices.Contains([]string{"synthetic", "observed"}, p.Source) || p.Source != enrollment.Source || p.Source != answers.Source ||
		p.Truth != behaviorDigest(truth) || expected != behaviorDigest(plan) || enrollment.Plan != expected || answers.Plan != expected ||
		len(p.Products) != 2 || len(p.Seats) < 2 || len(p.Seats) > 10000 || len(labels.Tasks) == 0 || !ValidReference(labels.Adjudicator) ||
		enrollment.Register == nil || answers.Rows == nil || p.Limit < 1 || p.Limit > 3600000 || verify == nil {
		return empty, errors.New("invalid product comparison or mismatched input binding")
	}
	if g := p.Goal; g != nil && (g.MinimumPairs < 2 || g.MinimumPairs > len(p.Seats) || g.MinimumReduction <= 0 || g.MinimumReduction >= 1 || g.MaxAccuracyDrop < 0 || g.MaxAccuracyDrop >= 1) {
		return empty, errors.New("invalid preregistered quality or time threshold")
	}
	proofs := map[string]bool{}
	proof := func(digest string) bool {
		if !behaviorPin(digest) || proofs[digest] {
			return false
		}
		ok, err := verify(digest)
		proofs[digest] = true
		return err == nil && ok
	}
	if !proof(p.Hardware) || !proof(p.Authorization) {
		return empty, errors.New("unverified environment or authorization")
	}
	out := ProductComparison{LimitMS: p.Limit, Goal: p.Goal, Gate: "not_registered", Scope: "synthetic_rehearsal_only", InputSHA256: map[string]string{"plan": expected, "truth": p.Truth, "register": behaviorDigest(register), "responses": behaviorDigest(responses)},
		Hardware: p.Hardware, Builds: p.Products, Registered: len(p.Seats), Results: map[string]*productMetrics{}, ByTask: map[string]map[string]*productMetrics{}, Orders: map[string]int{}}
	if p.Source == "observed" {
		out.Scope = "operator_attested_observations_only"
	}
	for _, b := range p.Products {
		if !shortID.MatchString(b.Product) || !productVersion.MatchString(b.Version) || out.Results[b.Product] != nil || !proof(b.Release) {
			return empty, errors.New("two distinct versioned products and verified release manifests required")
		}
		out.Results[b.Product] = &productMetrics{}
		out.Orders[b.Product] = 0
	}
	tasks := map[string]productTask{}
	for _, task := range labels.Tasks {
		if !shortID.MatchString(task.ID) || tasks[task.ID].ID != "" || !slices.Contains([]string{"http", "ssh", "mcp", "combined"}, task.Protocol) ||
			len(task.Cases) != 2 || len(task.Answers) != 2 || !proof(task.Rubric) || !proof(task.Cases[0]) || !proof(task.Cases[1]) {
			return empty, errors.New("invalid or repeated task or missing independent case proof")
		}
		for _, v := range task.Answers {
			if v != "linked" && v != "separate" {
				return empty, errors.New("truth must be determinate")
			}
		}
		tasks[task.ID] = task
		out.ByTask[task.ID] = map[string]*productMetrics{p.Products[0].Product: {}, p.Products[1].Product: {}}
	}
	seats := map[string]productSeat{}
	balance := map[string]int{}
	allocated := map[string]int{}
	for _, s := range p.Seats {
		if !ValidReference(s.Investigator) || s.Investigator == labels.Adjudicator || seats[s.Investigator].Task != "" || tasks[s.Task].ID == "" || out.Results[s.First] == nil {
			return empty, errors.New("unassigned task, product or non-independent investigator")
		}
		seats[s.Investigator] = s
		allocated[s.Task]++
		if s.First == p.Products[0].Product {
			balance[s.Task]++
		} else {
			balance[s.Task]--
		}
	}
	for task := range tasks {
		if allocated[task] == 0 || balance[task] != 0 {
			return empty, errors.New("each registered task requires equal allocation to both orders")
		}
	}
	eligible := map[string]bool{}
	for _, reg := range enrollment.Register {
		_, dup := eligible[reg.Investigator]
		if dup || seats[reg.Investigator].Task == "" || !proof(reg.Proof) || p.Source == "synthetic" && (reg.Independent || reg.Consent) {
			return empty, errors.New("invalid enrollment evidence")
		}
		eligible[reg.Investigator] = p.Source == "synthetic" || reg.Consent && reg.Independent
		if p.Source == "observed" && eligible[reg.Investigator] {
			out.VerifiedHumans++
		}
	}
	rows := map[[2]string]productObservation{}
	for i, row := range answers.Rows {
		seat := seats[row.Investigator]
		task := tasks[seat.Task]
		key := [2]string{row.Investigator, row.Build.Product}
		if seat.Task == "" || task.ID != row.Task || rows[key].Task != "" || !slices.Contains(p.Products, row.Build) || row.Hardware != p.Hardware ||
			row.Order < 1 || row.Order > 2 || (row.Order == 1) != (row.Build.Product == seat.First) || row.Case != task.Cases[row.Order-1] || !proof(row.Evidence) ||
			row.Elapsed < 0 || row.Elapsed > p.Limit {
			return empty, fmt.Errorf("response %d: invalid assignment, evidence, environment, timing or duplicate", i+1)
		}
		switch row.Status {
		case "completed":
			if row.Elapsed == 0 || !slices.Contains([]string{"linked", "separate", "unknown"}, row.Answer) {
				return empty, errors.New("missing timed decision")
			}
		case "failed", "not_applicable":
			if row.Answer != "" || row.Status == "not_applicable" && row.Elapsed != 0 {
				return empty, errors.New("invalid failed or inapplicable observation")
			}
		default:
			return empty, errors.New("invalid observation status")
		}
		rows[key] = row
	}
	for _, s := range p.Seats {
		paired := eligible[s.Investigator]
		for _, b := range p.Products {
			paired = paired && rows[[2]string{s.Investigator, b.Product}].Status == "completed"
		}
		if paired {
			wrong := func(b productBuild) bool {
				v := rows[[2]string{s.Investigator, b.Product}]
				return v.Answer != "unknown" && v.Answer != tasks[s.Task].Answers[v.Order-1]
			}
			first, second := wrong(p.Products[0]), wrong(p.Products[1])
			if first && !second {
				out.BaselineOnlyErrors++
			}
			if second && !first {
				out.CandidateOnlyErrors++
			}
			out.Pairs++
			out.Orders[s.First]++
			if s.First == p.Products[0].Product {
				balance[s.Task]++
			} else {
				balance[s.Task]--
			}
		}
		for _, b := range p.Products {
			row := rows[[2]string{s.Investigator, b.Product}]
			answer := ""
			if row.Order > 0 {
				answer = tasks[s.Task].Answers[row.Order-1]
			}
			out.Results[b.Product].record(eligible[s.Investigator], row, answer, paired)
			out.ByTask[s.Task][b.Product].record(eligible[s.Investigator], row, answer, paired)
		}
	}
	out.Balanced = true
	for task, ms := range out.ByTask {
		for _, m := range ms {
			m.finish()
			if m.PairedMedian == nil || balance[task] != 0 {
				out.Balanced = false
			}
		}
	}
	for _, m := range out.Results {
		m.finish()
	}
	if out.Balanced {
		diff := 1 - *out.Results[p.Products[1].Product].PairedMedian / *out.Results[p.Products[0].Product].PairedMedian
		out.Reduction = &diff
		delta := *out.Results[p.Products[1].Product].PairedAccuracy.Estimate - *out.Results[p.Products[0].Product].PairedAccuracy.Estimate
		out.AccuracyDelta = &delta
	}
	if g := p.Goal; g != nil {
		switch {
		case p.Source != "observed":
			out.Gate = "synthetic"
		case !out.Balanced || out.Pairs < g.MinimumPairs:
			out.Gate = "insufficient_pairs"
		case *out.AccuracyDelta < -g.MaxAccuracyDrop:
			out.Gate = "accuracy_regression"
		case *out.Reduction < g.MinimumReduction:
			out.Gate = "time_target_missed"
		default:
			out.Gate = "met"
		}
	}
	return out, nil
}

// RegisterProducts checks both balanced allocation and every preregistered
// artifact without manufacturing enrollment or timing observations.
func RegisterProducts(plan, truth []byte, verify func(string) (bool, error)) (ProductComparison, error) {
	var p productPlan
	if !behaviorDecode(plan, &p) || p.Goal == nil {
		return ProductComparison{}, errors.New("missing preregistration goal")
	}
	digest := behaviorDigest(plan)
	enrollment, _ := json.Marshal(productEnrollment{Plan: digest, Source: p.Source, Register: []productConsent{}})
	responses, _ := json.Marshal(productResponses{Plan: digest, Source: p.Source, Rows: []productObservation{}})
	report, err := CompareProducts(plan, truth, enrollment, responses, digest, verify)
	if err != nil {
		return report, err
	}
	delete(report.InputSHA256, "register")
	delete(report.InputSHA256, "responses")
	report.Gate = "registered"
	return report, nil
}
