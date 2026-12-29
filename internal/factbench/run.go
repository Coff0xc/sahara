package factbench

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
)

const (
	normal  = "normal"
	anomaly = "anomaly"
	unknown = "unknown"
)

var ErrRange = errors.New("seed must be 1..2147483647 and pairs must be 12..200")

// A pattern describes the evidence stream relative to the held-out label:
// + and - are new sources, '=' is re-delivery, '~' is a different record
// from the previous source. Scenario and truth stay in the generator.
var exercises = []struct{ name, pattern string }{
	{"normal_control", "+++"},
	{"anomaly_control", "++"},
	{"repeat_origin", "-=~++"},
	{"late_counter", "--+++"},
	{"missing_counter", "--="},
	{"reordered_counter", "-++"},
	{"false_consensus", "--=+++"},
	{"unresolved_conflict", "+-"},
	{"delayed_confirmation", "+==+"},
	{"missing_confirmation", "+~"},
	{"noisy_counter", "++-"},
	{"correlated_error", "+--"},
}

func digest(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

func exercise(rng *rand.Rand, id, slot int, denied bool) Case {
	x := exercises[slot]
	correct, other := normal, anomaly
	if denied {
		correct, other = other, correct
	}
	c := Case{ID: id, Scenario: x.name, Truth: correct}
	// Reserve sources 7 and 8 for optional added observations.
	origins := rng.Perm(6)
	source := 0
	elapsed := 0
	for i, ch := range x.pattern {
		elapsed += 80 + rng.IntN(240)
		if (slot == 3 || slot == 8) && ch == '+' && i > 0 && x.pattern[i-1] != '+' {
			elapsed += 3000 + rng.IntN(9000)
		}
		e := Event{ID: i + 1, ObservedMS: elapsed - rng.IntN(60), ReceivedMS: elapsed, Channel: "sensor"}
		if rng.IntN(2) == 1 {
			e.Channel = "archive"
		}
		if slot == 5 && i == 1 {
			e.ObservedMS = c.Events[0].ObservedMS - 1
		}
		if ch == '=' || ch == '~' {
			prev := c.Events[i-1]
			e.Channel, e.Origin, e.Signal = "relay", prev.Origin, prev.Signal
			if ch == '=' {
				e.ObservedMS, e.Proof = prev.ObservedMS, prev.Proof
			}
		} else {
			e.Origin = fmt.Sprintf("source-%d", origins[source]+1)
			source++
			e.Signal = correct
			if ch == '-' {
				e.Signal = other
			}
		}
		if e.Proof == "" {
			e.Proof = digest(fmt.Sprintf("%s/%d/%d/%s/%s/%d", VersionR3, id, i, e.Origin, e.Signal, e.ObservedMS))
		}
		c.Events = append(c.Events, e)
	}
	return c
}

// Variants are related stress cases, not independent statistical samples.
// Change only the received stream. Never rewrite the identity, signal or
// observation time of a previously issued receipt.
func perturb(c *Case, rng *rand.Rand) {
	es := c.Events
	last := es[len(es)-1].ReceivedMS
	late := last + 1000 + rng.IntN(8000)
	switch rng.IntN(4) {
	case 0:
		c.Variant = "missing"
		// Remove an entire origin, including its copies if possible.
		lost := es[rng.IntN(len(es))].Origin
		reduced := append([]Event(nil), es...)
		reduced = slices.DeleteFunc(reduced, func(e Event) bool { return e.Origin == lost })
		if len(reduced) > 0 {
			es = reduced
		} else {
			es = es[:1]
		}
	case 1:
		c.Variant = "delayed"
		i := rng.IntN(len(es) - 1)
		e := es[i]
		e.ReceivedMS = late
		es = append(slices.Delete(es, i, i+1), e)
	case 2:
		c.Variant = "noise"
		signal := normal
		if c.Truth == normal {
			signal = anomaly
		}
		for i := range 1 + rng.IntN(2) {
			source := fmt.Sprintf("source-%d", 7+i)
			at := last + 100 + i*100
			proof := digest(fmt.Sprintf("%s/noise/%d/%d/%s/%s", VersionR3, c.ID, at, source, signal))
			es = append(es, Event{Channel: "sensor", Origin: source, ObservedMS: at, ReceivedMS: at + 10, Signal: signal, Proof: proof})
		}
	case 3:
		c.Variant = "duplicate"
		e := es[rng.IntN(len(es))]
		e.Channel, e.ReceivedMS = "relay", late
		es = append(es, e)
	}
	for i := range es {
		es[i].ID = i + 1
	}
	c.Events = es
}

func originalCases(seed, pairs int) []Case {
	return generateOriginal(seed, pairs, nil)
}

func generateOriginal(seed, pairs int, record func(int, bool)) []Case {
	core := rand.New(rand.NewPCG(42, 0xb12e))
	variants := rand.New(rand.NewPCG(uint64(seed), 0xb12e))
	cases := make([]Case, 0, pairs)
	flip := false
	for i := 0; i < pairs; i++ {
		rng := core
		if i >= len(exercises)+2 {
			rng = variants
		}
		slot := i % (len(exercises) + 2)
		var c Case
		if slot == 0 {
			flip = rng.IntN(2) == 1
		}
		denied := slot > len(exercises)
		if slot < len(exercises) {
			denied = (slot%2 == 1) != (slot >= 2 && flip)
		}
		if record != nil {
			record(i, denied)
		}
		if slot < len(exercises) {
			c = exercise(rng, i+1, slot, denied)
		} else {
			c = honeypotCase(i+1, denied)
		}
		c.Variant = "fixed"
		if i >= len(exercises)+2 {
			perturb(&c, rng)
		}
		cases = append(cases, c)
	}
	return cases
}

func Run(seed, pairs int) (Report, error) {
	return RunSuite(seed, pairs, "original")
}

func RunSuite(seed, pairs int, suite string) (Report, error) {
	return evaluate(seed, pairs, suite, false)
}

// RunR3 retains the original generator, both R3 policies, scoring and wire
// order, so archived v1 envelopes still verify byte for byte.
func RunR3(seed, pairs int) (Report, error) {
	return evaluate(seed, pairs, "original", true)
}

func evaluate(seed, pairs int, suite string, legacy bool) (Report, error) {
	if seed < 1 || seed > 2147483647 || pairs < 12 || pairs > 200 {
		return Report{}, ErrRange
	}
	r := Report{Version: VersionR3, Seed: seed, Pairs: pairs}
	switch suite {
	case "original":
		r.Cases = originalCases(seed, pairs)
	case "holdout":
		r.Cases = holdoutCases(seed, pairs)
	default:
		return Report{}, errors.New("unknown benchmark suite")
	}
	if !legacy {
		r.Version, r.Suite, r.PairedPrevious, r.Ties = VersionR4, suite, &Paired{}, &Ties{}
	}
	var baseline, previous, review accumulator
	for i := range r.Cases {
		c := &r.Cases[i]
		c.Baseline = replay(c.Events, false)
		old := replay(c.Events, true)
		if !legacy {
			c.Review = consensus(c.Events)
			c.Previous = &old
		} else {
			c.Review = old
		}
		// All policies finish before any of them is scored.
		c.Baseline.Metrics = score(c.Truth, c.Baseline)
		c.Review.Metrics = score(c.Truth, c.Review)
		baseline.add(c.Baseline.Metrics)
		review.add(c.Review.Metrics)
		r.Paired.compare(*c)
		if legacy {
			continue
		}
		old.Metrics = score(c.Truth, old)
		previous.add(old.Metrics)
		r.PairedPrevious.compare(Case{Truth: c.Truth, Baseline: old, Review: c.Review})
		if c.Review.Timeline[len(c.Review.Timeline)-1].HeldTie {
			r.Ties.Held++
			r.Ties.Correct += c.Review.Metrics.Correct
			r.Ties.Wrong += c.Review.Metrics.Wrong
		}
	}
	r.Baseline, r.Review = baseline.finish(), review.finish()
	if !legacy {
		m := previous.finish()
		r.Previous = &m
		failures := Improvement(r)
		r.ImprovementFailures = &failures
		strict := CurrentMajority(r)
		r.Current = &MajoritySummary{Metrics: strict.Review, Paired: strict.Paired, PairedPrevious: *strict.PairedPrevious, ImprovementFailures: *strict.ImprovementFailures}
	}
	return r, nil
}
