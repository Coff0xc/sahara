package analytics

import (
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/siem"
)

// BenchmarkAnalyticsPipeline measures only offline plan/import/status/query.
// Build the fixture separately and bound each page, even for million-row runs.
// Always request one explicit operation to avoid implicit benchmark scaling.
func BenchmarkAnalyticsPipeline(b *testing.B) {
	benchtime := flag.Lookup("test.benchtime")
	if b.N != 1 || benchtime == nil || benchtime.Value.String() != "1x" {
		b.Skip("use -benchtime=1x")
	}
	b.StopTimer()
	total := int64(1000)
	if raw := os.Getenv("SAHARA_ANALYTICS_BENCH_EVENTS"); raw != "" {
		count, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || count < 1000 || count > 2_000_000 {
			b.Fatal("choose 1000..2000000 synthetic events")
		}
		total = count
	}
	f := newFixture(b)
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	var sourceMonths [3]int64
	for after := int64(0); after < total; {
		end := min(total, after+500)
		values := make([]siem.Event, 0, end-after)
		for i := after; i < end; i++ {
			// Uniform per-record spacing over a leap-year quarter. The
			// fixture fixes its protocol mix and never advances wall time.
			occurred := start + i*(91*86400)/total
			sourceMonths[int(time.Unix(occurred, 0).UTC().Month())-1]++
			event := row(i+1, i+1, occurred, protocols[i%int64(len(protocols))])
			values = append(values, event)
		}
		f.append(streamA, after, end, total, nil, values...)
		after = end
	}
	b.ResetTimer()
	b.StartTimer()
	var planned, ingested time.Duration
	var sourceBytes, pages, batches int64
	for added := int64(0); added < total; {
		t := time.Now()
		c := f.approve()
		planned += time.Since(t)
		t = time.Now()
		result, err := Ingest(b.Context(), c)
		ok(b, err)
		ingested += time.Since(t)
		if result.Stored <= 0 || result.Stored != result.Events || result.Applied != result.Through-result.From+1 || result.Replayed != 0 ||
			result.Duplicates != 0 || result.Missing != 0 || result.Late != 0 {
			b.Fatal("ingest did not advance")
		}
		added += result.Stored
		sourceBytes += result.Bytes
		pages += result.Applied
		batches++
	}
	t := time.Now()
	s, err := Status(b.Context(), f.store)
	ok(b, err)
	verified := time.Since(t)
	if s.Retained != total || s.Events != total || s.Pages != f.page || pages != f.page || len(s.Months) != len(sourceMonths) {
		b.Fatal("reconciliation failed")
	}
	for i, expected := range sourceMonths {
		if s.Months[i].Month != 202401+i || s.Months[i].Events != expected {
			b.Fatal("monthly reconciliation disagrees with synthetic source")
		}
	}
	query := func(from, to string, n int, expected int64) float64 {
		begin := time.Now()
		const repeat = 5
		for range repeat {
			result, err := Query(b.Context(), Filter{Store: f.store, From: from, To: to, Bucket: "day"})
			ok(b, err)
			if result.Observed == nil || result.Observed.Records != expected || result.Partitions != n {
				b.Fatal("query mismatch")
			}
		}
		return time.Since(begin).Seconds() * 1000 / repeat
	}
	quarter := query("2024-01-01", "2024-04-01", 3, total)
	month := query("2024-02-01", "2024-03-01", 1, sourceMonths[1])
	b.StopTimer()
	stat, err := os.Stat(filepath.Join(f.store, storeName))
	ok(b, err)
	var rows int64
	for _, m := range s.Months {
		rows += m.Rows
	}
	b.ReportMetric(float64(total), "records")
	b.ReportMetric(float64(pages), "pages")
	b.ReportMetric(float64(batches), "batches")
	b.ReportMetric(float64(rows), "aggregate_rows")
	b.ReportMetric(float64(sourceBytes), "ndjson_B")
	b.ReportMetric(float64(stat.Size()), "store_B")
	b.ReportMetric(planned.Seconds()*1000, "plan_ms")
	b.ReportMetric(ingested.Seconds()*1000, "ingest_ms")
	b.ReportMetric(float64(total)/ingested.Seconds(), "offline_records/s")
	b.ReportMetric(verified.Seconds()*1000, "status_ms")
	b.ReportMetric(quarter, "quarter_mean_ms")
	b.ReportMetric(month, "month_mean_ms")
}
