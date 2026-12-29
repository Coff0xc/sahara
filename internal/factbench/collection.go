package factbench

import (
	"encoding/hex"
	"slices"
	"strings"
)

// Collect only records in this case's preassigned archive. A relay, a
// repeated proof, or a new receipt from an existing origin cannot add votes.
// Arrival times are compared before reindexing, never sorted by signal.
func collectEvidence(base, archive []Event, enabled bool, totals *Collection) ([]Event, *CollectionCase) {
	record := &CollectionCase{OriginalCount: len(base), Reason: "disabled", Resolution: "disabled", Checks: []Check{}}
	if !enabled {
		return base, record
	}
	totals.Requested++
	combined := slices.Clone(base)
	origins, proofs := map[string]bool{}, map[string]bool{}
	votes := map[string]int{}
	for _, e := range base {
		if !origins[e.Origin] && !proofs[strings.ToLower(e.Proof)] {
			votes[e.Signal]++
		}
		origins[e.Origin], proofs[strings.ToLower(e.Proof)] = true, true
	}
	record.Reason = "corroborate"
	if len(origins) == 1 {
		record.Reason = "single"
	} else if len(votes) > 1 {
		record.Reason = "split"
	}
	first := combined[len(combined)-1].ReceivedMS
	seen := map[string]bool{}
	for _, e := range archive {
		check := Check{Origin: e.Origin, Channel: e.Channel, ObservedMS: e.ObservedMS, ReceivedMS: e.ReceivedMS, Signal: e.Signal, Proof: e.Proof}
		raw, err := hex.DecodeString(e.Proof)
		key := strings.ToLower(e.Proof)
		switch {
		case err != nil || len(raw) != 32 || key == strings.Repeat("0", 64) || e.Origin == "" || e.Channel == "" ||
			(e.Signal != normal && e.Signal != anomaly) || e.ObservedMS < 0 || e.ObservedMS > e.ReceivedMS:
			check.Status = "invalid"
		case e.ReceivedMS <= first:
			check.Status = "stale"
		case proofs[key]:
			check.Status = "duplicate"
		case e.Channel == "relay":
			check.Status = "invalid"
		case origins[e.Origin]:
			// A second reading remains bound to its source even if another
			// delivery subsequently labels the very same proof differently.
			proofs[key] = true
			check.Status = "same_origin"
		default:
			first = e.ReceivedMS
			proofs[key], origins[e.Origin] = true, true
			e.ID = len(combined) + 1
			combined = append(combined, e)
			check.EventID, check.Status = e.ID, "accepted"
			seen[e.Signal] = true
			totals.Admitted++
		}
		if check.Status != "accepted" {
			totals.Rejected++
		}
		record.Checks = append(record.Checks, check)
	}
	switch {
	case len(seen) == 0:
		record.Resolution = "unavailable"
		totals.Unavailable++
	case len(seen) > 1:
		record.Resolution = "mixed"
		totals.Conflicts++
	default:
		record.Resolution = "corroborated"
		leader := normal
		if votes[anomaly] > votes[normal] {
			leader = anomaly
		}
		if votes[normal] == votes[anomaly] {
			record.Resolution = "independent"
		} else if !seen[leader] {
			record.Resolution = "contradicted"
		}
	}
	return combined, record
}
