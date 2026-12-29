package control

import (
	"runtime/metrics"
	"strconv"

	"github.com/Coff0xc/sahara/internal/store"
)

// Export raw lifetime counters. This lets operators calculate deltas using
// their own scrape interval without resetting a counter on concurrent reads.
func appendWriteMetrics(lines []string, w store.WriteWait, wal store.ReplicaCheckpoint) []string {
	add := func(suffix string, n uint64) {
		key := "sahara_control_" + suffix + "_total"
		lines = append(lines, "# TYPE "+key+" counter", key+" "+strconv.FormatUint(n, 10))
	}
	add("ingest_items", w.Items)
	add("ingest_groups", w.Batches)
	add("ingest_full_groups", w.FullBatches)
	add("ingest_wait_nanoseconds", w.WaitNanos)
	add("write_starts", w.Starts)
	add("ingress_ledger_init_starts", w.IngressInit)
	add("ingress_flush_starts", w.IngressFlush)
	add("write_mutex_nanoseconds", w.MutexNanos)
	add("write_begin_nanoseconds", w.BeginNanos)
	add("write_apply_nanoseconds", w.ApplyNanos)
	add("write_manifest_nanoseconds", w.ManifestNanos)
	add("write_commit_attempts", w.Commits)
	add("write_commit_nanoseconds", w.CommitNanos)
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
