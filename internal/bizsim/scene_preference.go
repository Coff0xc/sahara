package bizsim

import (
	"slices"
	"strconv"
)

// Simulation shifts use UTC so two probes with different local time zones
// reserve the same lane. Urgent jobs seek the active shift, routine jobs
// queue for the next start, and complex jobs leave one full shift for prep.
// The assignment step still checks for another booking on that lane.
func (q IntakePolicy) schedule(f Field) (string, bool) {
	const shiftSeconds = 8 * 3600
	shifts := [...]string{"早班", "中班", "晚班"}
	if q.unix <= 0 || len(f.Options) != len(shifts) {
		return "", false
	}
	for _, name := range shifts {
		if !slices.Contains(f.Options, name) {
			return "", false
		}
	}
	// Shifts start at 06:00, 14:00 and 22:00. Offset midnight into
	// the previous day's late shift before computing the cyclic slot.
	current := (q.unix + 18*3600) % (24 * 3600) / shiftSeconds
	lead := int64(1)
	switch q.Variant {
	case 2:
		lead = 0
	case 3:
		lead = 2
	}
	return shifts[(current+lead)%int64(len(shifts))], true
}

// Only the two compiled windows below are policy-controlled. The operator
// retains control of actual elapsed hours, sample intervals and findings.
func (q IntakePolicy) window(f Field) (string, bool) {
	if q.tickSeconds < 10 || q.tickSeconds > 3600 || f.Min != 1 {
		return "", false
	}
	switch {
	case f.Key == "rounds" && f.Max == 60:
		// A round can take up to 60 seconds. Budget one slice for a fast
		// reading, the four-slice intake window for ordinary sampling,
		// or three such windows for an extended investigation.
		windows := 4
		switch q.Variant {
		case 2:
			windows = 1
		case 3:
			windows = 12
		}
		perSlice := (q.tickSeconds + 59) / 60
		return strconv.Itoa(min(f.Max, perSlice*windows)), true
	case f.Key == "hours" && q.resource == "compute-gpu-allocation" && f.Max == 24:
		// The GPU ledger charges card-hours. Reserve an hour for a short
		// run, one shift for normal work or a full day for a long job.
		hours := 8
		switch q.Variant {
		case 2:
			hours = 1
		case 3:
			hours = 24
		}
		return strconv.Itoa(hours), true
	}
	return "", false
}
