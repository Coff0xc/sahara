package factbench

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"slices"
)

const (
	unseenInputRevision   = "sahara-alert-evidence-unseen-v1"
	unseenReserveRevision = "sahara-alert-reserve-unseen-v1"
)

func unseenCases(seed, pairs int) []Case {
	cases, _ := unseenInputs(seed, pairs)
	return cases
}

func unseenReserve(seed, pairs int) [][]Event {
	_, pool := unseenInputs(seed, pairs)
	return pool
}

// Each full block crosses five observation regimes, two delivery regimes
// and both labels. A partial block is an unfiltered prefix of the permutation.
// Both partitions are generated together, before any review can take place.
func unseenInputs(seed, pairs int) ([]Case, [][]Event) {
	if seed < 1 || seed > 2147483647 || pairs < 12 || pairs > 200 {
		return nil, nil
	}
	assignment := rand.New(rand.NewPCG(uint64(seed), 0x52552d4153534947))
	cases := make([]Case, 0, pairs)
	reserve := make([][]Event, 0, pairs)
	for len(cases) < pairs {
		for _, cell := range assignment.Perm(20) {
			id := len(cases) + 1
			c := Case{
				ID:       id,
				Scenario: [5]string{"separate_readings", "coupled_readings", "common_record", "independent_dissent", "sparse_readings"}[cell/4],
				Variant:  [2]string{"stream_delivery", "batch_delivery"}[(cell/2)%2],
				Truth:    [2]string{"normal", "anomaly"}[cell%2],
			}
			rng := rand.New(rand.NewPCG(uint64(seed), 0x52552d4341534500+uint64(id)))
			var retained []Event
			c.Events, retained = unseenObservationPools(c, rng)
			cases = append(cases, c)
			reserve = append(reserve, retained)
			if len(cases) == pairs {
				break
			}
		}
	}
	return cases, reserve
}

func unseenOpposite(signal string) string {
	if signal == "normal" {
		return "anomaly"
	}
	return "normal"
}

// A latent observation is an upstream record, not a delivered message.
// A downstream view or retry cannot change its origin, signal or proof.
type unseenReading struct {
	observation Event
	shared      bool
}

func unseenObservationPools(c Case, rng *rand.Rand) ([]Event, []Event) {
	// Randomly allocate disjoint sources before drawing any signals or
	// simulating missing deliveries. A reserve is permitted to be empty.
	n, r := 3+rng.IntN(3), 1+rng.IntN(3)
	if c.Scenario == "sparse_readings" {
		n, r = 1+rng.IntN(2), 1+rng.IntN(2)
	}
	names := rng.Perm(8)
	family := rng.Perm(n + r)
	records := make([]unseenReading, n+r)
	// A harder observation environment affects both partitions. In the
	// coupled stratum, some separate instruments also share a latent reading.
	accuracy := 86
	if rng.IntN(4) == 0 {
		accuracy = 63
	}
	latent := c.Truth
	if rng.IntN(100) >= accuracy {
		latent = unseenOpposite(latent)
	}
	first := [2]string{"normal", "anomaly"}[rng.IntN(2)]
	for i := range records {
		signal := c.Truth
		if rng.IntN(100) >= accuracy {
			signal = unseenOpposite(signal)
		}
		if c.Scenario == "coupled_readings" && family[i] < (n+r+1)/2 && rng.IntN(10) < 9 {
			signal = latent
		}
		if c.Scenario == "independent_dissent" && i < 2 {
			// Deliberately conflicting independent measurements. Which side
			// arrives first is decided by the transport, never by the label.
			signal = first
			if i == 1 {
				signal = unseenOpposite(first)
			}
		}
		e := Event{ObservedMS: 1 + rng.IntN(1800), Origin: fmt.Sprintf("source-%d", names[i]+1), Signal: signal}
		raw := fmt.Sprintf("%s/%d/%s/%d/%s/%d", unseenInputRevision, c.ID, e.Origin, e.ObservedMS, e.Signal, rng.Uint64())
		e.Proof = fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
		records[i] = unseenReading{e, c.Scenario == "common_record" && i == 0}
	}

	// Both observation pools share the same transport interruption window.
	lane := rng.IntN(2)
	recoverAt := 300 + rng.IntN(1100)
	batched := c.Variant == "batch_delivery"
	deliver := func(set []unseenReading, required int) []Event {
		out := make([]Event, 0, 2*len(set))
		for i, reading := range set {
			e := reading.observation
			path := rng.IntN(2)
			e.Channel = [2]string{"sensor", "archive"}[path]
			// One observed alert defines inclusion. The disagreement
			// stratum anchors two reports. Never require a reserve receipt.
			if i >= required && (rng.IntN(100) < 12 || (batched && path == lane && e.ObservedMS < recoverAt)) {
				continue
			}
			e.ReceivedMS = e.ObservedMS + 15 + rng.IntN(180)
			if batched && path == lane {
				// Per-channel batch flush with jitter can invert arrival order.
				e.ReceivedMS = 2400 + recoverAt + 500*(e.ObservedMS/500) + rng.IntN(210)
			} else if rng.IntN(8) == 0 {
				e.ReceivedMS += 800 + rng.IntN(2000)
			}
			out = append(out, e)
			if reading.shared {
				view := e
				view.Channel = [2]string{"archive", "sensor"}[path]
				view.ReceivedMS += 20 + rng.IntN(360)
				out = append(out, view)
			}
			if reading.shared || rng.IntN(5) == 0 || (batched && path == lane && rng.IntN(2) == 0) {
				retry := e
				retry.Channel = "relay"
				retry.ReceivedMS += 1 + rng.IntN(1200)
				out = append(out, retry)
			}
		}
		slices.SortStableFunc(out, func(a, b Event) int { return cmp.Compare(a.ReceivedMS, b.ReceivedMS) })
		return out
	}
	required := 1
	if c.Scenario == "independent_dissent" {
		required = 2
	}
	initial, retained := deliver(records[:n], required), deliver(records[n:], 0)
	// Reserve records are pre-existing observations, with a later retrieval
	// time. Numbering and receive times allow direct prefix concatenation.
	previous := 0
	stamp := func(events []Event, offset, delay int) {
		for i := range events {
			events[i].ID = offset + i + 1
			events[i].ReceivedMS = max(previous+1, events[i].ReceivedMS+delay)
			previous = events[i].ReceivedMS
		}
	}
	stamp(initial, 0, 0)
	stamp(retained, len(initial), max(previous, 1800)+300)
	return initial, retained
}
