package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"
)

// Run with -benchtime=1x. Each iteration already includes 100 alternating
// page misses and 100 repeated hits, plus a separate cold build. The HTTP
// round trip includes authorization, loopback I/O and response serialization.
func BenchmarkWorkflowPages(b *testing.B) {
	for _, size := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprintf("tasks-%d", size), func(b *testing.B) {
			ctx := b.Context()
			h, err := openLab(ctx, b.TempDir(), 20000, nil)
			if err != nil {
				b.Fatal(err)
			}
			defer h.close()
			if err := seed(ctx, h, 10000, time.Now().Unix()); err != nil {
				b.Fatal(err)
			}
			err = h.center.Store.Write(ctx, func(tx *sql.Tx) error {
				if _, err := tx.ExecContext(ctx, "UPDATE sessions SET transport='http'"); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `UPDATE events SET
 target=CASE WHEN id<=?1 THEN 'job_open' ELSE 'root' END,
 signals=CASE WHEN id<=?1 THEN '["job_offered"]' ELSE '[]' END`, fmt.Sprintf("fixture-event-%06d", size))
				return err
			})
			if err != nil {
				b.Fatal(err)
			}
			var sessions, tasks int
			if err = h.center.Store.DB.QueryRow("SELECT (SELECT count(*) FROM sessions), count(*) FROM events WHERE target='job_open'").Scan(&sessions, &tasks); err != nil || sessions != 10000 || tasks != size {
				b.Fatal(sessions, tasks, err)
			}
			clock := workflowBenchClock(b)
			read := func(offset int) (time.Duration, error) {
				url := fmt.Sprintf("/api/v1/workflow-timeline?offset=%d", offset)
				start := clock()
				status, _, raw, err := h.request(ctx, url, nil)
				elapsed := clock() - start
				if err != nil {
					return 0, err
				}
				var page struct {
					Items []struct {
						Session string `json:"session_id"`
					} `json:"items"`
					More bool `json:"has_more"`
				}
				if status != 200 || json.Unmarshal(raw, &page) != nil || len(page.Items) != 20 || !page.More {
					return 0, fmt.Errorf("unexpected list page %d status=%d", offset, status)
				}
				for i, item := range page.Items {
					if item.Session != fmt.Sprintf("fixture-%06d", offset+i+1) {
						return 0, fmt.Errorf("unexpected row %d at offset %d", i, offset)
					}
				}
				return elapsed, nil
			}
			sample := func(offset int) time.Duration {
				elapsed, err := read(offset)
				if err != nil {
					b.Fatal(err)
				}
				return elapsed
			}
			cold := sample(0)
			sample(20)
			b.ResetTimer()
			for range b.N {
				miss, hit := []time.Duration{}, []time.Duration{}
				for i := range 100 {
					miss = append(miss, sample(i%2*20))
				}
				for range 100 {
					hit = append(hit, sample(20))
				}
				b.StopTimer()
				reportWorkflowSamples(b, "alternating", miss)
				reportWorkflowSamples(b, "repeat", hit)
				b.ReportMetric(float64(cold.Microseconds()), "first-us")
				b.Logf("sessions=%d tasks=%d first_http_us=%d", sessions, tasks, cold.Microseconds())
				b.StartTimer()
			}
		})
	}
}

func reportWorkflowSamples(b *testing.B, label string, values []time.Duration) {
	b.Helper()
	if len(values) < 100 {
		b.Fatal("not enough samples")
	}
	us := make([]int64, len(values))
	for i, v := range values {
		if v <= 0 {
			b.Fatal("nonpositive timing sample")
		}
		us[i] = v.Microseconds()
	}
	b.Logf("%s_http_us_in_order=%v", label, us)
	slices.Sort(values)
	b.ReportMetric(float64(values[len(values)/2-1]+values[len(values)/2])/2000, label+"-median-us")
	b.ReportMetric(float64(values[(95*len(values)+99)/100-1].Microseconds()), label+"-p95-us")
}

// Compare the same workload against the old handler with go test -overlay.
// Pair an ordinary ingress acknowledgement with each alternating list read.
// This is a closed-loop desktop test, not a fixed-rate production soak.
func BenchmarkWorkflowPageWrites(b *testing.B) {
	ctx := b.Context()
	h, err := openLab(ctx, b.TempDir(), 20000, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer h.close()
	if err = seed(ctx, h, 10000, time.Now().Unix()); err != nil {
		b.Fatal(err)
	}
	if err = h.center.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE sessions SET transport='http'; UPDATE events SET target='job_open',signals='["job_offered"]'`)
		return err
	}); err != nil {
		b.Fatal(err)
	}
	for i := range 6 {
		if _, err := timedRead(ctx, h, fmt.Sprintf("/api/v1/workflow-timeline?offset=%d", i%2*20)); err != nil {
			b.Fatal(err)
		}
		if err := h.record(ctx, i+1, 200); err != nil {
			b.Fatal(err)
		}
	}
	clock := workflowBenchClock(b)
	index := 10
	b.ResetTimer()
	for range b.N {
		samples := make([]time.Duration, 0, 100)
		for i := range 100 {
			index++
			gate := make(chan struct{})
			reader := make(chan error, 1)
			go func(ctx context.Context) {
				<-gate
				_, err := timedRead(ctx, h, fmt.Sprintf("/api/v1/workflow-timeline?offset=%d", i%2*20))
				reader <- err
			}(ctx)
			close(gate)
			start := clock()
			err := h.record(ctx, index, 200)
			samples = append(samples, clock()-start)
			if readErr := <-reader; readErr != nil {
				b.Fatal(readErr)
			}
			if err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
		reportWorkflowSamples(b, "ack", samples)
		b.StartTimer()
	}
}
