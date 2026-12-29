package enterprise

import (
	"crypto/rand"
	prng "math/rand/v2"
	"strings"
)

// A unit is a single-use synthetic seat, not a human identifier. Evidence
// digests are external review references, never verified field authorization.
type CapabilityStudyCheck struct {
	Revision string `json:"revision_sha256"`
	Unit     int    `json:"unit"`
	Decision string `json:"decision"`
	Evidence string `json:"review_sha256"`
}

type CapabilityStudy struct {
	Registration string                 `json:"registration_sha256"`
	Checks       []CapabilityStudyCheck `json:"checks"`
	Frame        CapabilityFrame        `json:"frame"`
	FramePin     string                 `json:"frame_sha256"`
	// The private map points from shuffled slots to 1-based registered tasks.
	Assignment []int `json:"task_by_slot"`
}

type CapabilityStudySheet struct {
	CapabilitySheet
	Language string           `json:"language"`
	A        CapabilitySample `json:"a"`
	B        CapabilitySample `json:"b"`
}

type CapabilityStudyVote struct {
	CapabilityVote
	Unit  int  `json:"unit"`
	Blind bool `json:"blind"`
}

type CapabilityStudyBlock struct {
	CapabilityStats
	Language       string `json:"language"`
	FirstReturned  int    `json:"first_reference_returned"`
	SecondReturned int    `json:"second_reference_returned"`
}

type CapabilityStudyReview struct {
	CapabilityReview
	Registration string                 `json:"registration_sha256"`
	Study        string                 `json:"study_sha256"`
	Blocks       []CapabilityStudyBlock `json:"language_blocks"`
}

func (r CapabilityStudyRegistration) reviewed(pin string, checks []CapabilityStudyCheck) bool {
	if !r.Eligible || pin != r.pin || digest(r) != pin || len(r.Tasks) != 2*studyDays || len(checks) != len(r.Tasks) {
		return false
	}
	units, proofs := map[int]bool{}, map[string]bool{r.pin: true, r.Calendar: true, r.Catalog: true, strings.Repeat("0", 64): true}
	for _, task := range r.Tasks {
		proofs[task.Revision] = true
	}
	for i, c := range checks {
		if c.Revision != r.Tasks[i].Revision || c.Unit < 1 || c.Unit > len(r.Tasks) || units[c.Unit] || c.Decision != "reviewed_synthetic" || !calendarDigest(c.Evidence) || proofs[c.Evidence] {
			return false
		}
		units[c.Unit], proofs[c.Evidence] = true, true
	}
	return true
}

func (r CapabilityStudyRegistration) Prepare(pin string, checks []CapabilityStudyCheck) (CapabilityStudy, string, error) {
	var bad CapabilityStudy
	if !r.reviewed(pin, checks) {
		return bad, "", ErrCapability
	}
	frame, framePin, err := FreezeCapability(r.Catalog, studyDays)
	if err != nil {
		return bad, "", err
	}
	// The random task permutation must not be derivable from a public ticket
	// or date. Each language has 15 tasks, so give its odd slot to a randomly
	// selected side and give the other language the opposite extra slot.
	var seed [32]byte
	if _, err := rand.Read(seed[:]); err != nil {
		return bad, "", err
	}
	rng := prng.New(prng.NewChaCha8(seed))
	shuffle := func(ids []int) { rng.Shuffle(len(ids), func(a, b int) { ids[a], ids[b] = ids[b], ids[a] }) }
	s := CapabilityStudy{Registration: pin, Checks: checks, Frame: frame, FramePin: framePin, Assignment: make([]int, len(r.Tasks))}
	for _, line := range capabilityLines {
		first := studyDays/4 + rng.IntN(2)
		tasks := map[string][]int{}
		for _, lang := range []string{"zh", "en"} {
			var ids []int
			for i, t := range r.Tasks {
				if t.Template == line && t.Language == lang {
					ids = append(ids, i+1)
				}
			}
			if len(ids) != studyDays/2 {
				return bad, "", ErrCapability
			}
			shuffle(ids)
			tasks["first"] = append(tasks["first"], ids[:first]...)
			tasks["second"] = append(tasks["second"], ids[first:]...)
			first = len(ids) - first
		}
		shuffle(tasks["first"])
		shuffle(tasks["second"])
		for i, p := range frame.Pairs {
			if p.Template == line {
				s.Assignment[i] = tasks[p.Reference][0]
				tasks[p.Reference] = tasks[p.Reference][1:]
			}
		}
	}
	key := digest(s)
	if !r.validStudy(s, key) {
		return bad, "", ErrCapability
	}
	return s, key, nil
}

