package control

import (
	"database/sql"
	"runtime/metrics"
	"strconv"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
)

// Export raw lifetime counters. This lets operators calculate deltas using
// their own scrape interval without resetting a counter on concurrent reads.
func appendWriteMetrics(lines []string, w store.WriteWait, latencies []store.WriteLatency, wal store.ReplicaCheckpoint, pool sql.DBStats) []string {
	add := func(suffix string, n uint64) {
		key := "sahara_control_" + suffix + "_total"
		lines = append(lines, "# TYPE "+key+" counter", key+" "+strconv.FormatUint(n, 10))
	}
	add("ingest_items", w.Items)
	add("ingest_groups", w.Batches)
	add("ingest_full_groups", w.FullBatches)
	add("ingest_wait_nanoseconds", w.WaitNanos)
	add("ingest_canceled_queued", w.CanceledQueued)
	add("ingest_queue_refusals", w.IngestQueueRefusals)
	add("write_canceled_before_acquire", w.WriteCanceledBeforeAcquire)
	add("write_queue_refusals", w.WriteQueueRefusals)
	for _, gauge := range []struct {
		name  string
		value string
	}{
		{"ingest_pending", strconv.FormatUint(w.IngestPending, 10)},
		{"ingest_pending_limit", strconv.FormatUint(w.IngestPendingLimit, 10)},
		{"ingest_in_flight", strconv.FormatUint(w.IngestInFlight, 10)},
		{"ingest_oldest_pending_seconds", strconv.FormatFloat(float64(w.IngestOldestWaitNanos)/float64(time.Second), 'f', -1, 64)},
		{"write_pending", strconv.FormatUint(w.WritePending, 10)},
		{"write_ordinary_pending", strconv.FormatUint(w.WriteOrdinaryPending, 10)},
		{"write_ordinary_pending_limit", strconv.FormatUint(w.WriteOrdinaryPendingLimit, 10)},
		{"write_oldest_pending_seconds", strconv.FormatFloat(float64(w.WriteOldestWaitNanos)/float64(time.Second), 'f', -1, 64)},
	} {
		key := "sahara_control_" + gauge.name
		lines = append(lines, "# TYPE "+key+" gauge", key+" "+gauge.value)
	}
	add("write_starts", w.Starts)
	add("ingress_ledger_init_starts", w.IngressInit)
	add("ingress_flush_starts", w.IngressFlush)
	add("write_mutex_nanoseconds", w.MutexNanos)
	add("write_begin_nanoseconds", w.BeginNanos)
	add("write_apply_nanoseconds", w.ApplyNanos)
	add("write_manifest_nanoseconds", w.ManifestNanos)
	add("write_commit_attempts", w.Commits)
	add("write_commit_nanoseconds", w.CommitNanos)
	for _, latency := range latencies {
		key := "sahara_control_" + latency.Stage + "_seconds"
		lines = append(lines, "# TYPE "+key+" histogram")
		for _, bucket := range latency.Buckets {
			upper := strconv.FormatFloat(bucket.UpperBound.Seconds(), 'f', -1, 64)
			lines = append(lines, key+`_bucket{le="`+upper+`"} `+strconv.FormatUint(bucket.Count, 10))
		}
		count := strconv.FormatUint(latency.Count, 10)
		sum := strconv.FormatFloat(float64(latency.Nanoseconds)/float64(time.Second), 'f', -1, 64)
		lines = append(lines, key+`_bucket{le="+Inf"} `+count, key+"_sum "+sum, key+"_count "+count)
	}
	// The pool includes the pinned replica writer when configured. These
	// readings require no database queries and distinguish waiting for a
	// connection from waiting for SQLite's write transaction.
	for _, gauge := range []struct {
		name  string
		value int
	}{
		{"max", pool.MaxOpenConnections},
		{"open", pool.OpenConnections},
		{"in_use", pool.InUse},
		{"idle", pool.Idle},
	} {
		key := "sahara_control_db_pool_connections_" + gauge.name
		lines = append(lines, "# TYPE "+key+" gauge", key+" "+strconv.Itoa(gauge.value))
	}
	add("db_pool_waits", uint64(pool.WaitCount))
	add("db_pool_wait_nanoseconds", uint64(pool.WaitDuration))
	volumes := func(metric string, primary, replica uint64) {
		add("checkpoint_primary_"+metric, primary)
		add("checkpoint_replica_"+metric, replica)
	}
	volumes("background_runs", wal.PrimaryBackgroundRuns, wal.ReplicaBackgroundRuns)
	volumes("background_nanoseconds", wal.PrimaryBackgroundNanos, wal.ReplicaBackgroundNanos)
	volumes("background_timeouts", wal.PrimaryBackgroundTimeouts, wal.ReplicaBackgroundTimeouts)
	volumes("tail_runs", wal.PrimaryTailRuns, wal.ReplicaTailRuns)
	volumes("tail_nanoseconds", wal.PrimaryTailNanos, wal.ReplicaTailNanos)
	volumes("tail_timeouts", wal.PrimaryTailTimeouts, wal.ReplicaTailTimeouts)
	volumes("tail_skipped", wal.PrimaryTailSkipped, wal.ReplicaTailSkipped)
	samples := []metrics.Sample{{Name: "/sched/latencies:seconds"}, {Name: "/gc/cycles/total:gc-cycles"}}
	metrics.Read(samples)
	if samples[0].Value.Kind() == metrics.KindFloat64Histogram {
		h := samples[0].Value.Float64Histogram()
		// These are runtime samples, not the number of incoming requests.
		var all, slow uint64
		for i, n := range h.Counts {
			all += n
			if h.Buckets[i] >= 0.010 {
				slow += n
			}
		}
		add("scheduler_samples", all)
		add("scheduler_slow_samples", slow)
	}
	if samples[1].Value.Kind() == metrics.KindUint64 {
		add("gc_cycles", samples[1].Value.Uint64())
	}
	return lines
}
