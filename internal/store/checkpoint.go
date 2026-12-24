package store

import (
	"context"
	"database/sql"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Coff0xc/sahara/internal/sqliteutil"
)

const checkpointInterval = 750 * time.Millisecond

type checkpointWorker struct {
	cancel         context.CancelFunc
	done           chan struct{}
	once           sync.Once
	primaryPending atomic.Int64
	replicaPending atomic.Int64
	errors         atomic.Uint64
}

// ReplicaCheckpoint reports pending WAL frames from the last checkpoint
// attempt. A reader may pin older frames until its snapshot closes.
type ReplicaCheckpoint struct {
	PrimaryPending, ReplicaPending int64
	Errors                         uint64
}

func (s *Store) ReplicaCheckpoint() ReplicaCheckpoint {
	if s.replica == nil || s.replica.checkpoint == nil {
		return ReplicaCheckpoint{}
	}
	c := s.replica.checkpoint
	return ReplicaCheckpoint{c.primaryPending.Load(), c.replicaPending.Load(), c.errors.Load()}
}

func (s *Store) startCheckpoints() error {
	r := s.replica
	uri, err := sqliteutil.DSN(r.path, url.Values{
		"mode":    {"rw"},
		"_pragma": {"synchronous(FULL)"},
	})
	if err != nil {
		return err
	}
	secondary, err := sql.Open("sqlite", uri)
	if err != nil {
		return err
	}
	secondary.SetMaxOpenConns(1)
	ctx, cancel := context.WithCancel(context.Background())
	c := &checkpointWorker{cancel: cancel, done: make(chan struct{})}
	r.checkpoint = c
	checkpoint := func(ctx context.Context, db *sql.DB, pending *atomic.Int64) {
		var busy, frames, applied int64
		if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &frames, &applied); err != nil {
			if ctx.Err() == nil {
				c.errors.Add(1)
			}
			return
		}
		if frames >= 0 && applied >= 0 {
			pending.Store(max(0, frames-applied))
		}
	}
	go func() {
		defer close(c.done)
		defer secondary.Close()
		ticker := time.NewTicker(checkpointInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !r.available() {
					continue
				}
				budget, cancel := context.WithTimeout(ctx, checkpointInterval)
				checkpoint(budget, s.DB, &c.primaryPending)
				checkpoint(budget, secondary, &c.replicaPending)
				cancel()
			}
		}
	}()
	return nil
}

func (c *checkpointWorker) stop() {
	c.once.Do(func() {
		c.cancel()
		<-c.done
	})
}
