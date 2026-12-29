package enterprise

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"sync"
	"time"
)

// FairSelector gets only de-identified local inputs. Implementations must
// respect cancellation and must not perform external I/O.
type FairSelector func(context.Context, FairTask) (string, error)
type FairTask struct {
	Slot, Version int
	ReceivedMS    int64
	Signals       []string
}
type fairJob struct {
	FairTask
	seq                              int
	state, reason, failure, decision string
	reserved                         bool
}
type fairLane struct {
	slot, remaining int
	waiting         []fairJob
}
type fairBatch struct {
	round int
	lanes [8][]fairJob
}

func fairLanes(ctx context.Context, tx *sql.Tx, next int, ms int64) ([]fairLane, error) {
	rows, err := tx.QueryContext(ctx, `SELECT r.slot,r.version,r.quota,r.daily-(SELECT count(*) FROM fair_work w WHERE w.slot=r.slot AND w.day=? AND w.reserved=1)
        FROM fair_rules r WHERE r.active=1 ORDER BY (r.slot+8-?)%8`, ms/86400000, next)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type eligible struct{ slot, version, quota, remaining int }
	var rules []eligible
	for rows.Next() {
		var r eligible
		if err = rows.Scan(&r.slot, &r.version, &r.quota, &r.remaining); err != nil {
			return nil, err
		}
		if r.slot < 1 || r.slot > 8 || r.quota < 1 || r.quota > 64 {
			return nil, ErrFairness
		}
		rules = append(rules, r)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	var lanes []fairLane
	for _, r := range rules {
		lane := fairLane{slot: r.slot, remaining: r.remaining}
		jobs, err := tx.QueryContext(ctx, `SELECT w.seq,e.received,e.signal FROM fair_work w JOIN fair_events e ON e.seq=w.seq
            WHERE w.slot=? AND w.version=? AND w.state='waiting' ORDER BY w.seq LIMIT ?`, r.slot, r.version, r.quota)
		if err != nil {
			return nil, err
		}
		for jobs.Next() {
			var signals string
			j := fairJob{FairTask: FairTask{Slot: r.slot, Version: r.version}}
			if err = jobs.Scan(&j.seq, &j.ReceivedMS, &signals); err != nil || ms < j.ReceivedMS || json.Unmarshal([]byte(signals), &j.Signals) != nil {
				jobs.Close()
				return nil, ErrFairness
			}
			lane.waiting = append(lane.waiting, j)
		}
		if err = jobs.Err(); err != nil {
			return nil, err
		}
		lanes = append(lanes, lane)
	}
	return lanes, nil
}

// The transaction owns the round, including a conservative reservation for
// each planned call. Expired work has an unknown call outcome: fence it into
// the manual queue rather than retrying and risking a second charge.
func (q *FairQueue) claim(ctx context.Context, now time.Time, selector bool) (fairBatch, error) {
	var batch fairBatch
	tx, err := q.db.BeginTx(ctx, nil)
	if err != nil {
		return batch, err
	}
	defer tx.Rollback()
	var next, firstCall int
	var clock int64
	ms := now.UnixMilli()
	if err = tx.QueryRowContext(ctx, "SELECT next_slot,next_call,round,clock FROM fair_home").Scan(&next, &firstCall, &batch.round, &clock); err != nil || ms < clock {
		return batch, ErrFairness
	}
	if _, err = tx.ExecContext(ctx, `UPDATE fair_work SET state='failed',failure='interrupted' WHERE state='running' AND deadline<=?`, ms); err != nil {
		return batch, err
	}
	var busy int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM fair_work WHERE state='running'").Scan(&busy); err != nil || busy > 0 {
		return batch, ErrFairness
	}
	lanes, err := fairLanes(ctx, tx, next, ms)
	if err != nil || firstCall < 1 || firstCall > 8 {
		return batch, ErrFairness
	}
	batch.round++
	left, calls := q.limits.Jobs, q.limits.Calls
	stmt, err := tx.PrepareContext(ctx, `UPDATE fair_work SET state='running',round=?,reserved=?,day=?,deadline=?,started=?
        WHERE slot=? AND version=? AND seq=? AND state='waiting' AND reserved=0`)
	if err != nil {
		return batch, err
	}
	defer stmt.Close()
	for left > 0 {
		more := false
		for i := range lanes {
			l := &lanes[i]
			if len(l.waiting) == 0 || left == 0 {
				continue
			}
			more = true
			j := l.waiting[0]
			l.waiting = l.waiting[1:]
			if selector {
				j.reason = "round_budget"
			} else {
				j.reason = "disabled"
			}
			left--
			next = l.slot%8 + 1
			batch.lanes[l.slot-1] = append(batch.lanes[l.slot-1], j)
		}
		if !more {
			break
		}
	}
	// Two independent cursors prevent starvation when the selector budget
	// does not divide the job budget, or only some lanes have daily credit.
	var remaining [8]int
	for _, l := range lanes {
		remaining[l.slot-1] = l.remaining
	}
	origin := firstCall - 1
	for wave := 0; ; wave++ {
		more := false
		for i := range 8 {
			index := (origin + i) % 8
			if len(batch.lanes[index]) <= wave {
				continue
			}
			more = true
			j := &batch.lanes[index][wave]
			if selector && remaining[index] <= 0 {
				j.reason = "daily_budget"
			} else if selector && calls > 0 {
				j.reserved = true
				j.reason = ""
				remaining[index]--
				calls--
				firstCall = j.Slot%8 + 1
			}
			result, err := stmt.ExecContext(ctx, batch.round, j.reserved, ms/86400000, ms+int64(q.limits.RoundMS)+1000, ms, j.Slot, j.Version, j.seq)
			if err != nil {
				return batch, err
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				return batch, ErrFairness
			}
		}
		if !more {
			break
		}
	}
	if _, err = tx.ExecContext(ctx, "UPDATE fair_home SET next_slot=?,next_call=?,round=?,clock=?", next, firstCall, batch.round, ms); err != nil {
		return batch, err
	}
	return batch, tx.Commit()
}

