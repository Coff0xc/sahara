package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"sync"
	"time"
)

// Concurrent observations already waiting for a writer can share one FULL
// commit. Never delay an idle writer to fill a batch. Control-plane mutations
// continue to use Write and can acquire the mutex between groups.
type ingestQueue struct {
	mu         sync.Mutex
	active     bool
	ready      chan struct{}
	pending    []*ingestRequest
	dispatched int
}

type ingestRequest struct {
	enqueued time.Time
	ctx      context.Context
	apply    func(*sql.Tx) error
	done     chan bool
	err      error
	// Only an unelected, undispatched standalone follower may remove itself.
	// Access is protected by the queue mutex, including election and dispatch.
	queuedFollower bool
}

const (
	maxIngestBatch   = 16
	maxIngestPending = 256
)

// ErrIngestQueueFull reports a request refused before entering the write
// queue. Its callback has not run and the client can retry the same request.
var ErrIngestQueueFull = errors.New("ingest write queue full")

// Only collect during a handoff on a paired store. Short, overlapping
// writes can amortize two FULL syncs. Never restart the wait budget when a
// leader is scheduled late, and never sleep with the writer mutex held.
const (
	replicaMinGroup    = 3
	replicaBatchWindow = 12 * time.Millisecond
	singletonWindow    = 3 * time.Millisecond
)

func gatherDelay(pending int, age time.Duration) time.Duration {
	if pending <= 0 || pending >= replicaMinGroup {
		return 0
	}
	window := replicaBatchWindow
	if pending == 1 {
		window = singletonWindow
	}
	return max(0, window-age)
}

// Both methods require q.mu. At most one handoff leader can be waiting.
func (q *ingestQueue) enqueue(item *ingestRequest) {
	q.pending = append(q.pending, item)
	if q.ready != nil && len(q.pending) >= replicaMinGroup {
		close(q.ready)
		q.ready = nil
	}
}

// removeFollower requires q.mu. A removed request cannot be selected by
// dispatch or elected as the next leader.
func (q *ingestQueue) removeFollower(item *ingestRequest) bool {
	if !item.queuedFollower {
		return false
	}
	i := slices.Index(q.pending, item)
	if i < 0 {
		return false
	}
	q.pending = slices.Delete(q.pending, i, i+1)
	item.queuedFollower = false
	return true
}

// handoff requires q.mu. There is only one elected leader or active batch.
func (q *ingestQueue) handoff() {
	if len(q.pending) == 0 {
		q.active = false
		q.pending = nil
		return
	}
	q.pending[0].queuedFollower = false
	q.pending[0].done <- true
}

func (q *ingestQueue) gather(ctx context.Context) {
	delay := gatherDelay(len(q.pending), time.Since(q.pending[0].enqueued))
	if delay <= 0 || ctx.Err() != nil {
		return
	}
	ready := make(chan struct{})
	q.ready = ready
	timer := time.NewTimer(delay)
	q.mu.Unlock()
	select {
	case <-ready:
	case <-timer.C:
	case <-ctx.Done():
	}
	timer.Stop()
	q.mu.Lock()
	q.ready = nil
}

