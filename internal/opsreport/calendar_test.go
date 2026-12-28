package opsreport

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
)

func calendarTime(t *testing.T, value string) time.Time {
	t.Helper()
	now, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return now
}

func TestCalendarPreviousCompleteWindows(t *testing.T) {
	for _, c := range []struct {
		period, zone, week, now, start, end, previous string
		days, previousDays                            int
	}{
		{"day", "Asia/Shanghai", "", "2026-12-31T16:00:00Z", "2026-12-31", "2027-01-01", "2026-12-30", 1, 1},
		{"day", "Asia/Shanghai", "", "2026-12-31T15:59:59Z", "2026-12-30", "2026-12-31", "2026-12-29", 1, 1},
		{"week", "UTC", "monday", "2026-01-05T00:00:00Z", "2025-12-29", "2026-01-05", "2025-12-22", 7, 7},
		{"week", "UTC", "sunday", "2026-01-05T00:00:00Z", "2025-12-28", "2026-01-04", "2025-12-21", 7, 7},
		{"week", "UTC", "friday", "2026-01-05T12:00:00Z", "2025-12-26", "2026-01-02", "2025-12-19", 7, 7},
		{"month", "UTC", "", "2024-03-31T12:34:56Z", "2024-02-01", "2024-03-01", "2024-01-01", 29, 31},
		{"month", "UTC", "", "2025-04-01T00:00:00Z", "2025-03-01", "2025-04-01", "2025-02-01", 31, 28},
		{"month", "UTC", "", "2025-01-01T01:02:03Z", "2024-12-01", "2025-01-01", "2024-11-01", 31, 30},
		{"month", "America/New_York", "", "2025-01-01T01:02:03Z", "2024-11-01", "2024-12-01", "2024-10-01", 30, 31},
		{"month", "America/New_York", "", "2041-01-01T05:00:00Z", "2040-12-01", "2041-01-01", "2040-11-01", 31, 30},
		{"week", "Australia/Lord_Howe", "monday", "2041-01-10T00:00:00Z", "2040-12-31", "2041-01-07", "2040-12-24", 7, 7},
	} {
		now := calendarTime(t, c.now)
		for _, date := range []string{"", c.start} {
			w, err := NewCalendarWindow(c.zone, c.period, c.week, date, now)
			if err != nil || w.Calendar == nil || w.Partial || w.Start.Format(time.DateOnly) != c.start ||
				w.End.Format(time.DateOnly) != c.end || w.PreviousStart.Format(time.DateOnly) != c.previous ||
				w.Days != c.days || w.Calendar.PreviousDays != c.previousDays || w.Calendar.WeekStart != c.week ||
				w.Calendar.Period != c.period || w.Calendar.StartDate != c.start || w.Calendar.PreviousStartDate != c.previous {
				t.Fatalf("%+v date=%q: %+v %v", c, date, w, err)
			}
		}
	}
}

func TestCalendarLocalTransitions(t *testing.T) {
	now := calendarTime(t, "2027-01-01T00:00:00Z")
	for _, c := range []struct {
		zone, start, first string
		duration           time.Duration
	}{
		{"America/New_York", "2026-03-08", "00:00 -0500", 23 * time.Hour},
		{"America/New_York", "2026-11-01", "00:00 -0400", 25 * time.Hour},
		{"America/Havana", "2020-03-08", "01:00 -0400", 23 * time.Hour},
		{"America/Havana", "2020-11-01", "00:00 -0400", 25 * time.Hour},
		{"Australia/Lord_Howe", "2025-04-06", "00:00 +1100", 24*time.Hour + 30*time.Minute},
		{"Asia/Kathmandu", "1986-01-01", "00:15 +0545", 23*time.Hour + 45*time.Minute},
	} {
		w, err := NewCalendarWindow(c.zone, "day", "", c.start, now)
		if err != nil || w.Start.Format("15:04 -0700") != c.first || w.End.Sub(w.Start) != c.duration {
			t.Fatal(c, w, err)
		}
	}
	w, err := NewCalendarWindow("Pacific/Apia", "day", "", "", calendarTime(t, "2011-12-31T08:00:00+14:00"))
	if err != nil || w.Calendar.StartDate != "2011-12-29" || w.Calendar.PreviousStartDate != "2011-12-28" ||
		w.End.Format(time.DateOnly) != "2011-12-31" || strings.Join(w.Calendar.SkippedDates, ",") != "2011-12-30" {
		t.Fatal(w, err)
	}
	w, err = NewCalendarWindow("Pacific/Apia", "day", "", "2011-12-31", now)
	if err != nil || w.Calendar.PreviousStartDate != "2011-12-29" || w.Calendar.PreviousDays != 1 {
		t.Fatal(w, err)
	}
	w, err = NewCalendarWindow("America/Havana", "week", "sunday", "2020-03-08", now)
	if err != nil || w.Start.Hour() != 1 || w.Calendar.edges[1].Hour() != 0 || w.End.Sub(w.Start) != 167*time.Hour {
		t.Fatal("missing midnight shifted the entire week", w, err)
	}
}

