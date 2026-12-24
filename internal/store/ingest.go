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
	pending []*ingestRequest
}

type ingestRequest struct {
	ctx   context.Context
	apply func(*sql.Tx) error
	done  chan bool
	err   error
}

const maxIngestBatch = 16

// Coalesce small groups on a busy paired writer. Once there is enough
// work to amortize a commit, drain immediately instead of adding latency.
const replicaBatchWindow = 3 * time.Millisecond
const replicaMinGroup = 4

func (s *Store) Ingest(ctx context.Context, apply func(*sql.Tx) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	item := &ingestRequest{ctx: ctx, apply: apply, done: make(chan bool, 1)}
	q := &s.ingest
	q.mu.Lock()
	q.pending = append(q.pending, item)
	if q.active {
		q.mu.Unlock()
		// The callback owns caller-local reply state. Its caller cannot leave
		// while it might still run, even on cancellation.
		if leader := <-item.done; !leader {
			return item.err
		}
		q.mu.Lock()
		if s.replica != nil && len(q.pending) < replicaMinGroup {
			// Only a writer already handing off a backlog can gather another
			// request. An idle writer never waits for a batch.
			q.mu.Unlock()
			timer := time.NewTimer(replicaBatchWindow)
			select {
			case <-timer.C:
			case <-ctx.Done():
			}
			timer.Stop()
			q.mu.Lock()
		}
	} else {
		q.active = true
	}
	n := min(len(q.pending), maxIngestBatch)
	batch := q.pending[:n:n]
	q.pending = q.pending[n:]
	q.mu.Unlock()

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
		failure = s.Write(ctx, apply)
		return failure
	}
	// A single disconnected client cannot cancel an unrelated commit.
	groupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	failure = s.Write(groupCtx, func(tx *sql.Tx) error {
		for _, req := range batch {
			if req.err = req.ctx.Err(); req.err != nil {
				continue
			}
			if _, err := tx.ExecContext(groupCtx, "SAVEPOINT observation"); err != nil {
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
			if _, err := tx.ExecContext(groupCtx, "RELEASE observation"); err != nil {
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
