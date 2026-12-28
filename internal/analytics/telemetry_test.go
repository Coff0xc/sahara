package analytics

import (
	"path/filepath"
	"testing"
	"time"
)

func TestTelemetryPruningBeforeStreamMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "control.db")
	e := newTelemetryLedger(t, path)
	ctx := t.Context()
	// Match the pre-offset layout in the SIEM cursor migration fixture.
	if _, err := e.Store.DB.ExecContext(ctx, `DROP TRIGGER siem_add_event; DROP TRIGGER siem_delete_event;
 DROP TRIGGER siem_add_close; DROP TRIGGER siem_delete_close; DROP TABLE siem_offsets;
 DROP TABLE siem_stream; PRAGMA user_version=16`); err != nil {
		t.Fatal(err)
	}
	first := telemetryObservation(1)
	if _, err := e.Interact(ctx, first, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Interact(ctx, telemetryObservation(2), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store.DB.ExecContext(ctx, "UPDATE events SET created=1 WHERE id=?", first.EventID.String()); err != nil {
		t.Fatal(err)
	}
	if n, err := e.Store.Prune(ctx, 7); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err := e.Store.Close(); err != nil {
		t.Fatal(err)
	}
	e = newTelemetryLedger(t, path)
	w := Window{From: time.Now().Add(-time.Hour), Until: time.Now().Add(time.Hour), Bucket: "hour", Timezone: "UTC"}
	r, err := Telemetry(ctx, e.Store, w)
	if err != nil || r.High != 1 || r.Retained != 1 || r.Missing != 0 || r.Pruned != 1 || r.Archived != 0 {
		t.Fatal(r.SiteSummary, err)
	}
	if _, err := e.Store.DB.ExecContext(ctx, "UPDATE events SET created=1"); err != nil {
		t.Fatal(err)
	}
	if n, err := e.Store.Prune(ctx, 7); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	r, err = Telemetry(ctx, e.Store, w)
	if err != nil || r.High != 1 || r.Retained != 0 || r.Missing != 1 || r.Pruned != 2 || r.Archived != 0 {
		t.Fatal(r.SiteSummary, err)
	}
}

func TestTelemetryCalendarIncludesBothAutumnHours(t *testing.T) {
	start := time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC)
	w := Window{From: start, Until: start.Add(25 * time.Hour), Timezone: "America/New_York", Bucket: "hour"}
	h, err := w.intervals()
	if err != nil || len(h) != 25 || h[1].Start.Hour() != 1 || h[2].Start.Hour() != 1 || h[1].Start.Equal(h[2].Start) {
		t.Fatal(h, err)
	}
	w.Bucket = "day"
	days, err := w.intervals()
	if err != nil || len(days) != 1 || days[0].End.Sub(days[0].Start) != 25*time.Hour || days[0].State != "no_observations" {
		t.Fatal(days, err)
	}
	w.From = time.Date(2026, 3, 8, 5, 0, 0, 0, time.UTC)
	w.Until = w.From.Add(23 * time.Hour)
	days, err = w.intervals()
	if err != nil || len(days) != 1 || days[0].End.Sub(days[0].Start) != 23*time.Hour {
		t.Fatal(days, err)
	}
}
