package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"runtime"
	"runtime/metrics"
	"sync"
	"testing"
	"time"
)

// Available on Windows; other platforms still report sampled Go heap bytes.
var workflowPeakWorkingSet func() (uint64, error)

type timelineLoad struct {
	*lab
	ctx   context.Context
	clock func() time.Duration
}

func newTimelineLoad(b *testing.B) (*timelineLoad, error) {
	b.Helper()
	ctx := b.Context()
	h, err := openLab(ctx, b.TempDir(), 20000, nil)
	if err != nil {
		return nil, err
	}
	b.Cleanup(h.close)
	if err = seed(ctx, h, 10000, time.Now().Unix()); err != nil {
		return nil, err
	}
	if err = h.center.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE sessions SET transport='http';
   UPDATE events SET target='job_open',signals='["job_offered"]';
   INSERT INTO event_risk SELECT id,'{"level":"low"}' FROM events WHERE id<='fixture-event-000040'`)
		return err
	}); err != nil {
		return nil, err
	}
	value := &timelineLoad{h, ctx, workflowBenchClock(b)}
	runtime.GC()
	first, err := value.page(0, "low")
	if err != nil {
		return nil, err
	}
	if _, err = value.page(1, "low"); err != nil {
		return nil, err
	}
	b.Logf("first_read_us=%d sessions=10000 tasks=10000 risk_rows=40", first.Microseconds())
	return value, nil
}

// Alternate pages. In changing mode the selected row's risk comes from a
// different committed generation on every sample, including the second page.
func (l *timelineLoad) page(n int, level string) (time.Duration, error) {
	offset := n % 2 * 20
	start := l.clock()
	status, _, raw, err := l.request(l.ctx, fmt.Sprintf("/api/v1/workflow-timeline?offset=%d", offset), nil)
	elapsed := l.clock() - start
	if err != nil {
		return 0, err
	}
	var result struct {
		Items []struct {
			Session string `json:"session_id"`
			Risk    string `json:"risk_level"`
		} `json:"items"`
		More bool `json:"has_more"`
	}
	if status != 200 || json.Unmarshal(raw, &result) != nil || len(result.Items) != 20 || !result.More {
		return 0, fmt.Errorf("bad page n=%d status=%d", n, status)
	}
	for j, r := range result.Items {
		if r.Session != fmt.Sprintf("fixture-%06d", offset+1+j) {
			return 0, fmt.Errorf("unexpected item n=%d index=%d", n, j)
		}
	}
	if got := result.Items[n/2%20].Risk; got != level {
		return 0, fmt.Errorf("stale generation n=%d got=%s want=%s", n, got, level)
	}
	return elapsed, nil
}

func (l *timelineLoad) change(n int, external bool) (string, error) {
	level := "high"
	if n/40%2 == 1 {
		level = "low"
	}
	id := fmt.Sprintf("fixture-event-%06d", n%2*20+n/2%20+1)
	const mutation = "UPDATE event_risk SET decision=? WHERE event_id=?"
	payload := `{"level":"` + level + `"}`
	var result sql.Result
	var err error
	if external {
		result, err = l.center.Store.DB.ExecContext(l.ctx, mutation, payload, id)
	} else {
		err = l.center.Store.Write(l.ctx, func(tx *sql.Tx) error {
			var queryErr error
			result, queryErr = tx.ExecContext(l.ctx, mutation, payload, id)
			return queryErr
		})
	}
	if err != nil {
		return "", err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return "", fmt.Errorf("expected one changed task n=%d", n)
	}
	return level, nil
}

// The process high water includes test startup and fixture setup. The Go heap
// peak is a sampled lower bound over the measured workload, not cumulative B/op.
type timelineMemory struct {
	samples [1]metrics.Sample
	peak    uint64
}

func (m *timelineMemory) sample() {
	m.samples[0].Name = "/memory/classes/heap/objects:bytes"
	metrics.Read(m.samples[:])
	m.peak = max(m.peak, m.samples[0].Value.Uint64())
}
func (m *timelineMemory) report(b *testing.B) {
	b.ReportMetric(float64(m.peak), "sample-heap-max-B")
	if workflowPeakWorkingSet != nil {
		n, err := workflowPeakWorkingSet()
		if err != nil || n == 0 {
			b.Fatal("peak working set unavailable", err)
		}
		b.ReportMetric(float64(n), "process-peak-B")
	}
}

func BenchmarkWorkflowPageGeneration(b *testing.B) {
	for _, mode := range []string{"tracked", "external"} {
		b.Run(mode, func(b *testing.B) {
			l, err := newTimelineLoad(b)
			if err != nil {
				b.Fatal(err)
			}
			var memory timelineMemory
			memory.sample()
			b.ResetTimer()
			for range b.N {
				samples := make([]time.Duration, 0, 100)
				for i := range 100 {
					level, err := l.change(i, mode == "external")
					if err != nil {
						b.Fatal(err)
					}
					elapsed, err := l.page(i, level)
					if err != nil {
						b.Fatal(err)
					}
					samples = append(samples, elapsed)
					memory.sample()
				}
				b.StopTimer()
				reportWorkflowSamples(b, "changed", samples)
				memory.report(b)
				b.StartTimer()
			}
		})
	}
}

// Run each mode in a fresh process with -benchtime=1x. The producer uses
// absolute deadlines, independent of earlier responses. The steady mode
// measures ordinary admission. Changing adds ten marked updates per second.
func BenchmarkWorkflowPageFixed(b *testing.B) {
	for _, mode := range []string{"steady", "changing"} {
		b.Run(mode, func(b *testing.B) {
			l, err := newTimelineLoad(b)
			if err != nil {
				b.Fatal(err)
			}
			for i := range 10 {
				if err := l.record(l.ctx, i+1, 200); err != nil {
					b.Fatal(err)
				}
			}
			const requests = 1000
			const interval = 10 * time.Millisecond
			const every = 10
			var memory timelineMemory
			b.ResetTimer()
			for iteration := range b.N {
				var wg sync.WaitGroup
				ack := make([]time.Duration, requests)
				late := make([]time.Duration, requests)
				total := make([]time.Duration, requests)
				reads := make([]time.Duration, requests/every)
				failures := make(chan error, requests+len(reads))
				memory.sample()
				before := l.center.Store.WriteWait()
				start := l.clock()
				for i := range requests {
					due := start + time.Duration(i)*interval
					if wait := due - l.clock(); wait > 0 {
						time.Sleep(wait)
					}
					wg.Go(func() {
						actual := l.clock()
						err := l.record(l.ctx, 100+iteration*requests+i, 200)
						finish := l.clock()
						ack[i], late[i], total[i] = finish-actual, actual-due, finish-due
						if err != nil {
							failures <- err
						}
					})
					if i%every == 0 {
						memory.sample()
						wg.Go(func() {
							index := i / every
							level := "low"
							if mode == "changing" {
								var err error
								level, err = l.change(index, false)
								if err != nil {
									failures <- err
									return
								}
							}
							elapsed, err := l.page(index, level)
							if err != nil {
								failures <- err
								return
							}
							reads[index] = elapsed
						})
					}
				}
				wg.Wait()
				duration := l.clock() - start
				b.StopTimer()
				after := l.center.Store.WriteWait()
				close(failures)
				if len(failures) > 0 {
					b.Fatalf("errors=%d first=%v", len(failures), <-failures)
				}
				memory.sample()
				var count int
				if err := l.center.Store.DB.QueryRow("SELECT count(*) FROM events").Scan(&count); err != nil || count != 10010+(iteration+1)*requests {
					b.Fatal("acknowledged writes missing", count, err)
				}
				maxLate := time.Duration(0)
				for _, n := range late {
					maxLate = max(maxLate, n)
				}
				b.Logf("target_writes_per_s=100 target_reads_per_s=10 acknowledged=%d validated_pages=%d events=%d actual_writes_per_s=%.3f max_dispatch_delay_us=%d", len(ack), len(reads), count, float64(requests)/duration.Seconds(), maxLate.Microseconds())
				// Cumulative Store timings cover transactions, including changes.
				// A transaction can contain several observations. Report the raw
				// deltas to avoid attributing a transaction's cost to one write.
				b.Logf("store_starts=%d store_commits=%d ingress_items=%d ingress_batches=%d mutex_ns=%d begin_ns=%d apply_ns=%d manifest_ns=%d commit_ns=%d",
					after.Starts-before.Starts, after.Commits-before.Commits,
					after.Items-before.Items, after.Batches-before.Batches,
					after.MutexNanos-before.MutexNanos, after.BeginNanos-before.BeginNanos,
					after.ApplyNanos-before.ApplyNanos, after.ManifestNanos-before.ManifestNanos,
					after.CommitNanos-before.CommitNanos)
				reportWorkflowSamples(b, "ack", ack)
				reportWorkflowSamples(b, "scheduled", total)
				reportWorkflowSamples(b, "read", reads)
				memory.report(b)
				b.StartTimer()
			}
		})
	}
}