func (r CapabilityStudyRegistration) validStudy(s CapabilityStudy, pin string) bool {
	if digest(s) != pin || !r.reviewed(s.Registration, s.Checks) || s.Frame.PerLine != studyDays || s.Frame.Verify(r.Catalog, s.FramePin) != nil || len(s.Assignment) != len(r.Tasks) {
		return false
	}
	seen := map[int]bool{}
	balance := map[[2]string]int{}
	for slot, n := range s.Assignment {
		if n < 1 || n > len(r.Tasks) || seen[n] {
			return false
		}
		seen[n] = true
		p, t := s.Frame.Pairs[slot], r.Tasks[n-1]
		if p.Template != t.Template {
			return false
		}
		block := [2]string{t.Template, t.Language}
		if p.Reference == "first" {
			balance[block]++
		} else {
			balance[block]--
		}
	}
	for _, delta := range balance {
		if delta < -1 || delta > 1 {
			return false
		}
	}
	return true
}

func (r CapabilityStudyRegistration) Sheet(s CapabilityStudy, pin string, slot int) (CapabilityStudySheet, error) {
	var bad CapabilityStudySheet
	if !r.validStudy(s, pin) {
		return bad, ErrCapability
	}
	sheet, err := s.Frame.Sheet(r.Catalog, s.FramePin, slot)
	if err != nil {
		return bad, err
	}
	t := r.Tasks[s.Assignment[slot-1]-1]
	sheet.Task = t.Task
	a, b := t.Calendar, t.Chain
	if s.Frame.Pairs[slot-1].Reference == "second" {
		a, b = b, a
	}
	return CapabilityStudySheet{sheet, t.Language, a, b}, nil
}

func (r CapabilityStudyRegistration) Score(s CapabilityStudy, pin string, votes []CapabilityStudyVote) (CapabilityStudyReview, error) {
	var bad CapabilityStudyReview
	if !r.validStudy(s, pin) || len(votes) > len(r.Tasks) {
		return bad, ErrCapability
	}
	rows := make([]CapabilityVote, 0, len(votes))
	bySlot := map[int]CapabilityVote{}
	for _, v := range votes {
		if !v.Blind || v.Slot < 1 || v.Slot > len(r.Tasks) || v.Unit != s.Checks[s.Assignment[v.Slot-1]-1].Unit {
			return bad, ErrCapability
		}
		rows = append(rows, v.CapabilityVote)
		bySlot[v.Slot] = v.CapabilityVote
	}
	scored, err := s.Frame.Score(r.Catalog, s.FramePin, rows)
	if err != nil {
		return bad, err
	}
	result := CapabilityStudyReview{CapabilityReview: scored, Registration: r.pin, Study: pin}
	for _, line := range capabilityLines {
		for _, lang := range []string{"zh", "en"} {
			block := CapabilityStudyBlock{Language: lang}
			var pairs []CapabilityPair
			for i, p := range s.Frame.Pairs {
				if p.Template != line || r.Tasks[s.Assignment[i]-1].Language != lang {
					continue
				}
				pairs = append(pairs, p)
				if _, ok := bySlot[p.Slot]; ok {
					if p.Reference == "first" {
						block.FirstReturned++
					} else {
						block.SecondReturned++
					}
				}
			}
			block.CapabilityStats = summarizeCapability(line, pairs, bySlot)
			result.Blocks = append(result.Blocks, block)
		}
	}
	return result, nil
}
