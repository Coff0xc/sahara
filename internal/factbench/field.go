package factbench

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"slices"
)

// A synthetic installation is fixed for a whole run. Distinct readers can
// share a feed, but each reader has its own calibration and local error.
type fieldReader struct {
	origin string
	family int
	bias   int
	spread int
}

func fieldRNG(seed, id int, stream uint64) *rand.Rand {
	return rand.New(rand.NewPCG(0x6669656c64000000+stream, uint64(seed)<<16|uint64(id)))
}

func fieldLayout(seed int) [8]fieldReader {
	var layout [8]fieldReader
	groups := fieldRNG(seed, 0, 1).Perm(len(layout))
	calibration := fieldRNG(seed, 0, 2)
	grades := calibration.Perm(len(layout))
	for i := range layout {
		g := [8]int{1, 1, 1, 2, 2, 3, 3, 4}[groups[i]]
		width := [4]int{14, 26, 45, 65}[grades[i]/2] + calibration.IntN(10)
		layout[i] = fieldReader{fmt.Sprintf("source-%d", i+1), g, calibration.IntN(19) - 9, width}
	}
	return layout
}

// fieldFamilies is a post-replay scoring key. No generated event or source
// identifier encodes this mapping. The standalone reader has its own family.
func fieldFamilies(seed int) map[string]string {
	if seed < 1 || seed > 2147483647 {
		return nil
	}
	result := make(map[string]string, 8)
	for _, reader := range fieldLayout(seed) {
		result[reader.origin] = fmt.Sprintf("family-%d", reader.family)
	}
	return result
}

func fieldCases(seed, pairs int) []Case {
	cases, _ := fieldInputs(seed, pairs)
	return cases
}

func fieldReserve(seed, pairs int) [][]Event {
	_, pool := fieldInputs(seed, pairs)
	return pool
}

func fieldInputs(seed, pairs int) ([]Case, [][]Event) {
	if seed < 1 || seed > 2147483647 || pairs < 12 || pairs > 200 {
		return nil, nil
	}
	readers := fieldLayout(seed)
	// Balance the full batch while keeping conditions, allocation and all
	// timestamps independent of the hidden sign of the measured quantity.
	states := fieldRNG(seed, 0, 3).Perm(200)
	cases := make([]Case, pairs)
	reserve := make([][]Event, pairs)
	for i := range cases {
		active := states[i] < 100
		cases[i], reserve[i] = fieldSample(seed, i+1, active, readers)
		cases[i].Truth = "normal"
		if active {
			cases[i].Truth = "anomaly"
		}
	}
	return cases, reserve
}

// A condition persists for five consecutive samples. An affected source
// or feed may continue reporting a held value even as the underlying state
// changes. The condition schedule does not depend on measurement outcomes.
type fieldCondition struct {
	name   string
	family int
	reader int
	held   int
}

func fieldEnvironment(seed, id int) fieldCondition {
	period := (id - 1) / 5
	order := fieldRNG(seed, period/10, 4).Perm(10)
	mode := order[period%10]
	rng := fieldRNG(seed, period, 5)
	regime := fieldCondition{name: "steady_network", held: 20 + rng.IntN(17)}
	if rng.IntN(2) == 1 {
		regime.held = -regime.held
	}
	switch {
	case mode < 2:
		regime.name = "common_drift"
	case mode < 4:
		regime.name = "family_stall"
		regime.family = 1 + rng.IntN(3)
	case mode < 6:
		regime.name = "reader_stall"
		regime.reader = rng.IntN(8)
	}
	return regime
}

func fieldSample(seed, id int, active bool, readers [8]fieldReader) (Case, []Event) {
	// Preallocate the two pools independently of every reading. Neither a
	// lost delivery nor a downstream decision can move a reader across pools.
	allocation := fieldRNG(seed, id, 6)
	order := allocation.Perm(len(readers))
	split := 4 + allocation.IntN(2)
	env := fieldEnvironment(seed, id)
	variant := [6]string{"steady_transport", "steady_transport", "partial_capture", "late_arrival", "repeated_forwarding", "mixed_transport"}[fieldRNG(seed, id, 7).IntN(6)]
	c := Case{ID: id, Scenario: env.name, Variant: variant}

	// Synthetic units only. A common disturbance shifts all readings. Each
	// feed adds one shared deviation, then each reader adds independent noise.
	rng := fieldRNG(seed, id, 8)
	level := 14 + rng.IntN(18)
	if !active {
		level = -level
	}
	level += rng.IntN(9) - 4
	if env.name == "common_drift" {
		level += env.held
	}
	var offsets [4]int
	for i := range offsets {
		offsets[i] = rng.IntN(23) - 11
	}
	metadata := fieldRNG(seed, id, 9)
	records := make([]Event, 0, len(order))
	for _, index := range order {
		reader := readers[index]
		value := level + offsets[reader.family-1] + reader.bias + rng.IntN(2*reader.spread+1) - reader.spread
		positiveTie := rng.IntN(2) == 1
		if env.name == "family_stall" && reader.family == env.family || env.name == "reader_stall" && index == env.reader {
			value = env.held
		}
		e := Event{ObservedMS: 1 + metadata.IntN(2000), Origin: reader.origin, Signal: "normal"}
		if value > 0 || value == 0 && positiveTie {
			e.Signal = "anomaly"
		}
		raw := fmt.Sprintf("sahara-alert-evidence-field-v1/%d/%s/%d/%s/%016x", id, e.Origin, e.ObservedMS, e.Signal, metadata.Uint64())
		e.Proof = fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
		records = append(records, e)
	}
	c.Events = fieldDeliver(records[:split], variant, fieldRNG(seed, id, 10), 0, 0)
	start := max(2000, c.Events[len(c.Events)-1].ReceivedMS) + 100
	return c, fieldDeliver(records[split:], variant, fieldRNG(seed, id, 11), len(c.Events), start)
}

func fieldDeliver(records []Event, variant string, rng *rand.Rand, index, start int) []Event {
	loss, delay, retry := 10, 8, 10
	switch variant {
	case "partial_capture":
		loss = 60
	case "late_arrival":
		delay = 66
	case "repeated_forwarding":
		retry = 72
	case "mixed_transport":
		loss, delay, retry = 35, 40, 45
	}
	out := make([]Event, 0, len(records)*2)
	for i, e := range records {
		// The sampled population consists of received alerts. Only a single
		// randomly assigned live reader is guaranteed; an archive can be empty.
		if (i != 0 || start != 0) && rng.IntN(100) < loss {
			continue
		}
		e.Channel = [2]string{"sensor", "archive"}[rng.IntN(2)]
		e.ReceivedMS = start + e.ObservedMS + 1 + rng.IntN(400)
		if rng.IntN(100) < delay {
			e.ReceivedMS += 1500 + rng.IntN(5000)
		}
		out = append(out, e)
		if rng.IntN(100) < retry {
			forwarded := e
			forwarded.Channel = "relay"
			forwarded.ReceivedMS += 1 + rng.IntN(1100)
			out = append(out, forwarded)
			if rng.IntN(3) == 0 {
				forwarded.Channel = "archive"
				if e.Channel == "archive" {
					forwarded.Channel = "sensor"
				}
				forwarded.ReceivedMS += 1 + rng.IntN(1000)
				out = append(out, forwarded)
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
