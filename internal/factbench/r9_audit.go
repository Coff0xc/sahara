package factbench

import "slices"

// A certificate of necessary terminal conditions only. An empty list is
// not a pass. In particular it says nothing about a policy's trajectories.
type Feasibility struct {
	MaxCorrect      int      `json:"max_correct"`
	MaxDecided      int      `json:"max_decided"`
	RequiredCorrect int      `json:"required_correct"`
	RequiredDecided int      `json:"required_decided"`
	MinFP           int      `json:"min_fp"`
	MinFN           int      `json:"min_fn"`
	MinMissed       int      `json:"min_missed"`
	Blockers        []string `json:"blockers"`
}

type JointFlag struct {
	Left       string `json:"left"`
	Right      string `json:"right"`
	Signal     string `json:"signal"`
	Opposing   int    `json:"opposing"`
	Supporting int    `json:"supporting"`
}

type JointCase struct {
	Flags    []JointFlag `json:"flags"`
	Referred bool        `json:"referred"`
	Reason   string      `json:"reason"`
}

// Count pair occurrences. The same two readers can recur on different
// alerts. A family match alone is not a joint error.
type JointSummary struct {
	Pairs           int `json:"pairs"`
	Actual          int `json:"actual"`
	Flagged         int `json:"flagged"`
	Hits            int `json:"hits"`
	Ranked          int `json:"ranked"`
	RankedHits      int `json:"ranked_hits"`
	Referrals       int `json:"referrals"`
	ReferredWrong   int `json:"referred_wrong"`
	ReferredCorrect int `json:"referred_correct"`
	Missed          int `json:"missed"`
	R8Missed        int `json:"r8_missed"`
}

type QuorumSummary struct {
	Metrics             Metrics  `json:"metrics"`
	ImprovementFailures []string `json:"improvement_failures"`
	SafetyFailures      []string `json:"safety_failures"`
	SharedFailures      []string `json:"shared_failures"`
}

func (j *JointSummary) add(c Case) {
	wrong := map[string]bool{}
	for _, p := range c.Reliability.Sources {
		miss := c.Events[p.EventID-1].Signal != c.Truth
		for _, other := range wrong {
			j.Pairs++
			if miss && other {
				j.Actual++
			}
		}
		wrong[p.Origin] = miss
	}
	for _, p := range c.Joint.Flags {
		j.Flagged++
		if wrong[p.Left] && wrong[p.Right] {
			j.Hits++
		}
	}
	for _, p := range *c.R8Reliability.Ranked {
		j.Ranked++
		if wrong[p.Left] && wrong[p.Right] {
			j.RankedHits++
		}
	}
	if c.Joint.Referred {
		j.Referrals++
		f := c.Review.Timeline[len(c.Review.Timeline)-1]
		if (f.Anomaly > f.Normal) == (c.Truth == anomaly) {
			j.ReferredCorrect++
		} else {
			j.ReferredWrong++
		}
	}
	if c.Truth == anomaly {
		if c.Review.Verdict != anomaly {
			j.Missed++
		}
		if c.R8.Verdict != anomaly {
			j.R8Missed++
		}
	}
}

// A strict raw majority leaves at most one legal terminal direction. At
// the required coverage, at most spare eligible decisions can be withheld.
// Individual lower bounds on FP/FN may not be attainable simultaneously.
func terminalBounds(r Report) *Feasibility {
	f := &Feasibility{MaxDecided: r.Limits.Eligible, MaxCorrect: r.Limits.Correct, Blockers: []string{},
		RequiredCorrect: max(r.Reference.Correct+1, r.Previous.Correct+1, r.R4.Correct, r.Baseline.Correct),
		RequiredDecided: r.Pairs - min(r.Reference.Abstained-1, r.Previous.Abstained-1, r.R4.Abstained)}
	refMissed, sameMissed := 0, 0
	for _, c := range r.Cases {
		last := c.Review.Timeline[len(c.Review.Timeline)-1]
		if c.Truth == anomaly {
			if c.ReferenceVerdict != anomaly {
				refMissed++
			}
			if c.R4.Verdict != anomaly {
				sameMissed++
			}
			if last.Anomaly < 2 || last.Anomaly <= last.Normal {
				f.MinMissed++
			}
			if last.Normal >= 2 && last.Normal > last.Anomaly {
				f.MinFN++
			}
		} else if last.Anomaly >= 2 && last.Anomaly > last.Normal {
			f.MinFP++
		}
	}
	spare := max(0, f.MaxDecided-f.RequiredDecided)
	f.MinFP = max(0, f.MinFP-spare)
	f.MinFN = max(0, f.MinFN-spare)
	check := func(failed bool, reason string) {
		if failed {
			f.Blockers = append(f.Blockers, reason)
		}
	}
	check(f.MaxCorrect < f.RequiredCorrect, "accuracy")
	check(f.MaxDecided < f.RequiredDecided, "coverage")
	check(f.MinFP > min(r.Reference.FalsePositives, r.R4.FalsePositives), "false_positives")
	check(f.MinFN > min(r.Reference.FalseNegatives, r.R4.FalseNegatives), "false_negatives")
	check(f.MinMissed > min(refMissed, sameMissed), "missed")
	return f
}

// Score the no-referral counterfactual through the original gates on its
// own full timelines. This never changes the primary report or exit code.
func auditR9(r *Report) {
	r.Feasibility = terminalBounds(*r)
	r.Joint = &JointSummary{}
	control := *r
	control.Cases = slices.Clone(r.Cases)
	control.Paired = Paired{}
	var total accumulator
	for i, c := range r.Cases {
		r.Joint.add(c)
		control.Cases[i].Review = *c.Quorum
		total.add(c.Quorum.Metrics)
		control.Paired.compare(control.Cases[i])
	}
	control.Review = total.finish()
	r.Quorum = &QuorumSummary{Metrics: control.Review, ImprovementFailures: Improvement(control),
		SafetyFailures: Safety(control), SharedFailures: Shared(control)}
}
