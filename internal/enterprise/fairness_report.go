package enterprise

import (
	"context"
	"slices"
	"time"
)

type FairRuleStatus struct {
	FairRule
	Active       bool           `json:"active"`
	Mode         string         `json:"mode"`
	Note         string         `json:"note,omitempty"`
	Scanned      int            `json:"scan_through"`
	Through      int            `json:"completed_through"`
	Input        int            `json:"input"`
	Completed    int            `json:"completed"`
	Failed       int            `json:"failed"`
	Waiting      int            `json:"waiting"`
	Running      int            `json:"running"`
	Skipped      int            `json:"skipped"`
	Transferred  int            `json:"transferred"`
	Unreviewed   int            `json:"unreviewed"`
	Reservations int            `json:"selector_reservations"`
	WaitP95      *int64         `json:"completed_wait_p95_ms"`
	Oldest       int64          `json:"oldest_wait_ms"`
	SkipReasons  map[string]int `json:"skip_reasons"`
	Failures     map[string]int `json:"failure_history"`
	Fallback     map[string]int `json:"local_fallback"`
	Decisions    map[string]int `json:"decisions"`
	Manual       int            `json:"manually_resolved"`
}

type FairFailure struct {
	Slot    int    `json:"slot"`
	Version int    `json:"version"`
	Seq     int    `json:"seq"`
	Reason  string `json:"reason"`
}

type FairReport struct {
	Limits ReviewLimits     `json:"limits"`
	Round  int              `json:"round"`
	Events int              `json:"events"`
	Rules  []FairRuleStatus `json:"rules"`
	Manual []FairFailure    `json:"manual_queue_first_100"`
}

// Status uses a single snapshot and derives the completion frontier from
// the first open item, never from a successful row after a gap.
func (q *FairQueue) Status(ctx context.Context, now time.Time) (FairReport, error) {
	result := FairReport{Limits: q.limits, Rules: []FairRuleStatus{}, Manual: []FairFailure{}}
	tx, err := q.db.BeginTx(ctx, nil)
	if err != nil {
		return FairReport{}, err
	}
	defer tx.Rollback()
	var clock int64
	if err = tx.QueryRowContext(ctx, "SELECT round,clock,(SELECT count(*) FROM fair_events) FROM fair_home").Scan(&result.Round, &clock, &result.Events); err != nil || clock > now.UnixMilli() {
		return FairReport{}, ErrFairness
	}
	rows, err := tx.QueryContext(ctx, "SELECT slot,version,category,quota,daily,scan,active,mode,note,input FROM fair_rules ORDER BY slot,version")
	if err != nil {
		return FairReport{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var r FairRuleStatus
		if err = rows.Scan(&r.Slot, &r.Version, &r.Category, &r.Quota, &r.Daily, &r.Scanned, &r.Active, &r.Mode, &r.Note, &r.Input); err != nil {
			return FairReport{}, err
		}
		result.Rules = append(result.Rules, r)
	}
	if err = rows.Err(); err != nil {
		return FairReport{}, err
	}
	for i := range result.Rules {
		r := &result.Rules[i]
		r.Through = r.Scanned
		r.SkipReasons, r.Failures, r.Fallback, r.Decisions = map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}
		var delays []int64
		work, err := tx.QueryContext(ctx, `SELECT w.seq,w.state,w.reason,w.failure,w.decision,w.reserved,w.started,e.received FROM fair_work w
            JOIN fair_events e ON e.seq=w.seq WHERE w.slot=? AND w.version=? ORDER BY w.seq`, r.Slot, r.Version)
		if err != nil {
			return FairReport{}, err
		}
		for work.Next() {
			var seq, reserved int
			var started, received int64
			var state, reason, failure, decision string
			if err = work.Scan(&seq, &state, &reason, &failure, &decision, &reserved, &started, &received); err != nil || received > now.UnixMilli() || seq > r.Scanned {
				work.Close()
				return FairReport{}, ErrFairness
			}
			r.Reservations += reserved
			if failure != "" {
				r.Failures[failure]++
			}
			switch state {
			case "done":
				if !fairDecision(decision) || started < received {
					work.Close()
					return FairReport{}, ErrFairness
				}
				r.Completed++
				r.Decisions[decision]++
				if failure != "" {
					r.Manual++
				} else if reason != "" {
					r.Fallback[reason]++
				}
				delays = append(delays, started-received)
			case "failed":
				r.Failed++
				if len(result.Manual) < 100 {
					result.Manual = append(result.Manual, FairFailure{r.Slot, r.Version, seq, failure})
				}
			case "waiting":
				r.Waiting++
			case "running":
				r.Running++
			case "skipped":
				if !calendarLabel(reason) {
					work.Close()
					return FairReport{}, ErrFairness
				}
				r.Skipped++
				r.SkipReasons[reason]++
			case "transferred":
				r.Transferred++
			default:
				work.Close()
				return FairReport{}, ErrFairness
			}
			if state == "waiting" || state == "running" || state == "failed" {
				r.Through = min(r.Through, seq-1)
				r.Oldest = max(r.Oldest, now.UnixMilli()-received)
				r.Unreviewed++
			}
		}
		if err = work.Err(); err != nil {
			return FairReport{}, err
		}
		if r.Input != r.Completed+r.Unreviewed+r.Transferred+r.Skipped || r.Unreviewed != r.Waiting+r.Running+r.Failed {
			return FairReport{}, ErrFairness
		}
		if len(delays) > 0 {
			slices.Sort(delays)
			p := delays[(95*len(delays)-1)/100]
			r.WaitP95 = &p
		}
	}
	return result, tx.Commit()
}
