package factbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/risk"
)

// R3/R4 did not archive extra observers. For those exercises simulate a
// distinct reserve as part of workload assignment, before any policy runs.
// Each journal observes the same synthetic transaction through its own
// channel. Neither a case label nor a verdict is an input to a collector.
func simulateJournals(seed, index int, denied bool) []Event {
	rng := rand.New(rand.NewPCG(uint64(seed), 0x52354a524e4c0000+uint64(index)))
	pool := []Event{}
	if rng.IntN(16) == 0 {
		return pool
	} // shared collection outage
	// Fixed synthetic stress assumptions, not production estimates. Each
	// observer independently misses, misreads or forwards one record.
	sources := []string{"access_log", "policy_log", "app_journal", "client_receipt"}
	at := 0
	for _, i := range rng.Perm(len(sources)) {
		if rng.IntN(8) == 0 {
			continue
		}
		observation := denied != (rng.IntN(8) == 0)
		channel, raw, signal := "archive", "", "normal"
		switch sources[i] {
		case "access_log":
			channel, raw = "http", "200"
			if observation {
				raw = "403"
			}
			if raw == "403" {
				signal = anomaly
			}
		case "policy_log":
			status, outcome, code := 200, "preview", job.Matched
			if observation {
				status, outcome, code = 403, "unchanged", job.Denied
			}
			raw = risk.Assess("exercise", status, outcome, []string{code}).Reason
			if raw == "validated_write_denied" {
				signal = anomaly
			}
		case "app_journal":
			channel, raw = "ssh", "preview_recorded"
			if observation {
				raw = "denial_recorded"
			}
			if raw == "denial_recorded" {
				signal = anomaly
			}
		case "client_receipt":
			channel, raw = "mcp", "read_ack"
			if observation {
				raw = "write_rejected"
			}
			if raw == "write_rejected" {
				signal = anomaly
			}
		}
		at += 100 + rng.IntN(900)
		observed := 1 + rng.IntN(90)
		proof := digest(fmt.Sprintf("journal-v1/%d/%d/%s/%s/%d", seed, index, sources[i], raw, observed))
		e := Event{Origin: sources[i], Channel: channel, Signal: signal, Proof: proof, ObservedMS: observed, ReceivedMS: at}
		pool = append(pool, e)
		if rng.IntN(8) == 0 {
			at++
			e.Channel, e.ReceivedMS = "relay", at
			pool = append(pool, e)
		}
	}
	return pool
}

func inputs(seed, pairs int, suite string) ([]Case, [][]Event, error) {
	if seed < 1 || seed > 2147483647 || pairs < 12 || pairs > 200 {
		return nil, nil, ErrRange
	}
	pool := make([][]Event, pairs)
	record := func(i int, denied bool) { pool[i] = simulateJournals(seed, i, denied) }
	var cases []Case
	switch suite {
	case "original":
		cases = generateOriginal(seed, pairs, record)
	case "holdout":
		cases = generateHoldout(seed, pairs, record)
	case "unseen":
		return unseenCases(seed, pairs), unseenReserve(seed, pairs), nil
	default:
		return nil, nil, errors.New("unknown benchmark suite")
	}
	for i, c := range cases {
		for j := range pool[i] {
			pool[i][j].ID = len(c.Events) + j + 1
			pool[i][j].ReceivedMS += c.Events[len(c.Events)-1].ReceivedMS
		}
	}
	return cases, pool, nil
}

type inputRow struct {
	ID       int     `json:"id"`
	Scenario string  `json:"scenario"`
	Variant  string  `json:"variant"`
	Truth    string  `json:"truth"`
	Events   []Event `json:"events"`
}

// The commitment binds labels for offline scoring. It is not passed to any
// decision routine. Raw input and reserve remain independently identifiable.
func inputDigest(suite string, seed int, cases []Case, pool [][]Event) string {
	version := "sahara-alert-evidence-" + suite + "-v1"
	if pool != nil {
		version = "sahara-alert-reserve-" + suite + "-v1"
	}
	rows := make([]inputRow, len(cases))
	for i, c := range cases {
		events := c.Events
		if pool != nil {
			events = pool[i]
		}
		rows[i] = inputRow{c.ID, c.Scenario, c.Variant, c.Truth, events}
	}
	raw, _ := json.Marshal(struct {
		Version string     `json:"version"`
		Seed    int        `json:"seed"`
		Pairs   int        `json:"pairs"`
		Cases   []inputRow `json:"cases"`
	}{version, seed, len(cases), rows})
	return digest(string(raw))
}