func (s *Store) Ingest(ctx context.Context, apply func(*sql.Tx) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	item := &ingestRequest{enqueued: time.Now(), ctx: ctx, apply: apply}
	q := &s.ingest
	q.mu.Lock()
	if err := ctx.Err(); err != nil {
		q.mu.Unlock()
		return err
	}
	// Bound retained callbacks independently of the number of admitted HTTP
	// requests. A batch already dispatched owns at most maxIngestBatch
	// additional requests. Never wait for a slot while retaining new payloads.
	if len(q.pending) >= maxIngestPending {
		s.writeStats.ingestRefused.Add(1)
		q.mu.Unlock()
		return ErrIngestQueueFull
	}
	if q.active {
		item.done = make(chan bool, 1)
		// Paired requests keep their place until the group's durability
		// outcome is known. A replica failure takes precedence over an
		// individual cancellation for requests in that group.
		item.queuedFollower = !s.paired
	}
	q.enqueue(item)
	if q.active {
		q.mu.Unlock()
		var leader bool
		select {
		case leader = <-item.done:
		case <-ctx.Done():
			q.mu.Lock()
			removed := q.removeFollower(item)
			q.mu.Unlock()
			if removed {
				s.writeStats.canceledQueued.Add(1)
				return ctx.Err()
			}
			// An elected or dispatched request still owns caller-local
			// reply state. Wait for its handoff or completion even on
			// cancellation, so its callback cannot outlive the caller.
			leader = <-item.done
		}
		if !leader {
			return item.err
		}
		q.mu.Lock()
		if s.replica != nil {
			q.gather(ctx)
		}
	} else {
		q.active = true
	}
	// A control write can still be committing. Keep admitting followers
	// during that wait, without adding a timer to a free writer. Never
	// block on writeMu while holding the queue mutex.
	queued := time.Now()
	if !s.writeMu.TryLock() {
		q.mu.Unlock()
		var err error
		if s.paired {
			// Paired requests that have entered the queue must learn the
			// group's durability outcome even if their own caller cancels.
			s.writeMu.Lock()
		} else {
			err = s.writeMu.lock(ctx, false)
		}
		q.mu.Lock()
		if err != nil {
			// Cancellation before writer acquisition never dispatches this
			// request. The next pending request takes over as leader.
			q.pending = slices.Delete(q.pending, 0, 1)
			q.handoff()
			q.mu.Unlock()
			s.writeStats.canceledQueued.Add(1)
			return err
		}
	}
	writerWait := time.Since(queued)
	defer s.writeMu.Unlock()
	if !s.paired && ctx.Err() != nil {
		// Cancellation can race with the immediate lock or a handoff.
		q.pending = slices.Delete(q.pending, 0, 1)
		q.handoff()
		q.mu.Unlock()
		s.writeStats.canceledQueued.Add(1)
		return ctx.Err()
	}
	n := min(len(q.pending), maxIngestBatch)
	batch := q.pending[:n:n]
	for _, req := range batch {
		req.queuedFollower = false
	}
	q.pending = q.pending[n:]
	q.dispatched = n
	q.mu.Unlock()

	dispatched := time.Now()
	var wait time.Duration
	for _, req := range batch {
		elapsed := dispatched.Sub(req.enqueued)
		wait += elapsed
		s.writeStats.ingestWait.observe(elapsed)
	}
	s.writeStats.batches.Add(1)
	s.writeStats.items.Add(uint64(n))
	// Only the active queue leader dispatches a batch. Readers sample atomically.
	if uint64(n) > s.writeStats.maxGroup.Load() {
		s.writeStats.maxGroup.Store(uint64(n))
	}
	s.writeStats.waitNanos.Add(uint64(wait))
	if n == maxIngestBatch {
		s.writeStats.fullBatches.Add(1)
	}

	// Always wake waiters, even if an unexpected panic unwinds the transaction.
	failure := errors.New("ingest transaction aborted")
	defer func() {
		for _, other := range batch[1:] {
			if failure != nil {
				other.err = failure
			}
			other.done <- false
		}
		// The remaining pending slice can share this backing array. Release
		// completed callbacks so later batches cannot retain their payloads.
		clear(batch)
		q.mu.Lock()
		q.dispatched = 0
		q.handoff()
		q.mu.Unlock()
	}()
	if len(batch) == 1 {
		failure = s.writeLocked(ctx, nil, writerWait, apply)
		return failure
	}
	// A single disconnected client cannot cancel an unrelated commit.
	groupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	failure = s.writeLocked(groupCtx, nil, writerWait, func(tx *sql.Tx) error {
		// Bind once per group. The transaction closes both handles, including
		// on rollback, and the compiled programs stay on the writer.
		savepoint := tx.StmtContext(groupCtx, s.observations.savepoint)
		release := tx.StmtContext(groupCtx, s.observations.release)
		for _, req := range batch {
			if req.err = req.ctx.Err(); req.err != nil {
				continue
			}
			if _, err := savepoint.ExecContext(groupCtx); err != nil {
				return err
			}
			req.err = req.apply(tx)
			if req.err == nil {
				req.err = req.ctx.Err()
			}
			if req.err != nil {
				if _, err := tx.ExecContext(groupCtx, "ROLLBACK TO observation"); err != nil {
					return err
				}
			}
			if _, err := release.ExecContext(groupCtx); err != nil {
				return err
			}
		}
		return nil
	})
	if failure != nil {
		return failure
	}
	return item.err
}
