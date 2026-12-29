package store

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"
)

// Concurrent observations already waiting for a writer can share one FULL
// commit. Never delay an idle writer to fill a batch. Control-plane mutations
// continue to use Write and can acquire the mutex between groups.
type ingestQueue struct {
	mu      sync.Mutex
	active  bool
	ready   chan struct{}
	pending []*ingestRequest
}

type ingestRequest struct {
	enqueued time.Time
	ctx      context.Context
	apply    func(*sql.Tx) error
	done     chan bool
	err      error
}

const maxIngestBatch = 16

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
	if q.active {
		item.done = make(chan bool, 1)
	}
	q.enqueue(item)
	if q.active {
		q.mu.Unlock()
		// The callback owns caller-local reply state. Its caller cannot leave
		// while it might still run, even on cancellation.
		if leader := <-item.done; !leader {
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
		s.writeMu.Lock()
		q.mu.Lock()
	}
	writerWait := time.Since(queued)
	defer s.writeMu.Unlock()
	n := min(len(q.pending), maxIngestBatch)
	batch := q.pending[:n:n]
	q.pending = q.pending[n:]
	q.mu.Unlock()

	dispatched := time.Now()
	var wait time.Duration
	for _, req := range batch {
		wait += dispatched.Sub(req.enqueued)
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
		q.mu.Lock()
		if len(q.pending) == 0 {
			q.active = false
			q.pending = nil
		} else {
			q.pending[0].done <- true
		}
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
