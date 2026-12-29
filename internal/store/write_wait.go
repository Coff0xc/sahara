package store

import (
	"database/sql"
	"sync/atomic"
	"time"
)

type writeStats struct {
	maxGroup                                        atomic.Uint64
	ingressInit, ingressFlush                       atomic.Uint64
	applyNanos, manifestNanos, commitNanos, commits atomic.Uint64
	batches, items, waitNanos, fullBatches          atomic.Uint64
}

// Count completed attempts, including failures. A commit is not an acknowledgement.
// In paired mode it covers SQLite synchronizing both WALs, not only replica I/O.
func (s *Store) commitTimed(tx *sql.Tx) error {
	started := time.Now()
	err := tx.Commit()
	s.writeStats.commitNanos.Add(uint64(time.Since(started)))
	s.writeStats.commits.Add(1)
	return err
}

// WriteWait reports accumulated nanoseconds spent in the writer mutex and in
// acquiring a database connection and starting the SQLite write transaction.
// WaitNanos sums arrival-to-dispatch times per request. It overlaps the
// leader's mutex wait. Never add it to MutexNanos as disjoint work.
type WriteWait struct {
	MaxGroup                                        uint64
	IngressInit, IngressFlush                       uint64
	Starts, MutexNanos, BeginNanos                  uint64
	ApplyNanos, ManifestNanos, CommitNanos, Commits uint64
	Batches, Items, WaitNanos, FullBatches          uint64
}

func (value *Store) WriteWait() WriteWait {
	stats := &value.writeStats
	return WriteWait{
		MaxGroup:    stats.maxGroup.Load(),
		IngressInit: stats.ingressInit.Load(), IngressFlush: stats.ingressFlush.Load(),
		ApplyNanos: stats.applyNanos.Load(), ManifestNanos: stats.manifestNanos.Load(),
		CommitNanos: stats.commitNanos.Load(), Commits: stats.commits.Load(),
		Batches: stats.batches.Load(), Items: stats.items.Load(), WaitNanos: stats.waitNanos.Load(), FullBatches: stats.fullBatches.Load(),
		Starts: value.writeStarts.Load(), MutexNanos: value.lockWaitNanos.Load(),
		BeginNanos: value.beginWaitNanos.Load(),
	}
}
