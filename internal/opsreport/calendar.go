package opsreport

import (
	"errors"
	"strings"
	"time"
)

var ErrCalendar = errors.New("choose a completed calendar day, week or month in an explicit IANA timezone, with an aligned start date from 1971 and a weekday for weeks")

// Calendar is present only for a complete calendar period. The dates are
// nominal local dates. The actual instants in Window can start after 00:00.
type Calendar struct {
	Period            string   `json:"period"`
	WeekStart         string   `json:"week_start,omitempty"`
	StartDate         string   `json:"start_date"`
	PreviousStartDate string   `json:"previous_start_date"`
	PreviousDays      int      `json:"previous_days"`
	SkippedDates      []string `json:"skipped_dates,omitempty"`
	edges             []time.Time
	previousEdges     []time.Time
}

// Civil arithmetic uses UTC as a date label, never as the zone of the
// observation. Intersect each fixed-offset span with the requested date.
// time.Date in the local zone alone cannot choose the first of two midnights,
// and can normalize a missing midnight to the preceding date.
func dateSpan(date time.Time, loc *time.Location) (time.Time, time.Time, error) {
	var first, last time.Time
	const day = 24 * time.Hour
	cursor, limit := date.Add(-day), date.Add(2*day)
	for transitions := 0; cursor.Before(limit); transitions++ {
		local := cursor.In(loc)
		_, offset := local.Zone()
		_, next := local.ZoneBounds()
		// Past the last explicit TZif transition, Go can report the
		// synthetic end of a 365-day year on December 31 of a leap year.
		// In that final post-transition span the UTC year boundary is
		// the next lookup boundary. Never advance past a changed offset.
		if !next.IsZero() && !cursor.Before(next) && cursor.UTC().YearDay() == 366 {
			next = time.Date(cursor.UTC().Year()+1, time.January, 1, 0, 0, 0, 0, time.UTC)
			if _, finalOffset := next.Add(-time.Second).In(loc).Zone(); finalOffset != offset {
				return first, last, ErrCalendar
			}
		}
		if next.IsZero() || next.After(limit) {
			next = limit
		}
		if !cursor.Before(next) || transitions >= 16 || offset <= -86400 || offset >= 86400 {
			return first, last, ErrCalendar
		}
		lo := date.Add(-time.Duration(offset) * time.Second)
		hi := lo.Add(day)
		if lo.Before(cursor) {
			lo = cursor
		}
		if hi.After(next) {
			hi = next
		}
		if lo.Before(hi) {
			// Disjoint repeats of a date cannot be represented by one SQL
			// interval. Reject them instead of misattributing events.
			if first.IsZero() {
				first = lo.In(loc)
			} else if !lo.Equal(last) {
				return first, last, ErrCalendar
			}
			last = hi.In(loc)
		}
		cursor = next
	}
	return first, last, nil // zero values mean the whole date was skipped
}

func adjacentDate(date time.Time, direction int, loc *time.Location) (time.Time, error) {
	for range 3 {
		date = date.AddDate(0, 0, direction)
		start, _, err := dateSpan(date, loc)
		if err != nil {
			return time.Time{}, err
		}
		if !start.IsZero() {
			return date, nil
		}
	}
	return time.Time{}, ErrCalendar
}

func calendarDates(period, weekStart string, anchor time.Time, explicit bool, loc *time.Location) (before, start, after time.Time, err error) {
	if period != "week" && weekStart != "" {
		err = ErrCalendar
		return
	}
	switch period {
	case "day":
		start = anchor
		if !explicit {
			start, err = adjacentDate(anchor, -1, loc)
		}
		if err == nil {
			before, err = adjacentDate(start, -1, loc)
		}
		if err == nil {
			after, err = adjacentDate(start, 1, loc)
		}
	case "week":
		var weekday time.Weekday
		for weekday = time.Sunday; weekday <= time.Saturday; weekday++ {
			if strings.ToLower(weekday.String()) == weekStart {
				break
			}
		}
		if weekday > time.Saturday || explicit && anchor.Weekday() != weekday {
			err = ErrCalendar
			return
		}
		start = anchor
		if !explicit {
			start = anchor.AddDate(0, 0, -7-(int(anchor.Weekday()-weekday)+7)%7)
		}
		before, after = start.AddDate(0, 0, -7), start.AddDate(0, 0, 7)
	case "month":
		start = anchor
		if !explicit {
			start = anchor.AddDate(0, -1, 1-anchor.Day())
		} else if start.Day() != 1 {
			err = ErrCalendar
			return
		}
		before, after = start.AddDate(0, -1, 0), start.AddDate(0, 1, 0)
	default:
		err = ErrCalendar
	}
	return
}

// NewCalendarWindow selects the last closed local period. A pinned date
// restores that specific period only, never the period containing a date.
func NewCalendarWindow(zone, period, weekStart, pinned string, now time.Time) (Window, error) {
	if !zoneName.MatchString(zone) {
		return Window{}, ErrCalendar
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return Window{}, ErrCalendar
	}
	y, m, d := now.In(loc).Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	anchor := today
	if pinned != "" {
		anchor, err = time.Parse(time.DateOnly, pinned)
		if err != nil || !anchor.Before(today) {
			return Window{}, ErrCalendar
		}
	}
	before, start, after, err := calendarDates(period, weekStart, anchor, pinned != "", loc)
	if err != nil || start.Year() < 1971 || after.After(today) {
		return Window{}, ErrCalendar
	}
	meta := &Calendar{Period: period, WeekStart: weekStart, StartDate: start.Format(time.DateOnly),
		PreviousStartDate: before.Format(time.DateOnly)}
	w := Window{Timezone: zone, Calendar: meta}
	var last time.Time
	for date := before; date.Before(after); date = date.AddDate(0, 0, 1) {
		lo, hi, err := dateSpan(date, loc)
		if err != nil {
			return Window{}, err
		}
		if lo.IsZero() {
			meta.SkippedDates = append(meta.SkippedDates, date.Format(time.DateOnly))
			continue
		}
		_, startOffset := lo.Zone()
		_, endOffset := hi.Zone()
		if !last.IsZero() && !last.Equal(lo) || startOffset%60 != 0 || endOffset%60 != 0 {
			// RFC 3339 serialization cannot represent second-level offsets.
			return Window{}, ErrCalendar
		}
		last = hi
		if date.Before(start) {
			if meta.PreviousDays == 0 {
				w.PreviousStart = lo
			}
			meta.previousEdges = append(meta.previousEdges, lo)
			meta.PreviousDays++
		} else {
			meta.edges = append(meta.edges, lo)
		}
	}
	if len(meta.edges) == 0 || meta.PreviousDays == 0 || last.After(now) {
		return Window{}, ErrCalendar
	}
	w.Start, w.End, w.Days = meta.edges[0], last, len(meta.edges)
	meta.previousEdges = append(meta.previousEdges, w.Start)
	meta.edges = append(meta.edges, last)
	return w, nil
}
