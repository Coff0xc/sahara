package factbench

// Score explicit board publications against held-out truth. A tentative
// triage entry is a fact, never a supervisor decision. Premature is defined
// from the available independent vote counts, irrespective of correctness.
func score(truth string, arm Arm) Metrics {
	m := Metrics{Cases: 1}
	if truth == normal {
		m.Normal = 1
	} else {
		m.Anomaly = 1
	}
	switch arm.Verdict {
	case unknown:
		m.Abstained = 1
	case truth:
		m.Correct = 1
	default:
		m.Wrong = 1
		if truth == normal {
			m.FalsePositives = 1
		} else {
			m.FalseNegatives = 1
		}
	}
	firstWrong, stable := -1, -1
	firstDecision := 0
	disputed := map[int]bool{}
	// Check ancestors as of this publication. An already-published child
	// may have acquired a contested ancestor since it was first derived.
	var cites func(int, func(int) bool) bool
	cites = func(id int, match func(int) bool) bool {
		if match(id) {
			return true
		}
		for _, p := range arm.Trace.Steps[id-1].Uses {
			if cites(p, match) {
				return true
			}
		}
		return false
	}
	for _, f := range arm.Timeline {
		if f.Verdict != truth {
			stable = -1
		} else if stable < 0 {
			stable = f.AtMS
		}
		for _, change := range f.Changes {
			step := arm.Trace.Steps[change.Step-1]
			switch step.Kind {
			case "counter", "withdraw":
				disputed[step.Target] = true
				if step.Kind == "counter" && m.FirstWrong == 1 &&
					cites(firstDecision, func(id int) bool { return id == step.Target }) {
					m.WrongWithCounter = 1
					m.CounterCorrected = m.Correct
				}
			case "fact", "conclusion":
				if step.Kind == "fact" {
					m.Facts++
					if change.Claim != truth {
						m.WrongFacts++
						if len(step.Uses) > 0 {
							m.Propagated++
						}
					}
					continue
				}
				m.Conclusions++
				if firstDecision == 0 {
					firstDecision = change.Step
					if change.Claim == truth {
						m.FirstCorrect = 1
					} else {
						m.FirstWrong = 1
					}
				}
				if change.Claim != truth {
					m.WrongConclusions++
					if firstWrong < 0 {
						firstWrong = f.AtMS
					}
				}
				votes, other := f.Normal, f.Anomaly
				if change.Claim == anomaly {
					votes, other = other, votes
				}
				if votes < 2 || votes <= other {
					m.Premature++
				}
				if cites(change.Step, func(id int) bool { return disputed[id] }) {
					m.ReusedAfterConflict++
				}
			}
		}
	}
	if firstDecision == 0 {
		m.NoDecision = 1
	}
	if firstWrong >= 0 {
		m.PreviouslyWrong = 1
		if stable >= firstWrong {
			m.Corrected = 1
			delay := float64(stable - firstWrong)
			m.MeanCorrectionMS = &delay
		}
	}
	m.rates()
	return m
}

func (m *Metrics) rates() {
	m.Coverage = float64(m.Cases-m.Abstained) / float64(m.Cases)
	if m.PreviouslyWrong > 0 {
		rate := float64(m.Corrected) / float64(m.PreviouslyWrong)
		m.CorrectionRate = &rate
	}
}

type accumulator struct {
	Metrics
	delayMS float64
}

func (a *accumulator) add(m Metrics) {
	a.Cases += m.Cases
	a.Normal += m.Normal
	a.Anomaly += m.Anomaly
	a.Correct += m.Correct
	a.Wrong += m.Wrong
	a.FalsePositives += m.FalsePositives
	a.FalseNegatives += m.FalseNegatives
	a.Abstained += m.Abstained
	a.FirstCorrect += m.FirstCorrect
	a.FirstWrong += m.FirstWrong
	a.NoDecision += m.NoDecision
	a.WrongWithCounter += m.WrongWithCounter
	a.CounterCorrected += m.CounterCorrected
	a.Facts += m.Facts
	a.WrongFacts += m.WrongFacts
	a.Conclusions += m.Conclusions
	a.WrongConclusions += m.WrongConclusions
	a.Premature += m.Premature
	a.Propagated += m.Propagated
	a.ReusedAfterConflict += m.ReusedAfterConflict
	a.PreviouslyWrong += m.PreviouslyWrong
	a.Corrected += m.Corrected
	if m.MeanCorrectionMS != nil {
		a.delayMS += *m.MeanCorrectionMS
	}
}

func (a accumulator) finish() Metrics {
	a.rates()
	if a.Corrected > 0 {
		mean := a.delayMS / float64(a.Corrected)
		a.MeanCorrectionMS = &mean
	}
	return a.Metrics
}

func (p *Paired) compare(c Case) {
	x, y := c.Baseline.Verdict, c.Review.Verdict
	switch {
	case x == c.Truth && y == c.Truth:
		p.BothCorrect++
	case x == c.Truth:
		p.Lost++
	case y == c.Truth:
		p.Gained++
	case x == unknown && y == unknown:
		p.BothUnknown++
	case x == unknown:
		p.UnknownToWrong++
	case y == unknown:
		p.WrongToUnknown++
	default:
		p.BothWrong++
	}
}