func TestCalendarRefusesUnclosedInvalidAndSkipped(t *testing.T) {
	now := calendarTime(t, "2026-12-05T23:59:59Z")
	for _, c := range [][4]string{
		{"", "day", "", ""}, {"Local", "day", "", ""}, {"Bad/Zone", "month", "", ""},
		{"UTC", "", "", ""}, {"UTC", "days", "", ""}, {"UTC", "day", "monday", ""},
		{"UTC", "week", "", ""}, {"UTC", "week", "Monday", ""}, {"UTC", "week", "monday", "2026-11-24"},
		{"UTC", "week", "monday", "2026-11-30"}, {"UTC", "day", "", "2026-12-05"},
		{"UTC", "month", "", "2026-12-01"}, {"UTC", "month", "", "2026-11-02"},
		{"UTC", "day", "", "2025-02-29"}, {"UTC", "day", "", "1970-10-10"},
		{"Pacific/Apia", "day", "", "2011-12-30"}, {"America/St_Johns", "day", "", "2009-11-01"},
	} {
		if _, err := NewCalendarWindow(c[0], c[1], c[2], c[3], now); !errors.Is(err, ErrCalendar) {
			t.Fatal("invalid period accepted", c, err)
		}
	}
}

func TestCalendarSQLDailyDiscontinuityAndComparison(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "state", "control.db"), strings.Repeat("a", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := calendarTime(t, "2012-01-18T00:00:00Z")
	w, err := NewCalendarWindow("Pacific/Apia", "month", "", "", now)
	if err != nil || w.Days != 30 || w.Calendar.PreviousDays != 30 {
		t.Fatal(w, err)
	}
	if _, err := db.DB.ExecContext(ctx, `INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 VALUES('s','test','test','hidden','http',1,2,6,'observed',0,'unknown','[]','','','[]')`); err != nil {
		t.Fatal(err)
	}
	change := calendarTime(t, "2011-12-31T00:00:00+14:00")
	for i, ts := range []time.Time{w.PreviousStart.Add(-time.Millisecond), w.PreviousStart, w.Start, change.Add(-time.Millisecond), change, w.End.Add(-time.Millisecond), w.End} {
		if _, err := db.DB.ExecContext(ctx, `INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES(?,'s',?,?,'root','GET','[]','observed',0,'hidden')`, i, i+1, epoch(ts)); err != nil {
			t.Fatal(err)
		}
	}
	var r Report
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		r, err = Generate(ctx, tx, w, now, 3, []byte("12345678901234567890123456789012"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	total := r.Sections[0].Rows[0]
	if total.Count != 4 || *total.Previous != 1 || r.ObservedDays != 3 || len(r.Daily) != 30 ||
		r.Daily[28].Date != "2011-12-29" || r.Daily[28].Events != 1 || r.Daily[29].Date != "2011-12-31" || r.Daily[29].Events != 2 {
		t.Fatal("skipped date included, overlap or gap", total, r.Daily)
	}
	c := r.Comparison
	if c == nil || c.DurationSeconds != 30*86400 || c.PreviousDurationSeconds != 30*86400 ||
		c.PreviousDaysWithEvents != 1 || len(c.NoEventDates) != 27 || len(c.PreviousNoEventDates) != 29 ||
		slices.Contains(c.NoEventDates, "2011-12-30") || slices.Contains(c.PreviousNoEventDates, "2011-11-01") ||
		total.CountDelta == nil || *total.CountDelta != 3 {
		t.Fatal("incorrect date coverage or change", total, c)
	}
	for _, section := range r.Sections {
		for _, row := range section.Rows {
			if section.Scope == "window" && (row.CountDelta == nil || *row.CountDelta != row.Count-*row.Previous) ||
				section.Scope == "snapshot" && row.CountDelta != nil {
				t.Fatal("invalid comparison scope", row.ID)
			}
		}
	}
	for _, format := range []string{"json", "html"} {
		english, err := RenderLanguage(r, format, "en")
		if err != nil || !bytes.Contains(english, []byte("2011-12-30")) || !bytes.Contains(english, []byte("Retained activity and evidence")) ||
			format == "html" && (!bytes.Contains(english, []byte("Count change")) || !bytes.Contains(english, []byte("Monthly report"))) ||
			bytes.Contains(english, []byte("hidden")) || bytes.Contains(english, []byte("对照期")) {
			t.Fatal("English rendering or privacy", format, err)
		}
		body, err := Render(r, format)
		if err != nil || !bytes.Contains(body, []byte("2011-12-30")) || !bytes.Contains(body, []byte("留存活动与证据覆盖")) || bytes.Contains(body, []byte("同等日历天数")) ||
			format == "html" && !bytes.Contains(body, []byte("自然月报")) || format == "json" && !json.Valid(body) {
			t.Fatal(format, err)
		}
	}
	// The same discontinuity may be in the previous month. An event
	// exactly on the boundary moves to January, never to both periods.
	now = calendarTime(t, "2012-02-10T00:00:00Z")
	w, err = NewCalendarWindow("Pacific/Apia", "month", "", "2012-01-01", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		r, err = Generate(ctx, tx, w, now, 30, []byte("12345678901234567890123456789012"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	c = r.Comparison
	total = r.Sections[0].Rows[0]
	if c == nil || c.PreviousDaysWithEvents != 3 || len(c.PreviousNoEventDates) != 27 ||
		len(c.NoEventDates) != 30 || slices.Contains(c.PreviousNoEventDates, "2011-12-30") ||
		slices.Contains(c.NoEventDates, "2012-01-01") || *total.CountDelta != -3 || *total.Previous != 4 {
		t.Fatal("previous skipped date or negative change", c, total)
	}
}
