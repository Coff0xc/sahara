package factbench

// R4's original strict audit changes only the last frame. Use that exact
// scoring here, while preserving all historical counterevidence.
func strictR4(events []Event) Arm {
	a := consensus(events)
	last := &a.Timeline[len(a.Timeline)-1]
	if last.HeldTie {
		last.Verdict, last.HeldTie, a.Verdict = unknown, false, unknown
	}
	return a
}

func RunR5(seed, pairs int, suite string, collect bool) (Report, error) {
	return runCross(seed, pairs, suite, collect, VersionR5)
}

func RunR6(seed, pairs int, suite string, collect bool) (Report, error) {
	return runCross(seed, pairs, suite, collect, VersionR6)
}

// RunScreened preserves the first experiment, including the initial audit
// documents. It is never selected from the results of an individual case.
func RunScreened(seed, pairs int, suite string, collect bool) (Report, error) {
	return runCross(seed, pairs, suite, collect, VersionScreened)
}

func RunR7(seed, pairs int, suite string, collect bool) (Report, error) {
	return runCross(seed, pairs, suite, collect, VersionR7)
}

func RunSplit(seed, pairs int, suite string, collect bool) (Report, error) {
	return runCross(seed, pairs, suite, collect, VersionSplit)
}

func RunDual(seed, pairs int, suite string, collect bool) (Report, error) {
	return runCross(seed, pairs, suite, collect, VersionDual)
}

func RunR8(seed, pairs int, suite string, collect bool) (Report, error) {
	return runCross(seed, pairs, suite, collect, VersionR8)
}

func RunR9(seed, pairs int, suite string, collect bool) (Report, error) {
	return runCross(seed, pairs, suite, collect, Version)
}

func runCross(seed, pairs int, suite string, collect bool, version string) (Report, error) {
	var cases []Case
	var reserve [][]Event
	var err error
	ranked := version == Version || version == VersionR8
	dual := ranked || version == VersionSplit || version == VersionDual
	quality := dual || version == VersionR7 || version == VersionScreened
	modern := quality || version == VersionR6
	if (modern && suite == "blind") || (quality && suite == "audit") || (dual && suite == "field") {
		if seed < 1 || seed > 2147483647 || pairs < 12 || pairs > 200 {
			return Report{}, ErrRange
		}
		if suite == "field" {
			cases, reserve = fieldCases(seed, pairs), fieldReserve(seed, pairs)
		} else if suite == "audit" {
			cases, reserve = auditCases(seed, pairs), auditReserve(seed, pairs)
		} else {
			cases, reserve = blindCases(seed, pairs), blindReserve(seed, pairs)
		}
	} else {
		cases, reserve, err = inputs(seed, pairs, suite)
	}
	if err != nil {
		return Report{}, err
	}
	stats := Collection{OriginalSHA256: inputDigest(suite, seed, cases, nil), ReserveSHA256: inputDigest(suite, seed, cases, reserve)}
	r := Report{Version: version, Seed: seed, Pairs: pairs, Suite: suite, Cases: cases,
		Collect: &collect, Collection: &stats, Ties: &Ties{}, PairedPrevious: &Paired{}, PairedR4: &Paired{}, PairedReference: &Paired{}}
	if modern {
		r.PairedR5, r.Limits = &Paired{}, &Limits{}
	}
	var baseline, previous, reference, same, candidate, fifth, sixth accumulator
	var history sourceHistory
	var seventh, eighth accumulator
	if version == Version {
		r.PairedR8 = &Paired{}
	}
	var split splitHistory
	var raw []Arm
	if dual {
		split = newSplitHistory()
		if ranked {
			split.live.rank, split.all.rank = ranks{}, ranks{}
		}
		r.PairedR7 = &Paired{}
		raw = make([]Arm, pairs)
	}
	if quality {
		r.PairedR6 = &Paired{}
		r.Reliability = &ReliabilitySummary{}
		history = newSourceHistory()
		if version == VersionR7 || dual {
			history.localReview = true
			r.Reliability.Limited = new(int)
		}
	}
	for i := range r.Cases {
		c := &r.Cases[i]
		original := c.Events
		c.Events, c.Collection = collectEvidence(original, reserve[i], collect, &stats)
		ref := strictR4(original)
		c.ReferenceVerdict = ref.Verdict
		if ref.Verdict != unknown {
			switch c.Collection.Resolution {
			case "corroborated":
				stats.Agreed++
			case "contradicted":
				stats.Opposed++
			}
		}
		// Each comparison arm consumes the very same admitted records.
		c.Baseline = replay(c.Events, false)
		old := replay(c.Events, true)
		r4 := strictR4(c.Events)
		c.Review = crossCheck(c.Events, len(original))
		if modern {
			prior := c.Review
			prior.Metrics = score(c.Truth, prior)
			fifth.add(prior.Metrics)
			c.R5 = &prior
			c.Review = settledReview(c.Events, len(original))
			if quality {
				control := c.Review
				control.Metrics = score(c.Truth, control)
				sixth.add(control.Metrics)
				c.R6 = &control
				c.Review, c.Reliability = history.review(c.Events, len(original))
				if dual {
					seven := c.Review
					seven.Metrics = score(c.Truth, seven)
					seventh.add(seven.Metrics)
					c.R7, c.R7Reliability = &seven, c.Reliability
					var peer *sourceHistory
					if ranked || version == VersionDual {
						peer = &history
					}
					c.Review, c.Reliability = split.combine(c.Events, len(original), peer)
					if version == Version {
						eight := c.Review
						eight.Metrics = score(c.Truth, eight)
						eighth.add(eight.Metrics)
						c.R8, c.R8Reliability = &eight, c.Reliability
						c.Review, c.Reliability, c.Joint = split.incident(c.Events, len(original), history, true)
						comparison, _, _ := split.incident(c.Events, len(original), history, false)
						comparison.Metrics = score(c.Truth, comparison)
						c.Quorum = &comparison
						r.PairedR8.compare(Case{Truth: c.Truth, Baseline: eight, Review: c.Review})
						raw[i] = c.Review
						if len(c.Events) > len(original) {
							raw[i], _, _ = split.incident(original, len(original), history, true)
						}
					} else {
						raw[i] = c.Review
						if len(c.Events) > len(original) {
							raw[i], _ = split.combine(original, len(original), peer)
						}
					}
					split.learn(c.Events, len(original), collect)
					r.PairedR7.compare(Case{Truth: c.Truth, Baseline: seven, Review: c.Review})
				}
				r.Reliability.include(c.Reliability)
				r.PairedR6.compare(Case{Truth: c.Truth, Baseline: control, Review: c.Review})
				history.learn(c.Events, len(original), collect)
			}
			r.PairedR5.compare(Case{Truth: c.Truth, Baseline: prior, Review: c.Review})
			r.Limits.observe(*c)
		}
		c.Previous, c.R4 = &old, &r4
		for _, x := range []struct {
			arm   *Arm
			total *accumulator
		}{
			{&c.Baseline, &baseline}, {&old, &previous}, {&ref, &reference}, {&r4, &same}, {&c.Review, &candidate},
		} {
			x.arm.Metrics = score(c.Truth, *x.arm)
			x.total.add(x.arm.Metrics)
		}
		r.Paired.compare(*c)
		r.PairedPrevious.compare(Case{Truth: c.Truth, Baseline: old, Review: c.Review})
		r.PairedR4.compare(Case{Truth: c.Truth, Baseline: r4, Review: c.Review})
		r.PairedReference.compare(Case{Truth: c.Truth, Baseline: ref, Review: c.Review})
	}
	p, q, s := previous.finish(), reference.finish(), same.finish()
	r.Baseline, r.Review = baseline.finish(), candidate.finish()
	r.Previous, r.Reference, r.R4 = &p, &q, &s
	if dual {
		v := seventh.finish()
		r.R7 = &v
		if version == Version {
			eight := eighth.finish()
			r.R8 = &eight
		}
		evaluateRecovery(&r, raw)
	}
	if quality {
		v := sixth.finish()
		r.R6 = &v
	}
	if modern {
		v := fifth.finish()
		r.R5 = &v
		shared := Shared(r)
		r.SharedFailures = &shared
	}
	failed, safety := Improvement(r), Safety(r)
	r.ImprovementFailures, r.SafetyFailures = &failed, &safety
	strict := CurrentMajority(r)
	r.Current = &MajoritySummary{Metrics: strict.Review, Paired: strict.Paired, PairedPrevious: *strict.PairedPrevious, ImprovementFailures: *strict.ImprovementFailures}
	if version == Version {
		auditR9(&r)
	}
	return r, nil
}

