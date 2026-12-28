package analytics

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/engine"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/persona"
	"github.com/Coff0xc/sahara/internal/privatefile"
	ledger "github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func newTelemetryLedger(t testing.TB, path string) *engine.Engine {
	t.Helper()
	if err := privatefile.Mkdir(filepath.Dir(path)); err != nil && !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	db, err := ledger.Open(t.Context(), path, strings.Repeat("a", 48))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &engine.Engine{Store: db, MaxEvents: 10000, Persona: persona.FromSeed(strings.Repeat("b", 64), 2222, 8080)}
}

func telemetryObservation(n int) model.Observation {
	return model.Observation{EventID: uuid.New(), SensorID: "test-01-http", SessionKey: fmt.Sprintf("%064x", n),
		PeerRef: strings.Repeat("e", 24), Transport: "http", Target: "root", Method: "GET", Respond: true}
}

func TestTelemetryRestartAndReceiptWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "control.db")
	e := newTelemetryLedger(t, path)
	first, second := telemetryObservation(1), telemetryObservation(2)
	for i, item := range []model.Observation{first, second} {
		if _, err := e.Interact(t.Context(), item, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Store.DB.Exec("UPDATE events SET created=? WHERE id=?", 100+i, item.EventID.String()); err != nil {
			t.Fatal(err)
		}
	}
	w := Window{From: time.Unix(100, 0), Until: time.Unix(101, 0), Timezone: "UTC", Bucket: "hour"}
	before, err := Telemetry(t.Context(), e.Store, w)
	if err != nil || before.Totals.Records != 1 || before.Retained != 2 {
		t.Fatal(before.SiteSummary, err)
	}
	if err := e.Store.Close(); err != nil {
		t.Fatal(err)
	}
	e = newTelemetryLedger(t, path)
	if _, _, duplicate, err := e.InteractDelivery(t.Context(), first, "", false); err != nil || !duplicate {
		t.Fatal(duplicate, err)
	}
	after, err := Telemetry(t.Context(), e.Store, w)
	if err != nil || after.StreamHealth != before.StreamHealth || after.Totals != before.Totals {
		t.Fatal(after.SiteSummary, err)
	}
	page, err := e.Store.SearchEvents(t.Context(), ledger.EventSearch{From: &w.From, Until: &w.Until})
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != first.EventID.String() || page.HighWater != after.High {
		t.Fatal(page.Items, err)
	}
}

// Measure local single-writer commits separately from five warm range reads.
// Database size uses logical pages, excluding WAL and filesystem overhead.
func BenchmarkTelemetryLedger(b *testing.B) {
	if b.N != 1 || flag.Lookup("test.benchtime").Value.String() != "1x" {
		b.Skip("use -benchtime=1x")
	}
	b.StopTimer()
	const count = 1000
	e := newTelemetryLedger(b, filepath.Join(b.TempDir(), "state", "control.db"))
	dbSize := func() int64 {
		var size int64
		if err := e.Store.DB.QueryRow("SELECT page_count*page_size FROM pragma_page_count,pragma_page_size").Scan(&size); err != nil {
			b.Fatal(err)
		}
		return size
	}
	initial := dbSize()
	from := time.Now().UTC().Add(-time.Hour)
	begin := time.Now()
	for i := range count {
		if _, err := e.Interact(b.Context(), telemetryObservation(i), ""); err != nil {
			b.Fatal(err)
		}
	}
	writes := time.Since(begin)
	growth := dbSize() - initial
	w := Window{From: from, Until: time.Now().UTC().Add(time.Second), Timezone: "UTC", Bucket: "hour"}
	b.ResetTimer()
	b.StartTimer()
	for range 5 {
		r, err := Telemetry(b.Context(), e.Store, w)
		if err != nil || r.Totals.Records != count || r.Retained != count || r.Missing != 0 {
			b.Fatal(r.SiteSummary, err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(writes.Microseconds())/count, "us/write")
	b.ReportMetric(float64(b.Elapsed().Microseconds())/5000, "ms/query")
	b.ReportMetric(float64(growth)/count, "db-bytes/record")
}