func fairDecision(code string) bool {
	return slices.Contains([]string{"trace_origin", "review_automation", "review_anomaly", "check_event_gap", "review_alternative"}, code)
}

func localDecision(signals []string) string {
	if len(signals) == 0 {
		return "check_event_gap"
	}
	if slices.Contains(signals, "scanner") || slices.Contains(signals, "agent_trace") {
		return "review_automation"
	}
	return "review_anomaly"
}

func (q *FairQueue) process(ctx context.Context, jobs []fairJob, selector FairSelector) {
	deadline, limited := ctx.Deadline()
	exhausted := false
	for i := range jobs {
		j := &jobs[i]
		left := time.Until(deadline)
		if exhausted || ctx.Err() != nil || (limited && left <= 0) {
			// No invocation was started. A committed return to waiting is
			// the only circumstance in which a reservation is released.
			j.state, j.reason, j.reserved = "waiting", "", false
			continue
		}
		if !j.reserved {
			j.state, j.decision = "done", localDecision(j.Signals)
			continue
		}
		task := j.FairTask
		roundBound := limited && left <= time.Duration(q.limits.TimeoutMS)*time.Millisecond
		raw, why := callLocal(ctx, q.limits.TimeoutMS, func(c context.Context) ([]byte, error) {
			choice, err := selector(c, task)
			return []byte(choice), err
		})
		// Equal child and round deadlines can fire before the parent
		// cancellation is observable. Do not start another call in that gap.
		exhausted = roundBound && why == "timeout"
		if why == "selector" && fairDecision(string(raw)) {
			j.state, j.decision = "done", string(raw)
		} else {
			if why == "selector" {
				why = "invalid"
			}
			j.state, j.failure = "failed", why
		}
	}
}

func (q *FairQueue) finish(ctx context.Context, batch fairBatch) error {
	tx, err := q.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `UPDATE fair_work SET state=?,reason=?,failure=?,decision=?,reserved=?,deadline=0,
        started=CASE WHEN ?='waiting' THEN 0 ELSE started END WHERE slot=? AND version=? AND seq=? AND round=? AND state='running'`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, lane := range batch.lanes {
		for _, j := range lane {
			result, err := stmt.ExecContext(ctx, j.state, j.reason, j.failure, j.decision, j.reserved, j.state, j.Slot, j.Version, j.seq, batch.round)
			if err != nil {
				return err
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				return ErrFairness
			}
		}
	}
	return tx.Commit()
}

// Tick never holds a database transaction while evaluating tasks. Each
// nonempty rule receives a separate worker under the same time budget.
func (q *FairQueue) Tick(ctx context.Context, now time.Time, selector FairSelector) error {
	batch, err := q.claim(ctx, now, selector != nil)
	if err != nil {
		return err
	}
	round, cancel := context.WithTimeout(ctx, time.Duration(q.limits.RoundMS)*time.Millisecond)
	defer cancel()
	var workers sync.WaitGroup
	for _, jobs := range batch.lanes {
		if len(jobs) > 0 {
			workers.Go(func() { q.process(round, jobs, selector) })
		}
	}
	workers.Wait()
	return q.finish(ctx, batch)
}

type FairResolution struct {
	Slot     int    `json:"slot"`
	Version  int    `json:"version"`
	Seq      int    `json:"seq"`
	Decision string `json:"decision"`
	Note     string `json:"note"`
}

// Resolve requires a specific local failed item and explicit bounded
// disposition. Retries are idempotent and do not consume another call.
func (q *FairQueue) Resolve(ctx context.Context, x FairResolution) error {
	if !fairDecision(x.Decision) || !calendarLabel(x.Note) {
		return ErrFairness
	}
	r, err := q.db.ExecContext(ctx, `UPDATE fair_work SET state='done',reason=?,decision=? WHERE slot=? AND version=? AND seq=? AND
        (state='failed' OR (state='done' AND failure<>'' AND reason=? AND decision=?))`, x.Note, x.Decision, x.Slot, x.Version, x.Seq, x.Note, x.Decision)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil || n != 1 {
		return ErrFairness
	}
	return nil
}