// Safety is additive: the R3 gates use equal observations and remain unchanged.
// This gate checks end-to-end changes against strict unaugmented R4 and
// guards against additional errors compared with R4 given the same receipts.
func Safety(r Report) []string {
	if (r.Version != Version && r.Version != VersionR8 && r.Version != VersionDual && r.Version != VersionSplit && r.Version != VersionR7 && r.Version != VersionScreened && r.Version != VersionR6 && r.Version != VersionR5) || r.Reference == nil || r.R4 == nil || r.Pairs < 1 ||
		r.Reference.Cases != r.Pairs || r.R4.Cases != r.Pairs || r.Review.Cases != r.Pairs || len(r.Cases) != r.Pairs {
		return []string{"missing_comparison"}
	}
	a, b := *r.Reference, r.Review
	failed := []string{}
	require := func(ok bool, reason string) {
		if !ok {
			failed = append(failed, reason)
		}
	}
	require(b.Correct > a.Correct, "accuracy")
	require(b.Abstained < a.Abstained, "coverage")
	require(b.Wrong <= a.Wrong, "wrong")
	require(b.FalsePositives <= a.FalsePositives, "false_positives")
	require(b.FalseNegatives <= a.FalseNegatives, "false_negatives")
	require(b.Wrong <= r.R4.Wrong, "shared_wrong")
	missed, oldMissed := 0, 0
	tied := false
	for _, c := range r.Cases {
		if c.Truth == anomaly {
			if c.ReferenceVerdict != anomaly {
				oldMissed++
			}
			if c.Review.Verdict != anomaly {
				missed++
			}
		}
		for _, f := range c.Review.Timeline {
			if f.Normal == f.Anomaly && f.Verdict != unknown {
				tied = true
			}
		}
	}
	require(!tied, "tie")
	require(missed <= oldMissed, "missed")
	improved := false
	compare := func(n, d, oldN, oldD int, name string) {
		valid := d > 0 && oldD > 0
		delta := n*oldD - oldN*d
		require(valid && delta >= 0, name)
		improved = improved || valid && delta > 0
	}
	compare(b.Corrected, b.PreviouslyWrong, a.Corrected, a.PreviouslyWrong, "correction_rate")
	compare(b.CounterCorrected, b.WrongWithCounter, a.CounterCorrected, a.WrongWithCounter, "counter_correction_rate")
	require(improved, "correction_gain")
	require(b.Propagated <= a.Propagated, "propagated")
	require(b.Conclusions > 0 && b.Premature == 0, "premature")
	require(b.ReusedAfterConflict == 0, "reused_after_conflict")
	return failed
}
