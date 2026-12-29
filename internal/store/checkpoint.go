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
	checkpointInterval         = 400 * time.Millisecond
	checkpointBackgroundBudget = 2 * checkpointInterval
	checkpointTailBudget       = checkpointInterval / 4
	checkpointCatchUpFrames    = 4096
	checkpointTailFrames       = 512
)

type checkpointVolume struct {
	passive, noop string // schema-qualified statements on the pinned writer

	pending, log                                        atomic.Int64
	backgroundRuns, backgroundNanos, backgroundTimeouts atomic.Uint64
	tailRuns, tailNanos, tailTimeouts, tailSkipped      atomic.Uint64
}

func newCheckpointVolume(schema string) checkpointVolume {
	return checkpointVolume{
		passive: "PRAGMA " + schema + ".wal_checkpoint(PASSIVE)",
		noop:    "PRAGMA " + schema + ".wal_checkpoint(NOOP)",
	}
}

type checkpointWorker struct {
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once

	primary, replica checkpointVolume
	errors           atomic.Uint64
	waiting          atomic.Bool
}

// ReplicaCheckpoint reports the last valid WAL samples and lifetime totals.
// Background includes a fresh WAL sample after each large completed pass.
// Tail runs/time cover only PASSIVE executed with writeMu held. Tail timeouts
// include waiting for the writer and revalidating the tail. Skipped counts
// successful rechecks that no longer qualify. Bootstrap is outside both timers.
type ReplicaCheckpoint struct {
	PrimaryPending, ReplicaPending int64
	PrimaryLog, ReplicaLog         int64
	Errors                         uint64

	PrimaryBackgroundRuns, ReplicaBackgroundRuns         uint64
	PrimaryBackgroundNanos, ReplicaBackgroundNanos       uint64
	PrimaryBackgroundTimeouts, ReplicaBackgroundTimeouts uint64
	PrimaryTailRuns, ReplicaTailRuns                     uint64
	PrimaryTailNanos, ReplicaTailNanos                   uint64
	PrimaryTailTimeouts, ReplicaTailTimeouts             uint64
	PrimaryTailSkipped, ReplicaTailSkipped               uint64
}

