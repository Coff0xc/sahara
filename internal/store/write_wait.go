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
	canceledQueued, ingestRefused                   atomic.Uint64
	writeCanceled, writeRefused                     atomic.Uint64
	ingestWait, mutexWait, beginWait                latencyHistogram
	apply, manifest, commit                         latencyHistogram
}

var writeLatencyBounds = [...]time.Duration{
	100 * time.Microsecond, 250 * time.Microsecond, 500 * time.Microsecond,
	time.Millisecond, 2 * time.Millisecond, 5 * time.Millisecond,
	10 * time.Millisecond, 25 * time.Millisecond, 50 * time.Millisecond,
	100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond,
	time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second,
}

// Store samples in disjoint buckets so a recording updates one atomic
// counter. Scrapes convert them to cumulative buckets without taking the
// writer lock or retaining individual observations.
type latencyHistogram struct {
	buckets [len(writeLatencyBounds) + 1]atomic.Uint64
}

func (h *latencyHistogram) observe(elapsed time.Duration) {
	for i, upper := range writeLatencyBounds {
		if elapsed <= upper {
			h.buckets[i].Add(1)
			return
		}
	}
	h.buckets[len(writeLatencyBounds)].Add(1)
}

type WriteLatencyBucket struct {
	UpperBound time.Duration
	Count      uint64
}

type WriteLatency struct {
	Stage       string
	Buckets     []WriteLatencyBucket
	Count       uint64
	Nanoseconds uint64
}

func (h *latencyHistogram) snapshot(stage string, nanos uint64) WriteLatency {
	result := WriteLatency{Stage: stage, Nanoseconds: nanos, Buckets: make([]WriteLatencyBucket, len(writeLatencyBounds))}
	for i, upper := range writeLatencyBounds {
		result.Count += h.buckets[i].Load()
		result.Buckets[i] = WriteLatencyBucket{UpperBound: upper, Count: result.Count}
	}
	result.Count += h.buckets[len(writeLatencyBounds)].Load()
	return result
}

// WriteLatencies reports process-lifetime distributions. The queue samples
// are per dispatched request, while the other stages are per attempted
// write stage and can overlap. Like WriteWait, live scrapes sample atomic
// counters independently of concurrent writes.
func (s *Store) WriteLatencies() []WriteLatency {
	w := &s.writeStats
	return []WriteLatency{
		w.ingestWait.snapshot("ingest_wait", w.waitNanos.Load()),
		w.mutexWait.snapshot("write_mutex", s.lockWaitNanos.Load()),
		w.beginWait.snapshot("write_begin", s.beginWaitNanos.Load()),
		w.apply.snapshot("write_apply", w.applyNanos.Load()),
		w.manifest.snapshot("write_manifest", w.manifestNanos.Load()),
		w.commit.snapshot("write_commit", w.commitNanos.Load()),
	}
}

// Count completed attempts, including failures. A commit is not an acknowledgement.
// In paired mode it covers SQLite synchronizing both WALs, not only replica I/O.
func (s *Store) commitTimed(tx *sql.Tx) error {
	started := time.Now()
	err := tx.Commit()
	elapsed := time.Since(started)
	s.writeStats.commitNanos.Add(uint64(elapsed))
	s.writeStats.commit.observe(elapsed)
	s.writeStats.commits.Add(1)
	return err
}

// WriteWait reports accumulated nanoseconds spent in the writer mutex and in
// acquiring a database connection and starting the SQLite write transaction.
// WaitNanos sums arrival-to-dispatch times per request. It overlaps the
// leader's mutex wait. Never add it to MutexNanos as disjoint work.
type WriteWait struct {
	MaxGroup                                          uint64
	IngressInit, IngressFlush                         uint64
	Starts, MutexNanos, BeginNanos                    uint64
	ApplyNanos, ManifestNanos, CommitNanos, Commits   uint64
	Batches, Items, WaitNanos, FullBatches            uint64
	CanceledQueued                                    uint64
	IngestPending, IngestPendingLimit, IngestInFlight uint64
	IngestOldestWaitNanos, IngestQueueRefusals        uint64
	WritePending, WriteOrdinaryPending                uint64
	WriteOrdinaryPendingLimit, WriteOldestWaitNanos   uint64
	WriteCanceledBeforeAcquire, WriteQueueRefusals    uint64
}

func (value *Store) WriteWait() WriteWait {
	stats := &value.writeStats
	q := &value.ingest
	q.mu.Lock()
	pending := uint64(len(q.pending))
	inFlight := uint64(q.dispatched)
	var oldest uint64
	if pending > 0 {
		earliest := q.pending[0].enqueued
		for _, req := range q.pending[1:] {
			if req.enqueued.Before(earliest) {
				earliest = req.enqueued
			}
		}
		oldest = uint64(time.Since(earliest))
	}
	q.mu.Unlock()
	writePending, ordinary, writeOldest := value.writeMu.pending()
	return WriteWait{
		MaxGroup:    stats.maxGroup.Load(),
		IngressInit: stats.ingressInit.Load(), IngressFlush: stats.ingressFlush.Load(),
		ApplyNanos: stats.applyNanos.Load(), ManifestNanos: stats.manifestNanos.Load(),
		CommitNanos: stats.commitNanos.Load(), Commits: stats.commits.Load(),
		Batches: stats.batches.Load(), Items: stats.items.Load(), WaitNanos: stats.waitNanos.Load(), FullBatches: stats.fullBatches.Load(),
		CanceledQueued: stats.canceledQueued.Load(),
		IngestPending:  pending, IngestPendingLimit: maxIngestPending, IngestInFlight: inFlight,
		IngestOldestWaitNanos: oldest, IngestQueueRefusals: stats.ingestRefused.Load(),
		WritePending: writePending, WriteOrdinaryPending: ordinary,
		WriteOrdinaryPendingLimit: maxWritePending, WriteOldestWaitNanos: uint64(writeOldest),
		WriteCanceledBeforeAcquire: stats.writeCanceled.Load(), WriteQueueRefusals: stats.writeRefused.Load(),
		Starts: value.writeStarts.Load(), MutexNanos: value.lockWaitNanos.Load(),
		BeginNanos: value.beginWaitNanos.Load(),
	}
}
