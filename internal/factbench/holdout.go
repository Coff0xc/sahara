package factbench

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"slices"
)

const holdoutInputRevision = "sahara-alert-evidence-holdout-v1"

// Each shuffled block crosses three observation conditions, two delivery
// conditions and two truths exactly once. Incomplete blocks take a prefix.
// Assignment never consults a board, a policy, a score or an R3 template.
func holdoutCases(seed, pairs int) []Case {
	return generateHoldout(seed, pairs, nil)
}

func generateHoldout(seed, pairs int, record func(int, bool)) []Case {
	if seed < 1 || seed > 2147483647 || pairs < 12 || pairs > 200 {
		return nil
	}
	strata := rand.New(rand.NewPCG(uint64(seed), 0x5361686172614834))
	cases := make([]Case, 0, pairs)
	for len(cases) < pairs {
		for _, cell := range strata.Perm(12) {
			id := len(cases) + 1
			// Per-case randomness keeps draws in one stream from affecting
			// the composition or observations of any subsequent case.
			rng := rand.New(rand.NewPCG(uint64(seed), 0x486f6c6400000000+uint64(id)))
			c := Case{ID: id, Scenario: [3]string{"independent_mix", "reduced_quality", "common_noise"}[cell/4],
				Variant: [2]string{"standard_delivery", "disrupted_delivery"}[(cell/2)%2],
				Truth:   [2]string{"normal", "anomaly"}[cell%2]}
			if record != nil {
				record(id-1, cell%2 == 1)
			}
			c.Events = holdoutEvents(c, rng)
			cases = append(cases, c)
			if len(cases) == pairs {
				break
			}
		}
	}
	return cases
}

// All probabilities are fixed exercise parameters, not estimates of site
// reliability. Origin names and transport channels do not encode quality.
func holdoutEvents(c Case, rng *rand.Rand) []Event {
	loss, late, copyRate, followUp := 10, 8, 15, 10
	if c.Variant == "disrupted_delivery" {
		loss, late, copyRate, followUp = 45, 45, 40, 20
	}
	// This is a cohort of observed alerts. One randomly selected origin is
	// retained by construction. Others may be missing. No rejection sampling.
	count := 4 + rng.IntN(5)
	origins := rng.Perm(8)[:count]
	levels := rng.Perm(count)
	common := c.Scenario == "common_noise" && rng.IntN(100) < 35
	observations := make([]Event, 0, 2*count)
	// Opaque, synthetic evidence IDs commit to observations, never the truth
	// or expected decision. A forwarded copy retains its original identity.
	proof := func(e Event) string {
		return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%d/%s/%d/%s/%d", holdoutInputRevision, c.ID, e.Origin, e.ObservedMS, e.Signal, rng.Uint64()))))
	}
	for i, origin := range origins {
		if i != 0 && rng.IntN(100) < loss {
			continue
		}
		reliability := [3]int{68, 80, 94}[levels[i]%3]
		if c.Scenario == "reduced_quality" {
			reliability -= 15
		}
		// A shared upstream fault can make multiple distinct observations
		// agree on a wrong signal. It is not a repeated transport receipt.
		wrong := rng.IntN(100) >= reliability || (common && i < (count+1)/2)
		signal := c.Truth
		if wrong {
			if signal == "normal" {
				signal = "anomaly"
			} else {
				signal = "normal"
			}
		}
		e := Event{Channel: [2]string{"sensor", "archive"}[rng.IntN(2)], Origin: fmt.Sprintf("source-%d", origin+1), Signal: signal, ObservedMS: 1 + rng.IntN(2200)}
		e.ReceivedMS = e.ObservedMS + 10 + rng.IntN(291)
		if rng.IntN(100) < late {
			e.ReceivedMS += 1000 + rng.IntN(7001)
		}
		e.Proof = proof(e)
		observations = append(observations, e)
		if rng.IntN(100) < copyRate {
			relay := e
			relay.Channel = "relay"
			relay.ReceivedMS += 1 + rng.IntN(900)
			observations = append(observations, relay)
		}
		if rng.IntN(100) < followUp {
			// A second reading from the same source has a distinct digest
			// but is not independent corroboration.
			next := e
			next.ObservedMS += 1 + rng.IntN(350)
			next.ReceivedMS = next.ObservedMS + 10 + rng.IntN(291)
			next.Proof = proof(next)
			observations = append(observations, next)
		}
	}
	slices.SortStableFunc(observations, func(a, b Event) int { return cmp.Compare(a.ReceivedMS, b.ReceivedMS) })
	for i := range observations {
		observations[i].ID = i + 1
		if i > 0 {
			observations[i].ReceivedMS = max(observations[i].ReceivedMS, observations[i-1].ReceivedMS+1)
		}
	}
	return observations
}
