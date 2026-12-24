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

const (
	checkpointInterval      = 400 * time.Millisecond
	checkpointCatchUpFrames = 4096
	checkpointTailFrames    = 512
)

type checkpointWorker struct {
	cancel         context.CancelFunc
	done           chan struct{}
	once           sync.Once
	primaryPending atomic.Int64
	replicaPending atomic.Int64
	primaryLog     atomic.Int64
	replicaLog     atomic.Int64
	errors         atomic.Uint64
}

// ReplicaCheckpoint reports pending WAL frames from the last checkpoint
// attempt. A reader may pin older frames until its snapshot closes.
type ReplicaCheckpoint struct {
	PrimaryPending, ReplicaPending int64
	PrimaryLog, ReplicaLog         int64
	Errors                         uint64
}

func (s *Store) ReplicaCheckpoint() ReplicaCheckpoint {
	if s.replica == nil || s.replica.checkpoint == nil {
		return ReplicaCheckpoint{}
	}
	c := s.replica.checkpoint
	return ReplicaCheckpoint{
		PrimaryPending: c.primaryPending.Load(), ReplicaPending: c.replicaPending.Load(),
		PrimaryLog: c.primaryLog.Load(), ReplicaLog: c.replicaLog.Load(),
		Errors: c.errors.Load(),
	}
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
	// Bootstrap can leave an entire replica in the WAL. Flush before
	// readiness so reads and the first live commits do not compete with it.
	c.run(ctx, r.writer, "PRAGMA main.wal_checkpoint(PASSIVE)", &c.primaryPending, &c.primaryLog)
	c.run(ctx, r.writer, "PRAGMA recovery.wal_checkpoint(PASSIVE)", &c.replicaPending, &c.replicaLog)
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
				budget, cancel := context.WithTimeout(ctx, 2*checkpointInterval)
				mainTail := c.run(budget, s.DB, "PRAGMA wal_checkpoint(PASSIVE)", &c.primaryPending, &c.primaryLog)
				replicaTail := c.run(budget, secondary, "PRAGMA wal_checkpoint(PASSIVE)", &c.replicaPending, &c.replicaLog)
				cancel()
				// An uninterrupted writer can outrun every passive pass by
				// a handful of frames and prevent WAL reuse indefinitely.
				// Coordinate only that small tail. PASSIVE never waits for
				// an older reader and a pinned reader keeps its snapshot.
				if mainTail || replicaTail {
					s.writeMu.Lock()
					if ctx.Err() == nil && r.available() {
						if mainTail {
							c.run(ctx, r.writer, "PRAGMA main.wal_checkpoint(PASSIVE)", &c.primaryPending, &c.primaryLog)
						}
						if replicaTail {
							c.run(ctx, r.writer, "PRAGMA recovery.wal_checkpoint(PASSIVE)", &c.replicaPending, &c.replicaLog)
						}
					}
					s.writeMu.Unlock()
				}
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

type checkpointDB interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (c *checkpointWorker) run(ctx context.Context, db checkpointDB, query string, pending, log *atomic.Int64) bool {
	var busy, frames, applied int64
	if err := db.QueryRowContext(ctx, query).Scan(&busy, &frames, &applied); err != nil {
		if ctx.Err() == nil {
			c.errors.Add(1)
		}
		return false
	}
	if frames < 0 || applied < 0 {
		return false
	}
	outstanding := max(0, frames-applied)
	pending.Store(outstanding)
	log.Store(frames)
	return shouldCatchUp(busy, frames, outstanding)
}

func shouldCatchUp(busy, frames, outstanding int64) bool {
	return busy == 0 && frames >= checkpointCatchUpFrames && outstanding > 0 && outstanding <= checkpointTailFrames
}
