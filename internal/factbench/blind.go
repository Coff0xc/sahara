package factbench

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"slices"
)

// Blind inputs model noisy measurements of a latent local condition. An
// immutable upstream observation can arrive through several transports.
// Acquisition, calibration and delivery draws are separate. A change to how
// messages are delivered cannot change the measurements or reassign readers.
func blindCases(seed, pairs int) []Case {
	cases, _ := blindInputs(seed, pairs)
	return cases
}

func blindReserve(seed, pairs int) [][]Event {
	_, pool := blindInputs(seed, pairs)
	return pool
}

func blindInputs(seed, pairs int) ([]Case, [][]Event) {
	if seed < 1 || seed > 2147483647 || pairs < 12 || pairs > 200 {
		return nil, nil
	}
	profiles := [...]string{"steady_readings", "faint_readings", "positive_drift", "negative_drift", "group_noise"}
	delivery := [...]string{"steady_transport", "partial_capture", "late_arrival", "repeated_forwarding"}
	shuffle := rand.New(rand.NewPCG(uint64(seed), 0x626c696e64677269))
	cases := make([]Case, 0, pairs)
	pool := make([][]Event, 0, pairs)
	// One of each calibration, delivery and latent sign combination per
	// block. A partial block is taken in order with no outcome filtering.
	for len(cases) < pairs {
		for _, cell := range shuffle.Perm(2 * len(profiles) * len(delivery)) {
			id := len(cases) + 1
			c := Case{ID: id, Scenario: profiles[cell/(2*len(delivery))], Variant: delivery[(cell/2)%len(delivery)]}
			calibration := rand.New(rand.NewPCG(uint64(seed), 0x626c696e64000000+uint64(id)))
			assignment := rand.New(rand.NewPCG(uint64(seed), 0x706f6f6c00000000+uint64(id)))
			// Eight instrument identities are shuffled before a signal is
			// generated. Five are live, three are assigned to the archive.
			names := assignment.Perm(8)
			state := 11 + calibration.IntN(10)
			if c.Scenario == "faint_readings" {
				state = 3 + calibration.IntN(6)
			}
			if cell%2 == 0 {
				state = -state
			}
			records := blindReadings(id, state, c.Scenario, names, calibration)
			live := rand.New(rand.NewPCG(uint64(seed), 0x6c69766500000000+uint64(id)))
			stored := rand.New(rand.NewPCG(uint64(seed), 0x7061737400000000+uint64(id)))
			c.Events = blindDelivery(records[:5], c.Variant, live, 0, 0)
			// The reserve is fixed upfront. Retrieval starts after the whole
			// observation window and the last initial delivery have passed.
			start := max(1500, c.Events[len(c.Events)-1].ReceivedMS) + 250
			more := blindDelivery(records[5:], c.Variant, stored, len(c.Events), start)
			c.Truth = "normal"
			if state > 0 {
				c.Truth = "anomaly"
			}
			cases = append(cases, c)
			pool = append(pool, more)
			if len(cases) == pairs {
				break
			}
		}
	}
	return cases, pool
}

// The score is never exposed. A common offset produces directional bias,
// while a family-specific offset can affect both live and stored instruments.
// These integer ranges are exercise settings, not empirical error estimates.
func blindReadings(id, state int, profile string, names []int, rng *rand.Rand) []Event {
	offset := rng.IntN(7) - 3
	family := [2]int{}
	switch profile {
	case "positive_drift":
		offset += 10 + rng.IntN(13)
	case "negative_drift":
		offset -= 10 + rng.IntN(13)
	case "group_noise":
		family = [2]int{rng.IntN(49) - 24, rng.IntN(49) - 24}
	}
	measurements := make([]Event, len(names))
	for i, name := range names {
		value := state + offset + family[i%2] + rng.IntN(31) - rng.IntN(31)
		e := Event{ObservedMS: 1 + rng.IntN(1500), Origin: fmt.Sprintf("source-%d", name+1), Signal: "normal"}
		if value > 0 || value == 0 && rng.IntN(2) == 1 {
			e.Signal = "anomaly"
		}
		raw := fmt.Sprintf("sahara-alert-evidence-blind-v1/%d/%s/%d/%s/%d", id, e.Origin, e.ObservedMS, e.Signal, rng.Uint64())
		e.Proof = fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
		measurements[i] = e
	}
	return measurements
}

func blindDelivery(records []Event, mode string, rng *rand.Rand, index, start int) []Event {
	missing, delayed, copied := 15, 10, 12
	switch mode {
	case "partial_capture":
		missing = 67
	case "late_arrival":
		delayed = 65
	case "repeated_forwarding":
		copied = 80
	}
	// The sampled population consists of received alerts: one randomly
	// assigned live record defines inclusion. No reserve record is guaranteed.
	out := make([]Event, 0, len(records)*2)
	for i, e := range records {
		if (start > 0 || i > 0) && rng.IntN(100) < missing {
			continue
		}
		e.Channel = [2]string{"sensor", "archive"}[rng.IntN(2)]
		e.ReceivedMS = start + e.ObservedMS + 10 + rng.IntN(241)
		if rng.IntN(100) < delayed {
			e.ReceivedMS += 1000 + rng.IntN(6001)
		}
		out = append(out, e)
		if rng.IntN(100) < copied {
			// Archive copies and relay retries preserve the upstream origin,
			// proof, observation timestamp and signal, even after reordering.
			retry := e
			retry.Channel = "relay"
			retry.ReceivedMS += 1 + rng.IntN(1300)
			out = append(out, retry)
			if mode == "repeated_forwarding" {
				mirror := e
				if e.Channel == "sensor" {
					mirror.Channel = "archive"
				} else {
					mirror.Channel = "sensor"
				}
				mirror.ReceivedMS += 1 + rng.IntN(700)
				out = append(out, mirror)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Event) int { return cmp.Compare(a.ReceivedMS, b.ReceivedMS) })
	prev := start
	for i := range out {
		out[i].ID = index + i + 1
		out[i].ReceivedMS = max(prev+1, out[i].ReceivedMS)
		prev = out[i].ReceivedMS
	}
	return out
}
