package factbench

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"slices"
)

// The same eight synthetic readers recur across the batch. Quality and
// upstream membership are independently assigned once per installation.
// They are latent simulation parameters, never part of a delivered event.
type auditReader struct {
	origin        string
	upstream      int
	errorPermille int
}

func auditRNG(seed, id int, stream uint64) *rand.Rand {
	return rand.New(rand.NewPCG(0x6175646974000000+stream, uint64(seed)<<16|uint64(id)))
}

func auditInstallation(seed int) [8]auditReader {
	var readers [8]auditReader
	quality := auditRNG(seed, 0, 1)
	tiers := quality.Perm(len(readers))
	links := auditRNG(seed, 0, 2).Perm(len(readers))
	// Illustrative independent measurement errors. No origin number or
	// upstream is permanently assigned a particular level across batches.
	for i := range readers {
		tier := tiers[i] / 2
		rate := [4]int{35, 115, 205, 310}[tier] + quality.IntN(66)
		readers[i] = auditReader{fmt.Sprintf("source-%d", i+1), links[i] % 3, rate}
	}
	return readers
}

func auditCases(seed, pairs int) []Case {
	cases, _ := auditInputs(seed, pairs)
	return cases
}

func auditReserve(seed, pairs int) [][]Event {
	_, pool := auditInputs(seed, pairs)
	return pool
}

func auditInputs(seed, pairs int) ([]Case, [][]Event) {
	if seed < 1 || seed > 2147483647 || pairs < 12 || pairs > 200 {
		return nil, nil
	}
	installation := auditInstallation(seed)
	// Balance the full batch. Neither delivery nor calibration uses this
	// random stream. Smaller requested batches use the same prefix.
	states := auditRNG(seed, 0, 3).Perm(200)
	cases := make([]Case, pairs)
	pool := make([][]Event, pairs)
	for i := range cases {
		active := states[i] < 100
		cases[i], pool[i] = auditSample(seed, i+1, active, installation)
		cases[i].Truth = "normal"
		if active {
			cases[i].Truth = "anomaly"
		}
	}
	return cases, pool
}

func auditSample(seed, id int, active bool, readers [8]auditReader) (Case, []Event) {
	// Preassign distinct live and stored origins before drawing observations.
	assignment := auditRNG(seed, id, 4)
	indices := assignment.Perm(len(readers))
	split := 4 + assignment.IntN(2)
	conditions := auditRNG(seed, id, 5)
	c := Case{ID: id}
	c.Scenario = [...]string{"routine_sampling", "routine_sampling", "routine_sampling", "routine_sampling", "upstream_shift", "upstream_shift", "ambient_shift", "coupled_shift"}[conditions.IntN(8)]
	c.Variant = [...]string{"steady_transport", "steady_transport", "partial_capture", "late_arrival", "repeated_forwarding", "mixed_transport"}[conditions.IntN(6)]

	// Common disturbances are unrelated readings, so they can coincide
	// with the actual state. A disturbed upstream has a single reading
	// shared by its members, including readers assigned to the other pool.
	ambient := c.Scenario == "ambient_shift" || c.Scenario == "coupled_shift"
	upstream := c.Scenario == "upstream_shift" || c.Scenario == "coupled_shift"
	siteValue, feedValue := conditions.IntN(2) == 1, conditions.IntN(2) == 1
	affected := conditions.IntN(3)
	noise := auditRNG(seed, id, 6)
	metadata := auditRNG(seed, id, 7)
	records := make([]Event, len(readers))
	for i, index := range indices {
		reader := readers[index]
		reading := active
		if noise.IntN(100) < 70 && ambient {
			reading = siteValue
		}
		if upstream && reader.upstream == affected {
			reading = feedValue
		}
		if noise.IntN(1000) < reader.errorPermille {
			reading = !reading
		}
		e := Event{Origin: reader.origin, ObservedMS: 1 + metadata.IntN(1800), Signal: "normal"}
		if reading {
			e.Signal = "anomaly"
		}
		data := fmt.Sprintf("sahara-alert-evidence-audit-v1/%d/%s/%d/%s/%016x", id, e.Origin, e.ObservedMS, e.Signal, metadata.Uint64())
		e.Proof = fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
		records[i] = e
	}
	c.Events = auditTransport(records[:split], c.Variant, auditRNG(seed, id, 8), 0, 0)
	start := max(1800, c.Events[len(c.Events)-1].ReceivedMS) + 200
	pool := auditTransport(records[split:], c.Variant, auditRNG(seed, id, 9), len(c.Events), start)
	return c, pool
}

// The live population is conditional on receipt of an alert. Its first
// randomly assigned observation is always delivered. All stored records may
// be lost. Delivery, including forwarding, never inspects the reading.
func auditTransport(records []Event, mode string, rng *rand.Rand, index, start int) []Event {
	loss, late, retry := 10, 10, 12
	switch mode {
	case "partial_capture":
		loss = 58
	case "late_arrival":
		late = 65
	case "repeated_forwarding":
		retry = 78
	case "mixed_transport":
		loss, late, retry = 35, 45, 50
	}
	out := make([]Event, 0, len(records)*2)
	for i, e := range records {
		if (start > 0 || i > 0) && rng.IntN(100) < loss {
			continue
		}
		e.Channel = [2]string{"sensor", "archive"}[rng.IntN(2)]
		e.ReceivedMS = start + e.ObservedMS + 15 + rng.IntN(371)
		if rng.IntN(100) < late {
			e.ReceivedMS += 1200 + rng.IntN(6000)
		}
		out = append(out, e)
		if rng.IntN(100) < retry {
			copyEvent := e
			copyEvent.Channel = "relay"
			copyEvent.ReceivedMS += 1 + rng.IntN(1800)
			out = append(out, copyEvent)
			if rng.IntN(2) == 1 {
				if e.Channel == "sensor" {
					copyEvent.Channel = "archive"
				} else {
					copyEvent.Channel = "sensor"
				}
				copyEvent.ReceivedMS += 1 + rng.IntN(600)
				out = append(out, copyEvent)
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
