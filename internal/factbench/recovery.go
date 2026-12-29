package factbench

import "strconv"

// Cohort contains paired counts, never rates with an implicit denominator.
// Correcting an error created only by the candidate cannot earn credit here.
type Cohort struct {
	Wrong               int `json:"wrong"`
	Corrected           int `json:"corrected"`
	Common              int `json:"common"`
	CommonBefore        int `json:"common_before"`
	CommonAfter         int `json:"common_after"`
	Prevented           int `json:"prevented"`
	PreventedCorrect    int `json:"prevented_correct"`
	NewWrong            int `json:"new_wrong"`
	ExcludedCorrections int `json:"excluded_corrections"`
	CounterCommon       int `json:"counter_common"`
	CounterBefore       int `json:"counter_before"`
	CounterAfter        int `json:"counter_after"`
	TerminalWrong       int `json:"terminal_wrong"`
	Rescued             int `json:"rescued"`
	Regressed           int `json:"regressed"`
	Unresolved          int `json:"unresolved"`
}

type Recovery struct {
	R7  Cohort  `json:"r7"`
	R8  *Cohort `json:"r8,omitempty"`
	R6  Cohort  `json:"r6"`
	Raw Cohort  `json:"raw"`
}

func (c *Cohort) add(a, b Metrics) {
	c.Wrong += a.PreviouslyWrong
	c.Corrected += a.Corrected
	switch {
	case a.PreviouslyWrong == 1 && b.PreviouslyWrong == 1:
		c.Common++
		c.CommonBefore += a.Corrected
		c.CommonAfter += b.Corrected
	case a.PreviouslyWrong == 1:
		c.Prevented++
		c.PreventedCorrect += b.Correct
	case b.PreviouslyWrong == 1:
		c.NewWrong++
		c.ExcludedCorrections += b.Corrected
	}
	if a.WrongWithCounter == 1 && b.WrongWithCounter == 1 {
		c.CounterCommon++
		c.CounterBefore += a.CounterCorrected
		c.CounterAfter += b.CounterCorrected
	}
	c.TerminalWrong += a.Wrong
	c.Rescued += a.Wrong * b.Correct
	c.Regressed += a.Correct * b.Wrong
	c.Unresolved += a.Wrong * b.Abstained
}

type Calibration struct {
	R7     SourceScore  `json:"r7"`
	R8     *SourceScore `json:"r8,omitempty"`
	Review SourceScore  `json:"review"`
}
type SourceScore struct {
	Assessed          int     `json:"assessed"`
	Brier             float64 `json:"brier"`
	Trusted           int     `json:"trusted"`
	TrustedWrong      int     `json:"trusted_wrong"`
	Low               int     `json:"low"`
	LowCorrect        int     `json:"low_correct"`
	Links             int     `json:"links"`
	JointWrong        int     `json:"joint_wrong"`
	KnownPairs        bool    `json:"known_pairs"`
	FamilyPairs       int     `json:"family_pairs"`
	Matched           int     `json:"matched"`
	Warnings          *int    `json:"warnings,omitempty"`
	WarningMatches    *int    `json:"warning_matches,omitempty"`
	WarningJointWrong *int    `json:"warning_joint_wrong,omitempty"`
	Ranked            *int    `json:"ranked,omitempty"`
	RankedMatches     *int    `json:"ranked_matches,omitempty"`
	RankedJointWrong  *int    `json:"ranked_joint_wrong,omitempty"`
	squared           int64
}

// Family membership is a structural check, not evidence of failure on
// this receipt. JointWrong separately counts realized simultaneous errors.
func (s *SourceScore) add(c Case, q *ReliabilityCase, groups map[string]string) {
	s.KnownPairs = groups != nil
	wrong := map[string]bool{}
	same := func(a, b string) bool { return groups[a] != "" && groups[a] == groups[b] }
	for _, x := range q.Sources {
		for p := range wrong {
			if same(p, x.Origin) {
				s.FamilyPairs++
			}
		}
		miss := c.Events[x.EventID-1].Signal != c.Truth
		wrong[x.Origin] = miss
		s.Assessed++
		d := int64(x.Weight)
		if !miss {
			d -= 10000
		}
		s.squared += d * d
		if x.Trusted != nil && *x.Trusted {
			s.Trusted++
			if miss {
				s.TrustedWrong++
			}
		}
		if x.Low {
			s.Low++
			if !miss {
				s.LowCorrect++
			}
		}
	}
	for _, x := range q.Links {
		s.Links++
		if wrong[x.Left] && wrong[x.Right] {
			s.JointWrong++
		}
		if same(x.Left, x.Right) {
			s.Matched++
		}
	}
	if q.Ranked != nil {
		if s.Ranked == nil {
			s.Ranked, s.RankedMatches, s.RankedJointWrong = new(int), new(int), new(int)
		}
		for _, w := range *q.Ranked {
			(*s.Ranked)++
			if same(w.Left, w.Right) {
				(*s.RankedMatches)++
			}
			if wrong[w.Left] && wrong[w.Right] {
				(*s.RankedJointWrong)++
			}
		}
	}
	if q.Warnings != nil {
		if s.Warnings == nil {
			s.Warnings, s.WarningMatches, s.WarningJointWrong = new(int), new(int), new(int)
		}
		for _, w := range *q.Warnings {
			(*s.Warnings)++
			if same(w.Left, w.Right) {
				(*s.WarningMatches)++
			}
			if wrong[w.Left] && wrong[w.Right] {
				(*s.WarningJointWrong)++
			}
		}
	}
	if s.Assessed > 0 {
		s.Brier = float64(s.squared) / (1e8 * float64(s.Assessed))
	}
}

// Called only after all histories and decisions have been finalized.
func evaluateRecovery(r *Report, raw []Arm) {
	var groups map[string]string
	switch r.Suite {
	case "audit":
		groups = map[string]string{}
		for _, s := range auditInstallation(r.Seed) {
			groups[s.origin] = strconv.Itoa(s.upstream)
		}
	case "field":
		groups = fieldFamilies(r.Seed)
	}
	r.Recovery = &Recovery{}
	r.Calibration = &Calibration{}
	if r.R8 != nil {
		r.Recovery.R8 = &Cohort{}
		r.Calibration.R8 = &SourceScore{}
	}
	for i := range r.Cases {
		c := &r.Cases[i]
		initial := score(c.Truth, raw[i])
		c.RawMetrics = &initial
		if r.R8 != nil {
			r.Recovery.R8.add(c.R8.Metrics, c.Review.Metrics)
			r.Calibration.R8.add(*c, c.R8Reliability, groups)
		}
		r.Recovery.R7.add(c.R7.Metrics, c.Review.Metrics)
		r.Recovery.R6.add(c.R6.Metrics, c.Review.Metrics)
		r.Recovery.Raw.add(initial, c.Review.Metrics)
		r.Calibration.R7.add(*c, c.R7Reliability, groups)
		r.Calibration.Review.add(*c, c.Reliability, groups)
	}
	r.Calibration.R7.squared, r.Calibration.Review.squared = 0, 0
	if r.R8 != nil {
		r.Calibration.R8.squared = 0
	}
}