func (s *Store) ReplicaCheckpoint() ReplicaCheckpoint {
	if s.replica == nil || s.replica.checkpoint == nil {
		return ReplicaCheckpoint{}
	}
	c := s.replica.checkpoint
	p, r := &c.primary, &c.replica
	return ReplicaCheckpoint{
		PrimaryPending:            p.pending.Load(),
		ReplicaPending:            r.pending.Load(),
		PrimaryLog:                p.log.Load(),
		ReplicaLog:                r.log.Load(),
		Errors:                    c.errors.Load(),
		PrimaryBackgroundRuns:     p.backgroundRuns.Load(),
		ReplicaBackgroundRuns:     r.backgroundRuns.Load(),
		PrimaryBackgroundNanos:    p.backgroundNanos.Load(),
		ReplicaBackgroundNanos:    r.backgroundNanos.Load(),
		PrimaryBackgroundTimeouts: p.backgroundTimeouts.Load(),
		ReplicaBackgroundTimeouts: r.backgroundTimeouts.Load(),
		PrimaryTailRuns:           p.tailRuns.Load(),
		ReplicaTailRuns:           r.tailRuns.Load(),
		PrimaryTailNanos:          p.tailNanos.Load(),
		ReplicaTailNanos:          r.tailNanos.Load(),
		PrimaryTailTimeouts:       p.tailTimeouts.Load(),
		ReplicaTailTimeouts:       r.tailTimeouts.Load(),
		PrimaryTailSkipped:        p.tailSkipped.Load(),
		ReplicaTailSkipped:        r.tailSkipped.Load(),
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
	c := &checkpointWorker{
		cancel: cancel, done: make(chan struct{}),
		primary: newCheckpointVolume("main"),
		replica: newCheckpointVolume("recovery"),
	}
	r.checkpoint = c
	// Bootstrap can leave an entire replica in the WAL. Flush before
	// readiness so reads and the first live commits do not compete with it.
	c.sample(ctx, r.writer, c.primary.passive, &c.primary)
	c.sample(ctx, r.writer, c.replica.passive, &c.replica)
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
				// Each volume gets a fresh budget. Never carry a decision
				// to take the writer across the other volume's I/O.
				s.checkpointVolume(ctx, s.DB, &c.primary)
				s.checkpointVolume(ctx, secondary, &c.replica)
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

type walSample struct {
	busy, frames, pending int64
}

func (c *checkpointWorker) sample(ctx context.Context, db checkpointDB, query string, volume *checkpointVolume) (walSample, bool) {
	var result walSample
	var applied int64
	if err := db.QueryRowContext(ctx, query).Scan(&result.busy, &result.frames, &applied); err != nil {
		if ctx.Err() == nil {
			c.errors.Add(1)
		}
		return walSample{}, false
	}
	if result.frames < 0 || applied < 0 {
		return walSample{}, false
	}
	result.pending = max(0, result.frames-applied)
	volume.pending.Store(result.pending)
	volume.log.Store(result.frames)
	return result, true
}

func (s *Store) checkpointVolume(ctx context.Context, db checkpointDB, volume *checkpointVolume) {
	if ctx.Err() != nil || !s.replica.available() {
		return
	}
	budget, cancel := context.WithTimeout(ctx, checkpointBackgroundBudget)
	tail := s.replica.checkpoint.background(budget, db, volume)
	cancel()
	if tail && ctx.Err() == nil {
		s.checkpointTail(ctx, volume)
	}
}

// PASSIVE's log count is a snapshot taken before backfill. A continuous
// writer can outrun every pass even when that snapshot says zero pending.
// NOOP refreshes the count without copying pages. If a large tail appeared
// during I/O, try one more background pass within the same volume budget.
func (c *checkpointWorker) background(ctx context.Context, db checkpointDB, volume *checkpointVolume) bool {
	for range 2 {
		started := time.Now()
		sample, ok := c.sample(ctx, db, "PRAGMA main.wal_checkpoint(PASSIVE)", volume)
		refresh := ok && sample.busy == 0 && sample.frames >= checkpointCatchUpFrames && sample.pending == 0
		if refresh && ctx.Err() == nil {
			sample, ok = c.sample(ctx, db, "PRAGMA main.wal_checkpoint(NOOP)", volume)
		}
		volume.backgroundNanos.Add(uint64(time.Since(started)))
		volume.backgroundRuns.Add(1)
		if budgetExpired(ctx) {
			volume.backgroundTimeouts.Add(1)
			return false
		}
		if !ok || ctx.Err() != nil {
			return false
		}
		if !refresh || sample.busy != 0 || sample.pending <= checkpointTailFrames {
			return shouldCatchUp(sample.busy, sample.frames, sample.pending)
		}
	}
	return false
}

func (s *Store) checkpointTail(ctx context.Context, volume *checkpointVolume) {
	budget, cancel := context.WithTimeout(ctx, checkpointTailBudget)
	defer cancel()
	s.checkpointTailWithinBudget(budget, volume)
}

func (s *Store) checkpointTailWithinBudget(budget context.Context, volume *checkpointVolume) {
	r := s.replica
	c := r.checkpoint
	defer func() {
		if budgetExpired(budget) {
			volume.tailTimeouts.Add(1)
		}
	}()
	if !c.lockWriter(budget, &s.writeMu) {
		return
	}
	defer s.writeMu.Unlock()
	if budget.Err() != nil || !r.available() {
		return
	}
	// Writes while queued may have grown the tail, drained it or started
	// another WAL cycle. Only a fresh, small tail can run under writeMu.
	current, ok := c.sample(budget, r.writer, volume.noop, volume)
	if !ok || budget.Err() != nil {
		return
	}
	if !shouldCatchUp(current.busy, current.frames, current.pending) {
		volume.tailSkipped.Add(1)
		return
	}
	started := time.Now()
	c.sample(budget, r.writer, volume.passive, volume)
	volume.tailNanos.Add(uint64(time.Since(started)))
	volume.tailRuns.Add(1)
}

// Avoid starving catch-up behind a continuous stream of foreground writers.
// Mutex.Lock cannot be canceled. Allow at most one queued handoff, which
// releases the mutex itself if the worker times out or stops. The waiter
// never touches a database connection, even during shutdown.
func (c *checkpointWorker) lockWriter(ctx context.Context, mu *sync.Mutex) bool {
	if ctx.Err() != nil {
		return false
	}
	if mu.TryLock() {
		return true
	}
	if !c.waiting.CompareAndSwap(false, true) {
		return false
	}
	acquired := make(chan struct{})
	go func() {
		defer c.waiting.Store(false)
		mu.Lock()
		select {
		case acquired <- struct{}{}:
		case <-ctx.Done():
			mu.Unlock()
		}
	}()
	select {
	case <-acquired:
		return true
	case <-ctx.Done():
		return false
	}
}

// SQLite cannot interrupt an in-progress kernel flush. Count an overrun
// even if SQLite finishes successfully before the timer goroutine runs.
func budgetExpired(ctx context.Context) bool {
	deadline, ok := ctx.Deadline()
	return ok && ctx.Err() != context.Canceled && !time.Now().Before(deadline)
}

func shouldCatchUp(busy, frames, outstanding int64) bool {
	return busy == 0 && frames >= checkpointCatchUpFrames && outstanding > 0 && outstanding <= checkpointTailFrames
}
