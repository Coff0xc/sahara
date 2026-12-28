package analytics

import (
	"testing"
	"time"
)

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
