// Package opsreport derives aggregate, allowlisted operational reports from
// one transaction on an existing control database.
package opsreport

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/restore"
	"github.com/Coff0xc/sahara/internal/risk"
	"github.com/Coff0xc/sahara/internal/store"
)

var (
	ErrWindow = errors.New("choose an IANA timezone, 1 to 90 days and an optional local end date no later than today")
	ErrSchema = errors.New("report requires the current control schema")
	zoneName  = regexp.MustCompile(`^(UTC|[A-Za-z][A-Za-z0-9_+-]{0,31}(/[A-Za-z0-9_+-]{1,40}){1,3})$`)
)

type Window struct {
	Timezone      string    `json:"timezone"`
	Days          int       `json:"days"`
	Start         time.Time `json:"start"`
	End           time.Time `json:"end_exclusive"`
	PreviousStart time.Time `json:"previous_start"`
	Partial       bool      `json:"partial_last_day"`
	Calendar      *Calendar `json:"calendar,omitempty"`
}

type Metric struct {
	ID           string `json:"id"`
	Label        string `json:"label"`
	Count        int64  `json:"count"`
	Previous     *int64 `json:"previous,omitempty"`
	CountDelta   *int64 `json:"count_delta,omitempty"`
	Denominator  *int64 `json:"denominator,omitempty"`
	PreviousBase *int64 `json:"previous_denominator,omitempty"`
}

type Section struct {
	Title string   `json:"title"`
	Scope string   `json:"scope"`
	Rows  []Metric `json:"rows"`
}

type Day struct {
	Date         string `json:"date"`
	Events       int64  `json:"events"`
	WithEvidence int64  `json:"with_evidence"`
	Assessed     int64  `json:"assessed"`
	High         int64  `json:"high"`
}

// Comparison describes retained events, never uptime. Entire dates skipped
// by the site timezone belong in Calendar.SkippedDates, not in these lists.
type Comparison struct {
	DurationSeconds         int64    `json:"duration_seconds"`
	PreviousDurationSeconds int64    `json:"previous_duration_seconds"`
	PreviousDaysWithEvents  int      `json:"previous_days_with_events"`
	NoEventDates            []string `json:"no_event_dates"`
	PreviousNoEventDates    []string `json:"previous_no_event_dates"`
}

type Report struct {
	SiteReference     string      `json:"site_period_ref,omitempty"`
	RegressionLedger  bool        `json:"regression_ledger_available"`
	Version           int         `json:"schema_version"`
	Generated         time.Time   `json:"generated_at"`
	Window            Window      `json:"window"`
	RetentionDays     int         `json:"configured_retention_days"`
	ObservedDays      int64       `json:"days_with_events"`
	Comparison        *Comparison `json:"comparison,omitempty"`
	AdmissionRefusals *int64      `json:"admission_refusals"`
	Earliest          *time.Time  `json:"earliest_retained_event"`
	Latest            *time.Time  `json:"latest_retained_event"`
	Sections          []Section   `json:"sections"`
	Daily             []Day       `json:"daily"`
	Notes             []string    `json:"notes"`
}

func NewWindow(zone, end string, days int, now time.Time) (Window, error) {
	if !zoneName.MatchString(zone) || days < 1 || days > 90 {
		return Window{}, ErrWindow
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return Window{}, ErrWindow
	}
	now = now.In(loc).Truncate(time.Millisecond)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	last := today
	if end != "" {
		last, err = time.ParseInLocation(time.DateOnly, end, loc)
		if err != nil || last.After(today) || last.Year() < 1971 || last.Format(time.DateOnly) != end {
			return Window{}, ErrWindow
		}
	}
	start := last.AddDate(0, 0, 1-days)
	w := Window{Timezone: zone, Days: days, Start: start, End: last.AddDate(0, 0, 1), PreviousStart: start.AddDate(0, 0, -days)}
	if last.Equal(today) {
		w.End = now
		w.Partial = true
	}
	return w, nil
}

type counts map[string]int64
type dimension struct{ id, label, base string }

func (r *Report) section(title string, values, previous counts, items ...dimension) {
	s := Section{Title: title, Scope: "window"}
	if previous == nil {
		s.Scope = "snapshot"
	}
	for _, item := range items {
		v := Metric{ID: item.id, Label: item.label, Count: values[item.id]}
		if previous != nil {
			n := previous[item.id]
			v.Previous = &n
			if r.Window.Calendar != nil {
				delta := v.Count - n
				v.CountDelta = &delta
			}
		}
		if item.base != "" {
			n := values[item.base]
			v.Denominator = &n
			if previous != nil {
				m := previous[item.base]
				v.PreviousBase = &m
			}
		}
		s.Rows = append(s.Rows, v)
	}
	r.Sections = append(r.Sections, s)
}

func epoch(t time.Time) float64 { return float64(t.UnixMilli()) / 1000 }

func readPeriods(ctx context.Context, tx *sql.Tx, w Window, daily []Day, cur, prev counts, compare *Comparison) error {
	// Named IANA calendar boundaries are computed in Go. SQLite sees only
	// half-open numeric intervals, including 23/25-hour DST days.
	var values []string
	var args []any
	prior := []time.Time{w.PreviousStart, w.Start}
	if w.Calendar != nil {
		prior = w.Calendar.previousEdges
	}
	observed := make([]bool, len(prior)-1)
	for i := range observed {
		values = append(values, "(?,?,?)")
		args = append(args, -1-i, epoch(prior[i]), epoch(prior[i+1]))
	}
	for i := range daily {
		start := w.Start.AddDate(0, 0, i)
		end := w.Start.AddDate(0, 0, i+1)
		if w.Calendar != nil {
			start, end = w.Calendar.edges[i], w.Calendar.edges[i+1]
		} else if i == len(daily)-1 {
			end = w.End
		}
		daily[i].Date = start.Format(time.DateOnly)
		values = append(values, "(?,?,?)")
		args = append(args, i, epoch(start), epoch(end))
	}
	args = append(args, job.Receipt, restore.Tools, restore.Points, restore.Preview, restore.Apply, risk.Version)
	rows, err := tx.QueryContext(ctx, `WITH dates(idx,lo,hi) AS (VALUES `+strings.Join(values, ",")+`)
 SELECT d.idx,
 CASE WHEN e.target='ai_api' THEN 'ai_api' WHEN e.target IN (?,?,?,?,?) THEN 'mcp'
      WHEN s.transport IN ('http','ssh','ftp','mysql','smtp','redis') THEN s.transport ELSE 'other' END,
 CASE WHEN json_valid(r.decision) THEN CASE WHEN json_extract(r.decision,'$.version')=? THEN
   CASE json_extract(r.decision,'$.level') WHEN 'low' THEN 'low' WHEN 'medium' THEN 'medium'
   WHEN 'high' THEN CASE WHEN json_extract(r.decision,'$.reason')='validated_write_denied' AND
   json_extract(r.decision,'$.outcome')='rejected_unchanged' THEN 'denied' ELSE 'high' END END END END,
 COUNT(*),count(CASE WHEN v.sealed<>'' THEN 1 END)
 FROM dates d CROSS JOIN events e INDEXED BY events_created
 LEFT JOIN sessions s ON s.id=e.session_id LEFT JOIN event_risk r ON r.event_id=e.id
 LEFT JOIN event_evidence v ON v.event_id=e.id
 WHERE e.created>=d.lo AND e.created<d.hi GROUP BY 1,2,3`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var day int
		var protocol string
		var level sql.NullString
		var n, captured int64
		if err := rows.Scan(&day, &protocol, &level, &n, &captured); err != nil {
			return err
		}
		c := cur
		if day < 0 {
			c = prev
			observed[-1-day] = true
		}
		c["events"] += n
		c["protocol_"+protocol] += n
		c["evidence"] += captured
		if level.String == "denied" {
			c["denied"] += n
			level.String = "high"
		}
		if level.Valid {
			c["assessed"] += n
			c["risk_"+level.String] += n
		} else {
			c["unassessed"] += n
		}
		if day >= 0 {
			d := &daily[day]
			d.Events += n
			d.WithEvidence += captured
			if level.Valid {
				d.Assessed += n
			}
			if level.String == "high" {
				d.High += n
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, d := range daily {
		if d.Events > 0 {
			cur["observed_days"]++
		} else if compare != nil {
			compare.NoEventDates = append(compare.NoEventDates, d.Date)
		}
	}
	if compare != nil {
		for i, seen := range observed {
			if seen {
				compare.PreviousDaysWithEvents++
			} else {
				compare.PreviousNoEventDates = append(compare.PreviousNoEventDates, prior[i].Format(time.DateOnly))
			}
		}
	}
	return nil
}

func activity(ctx context.Context, tx *sql.Tx, start, end time.Time, c counts) error {
	from, to := epoch(start), epoch(end)
	var sessions, nodes int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(DISTINCT e.session_id),count(DISTINCT s.sensor_id)
 FROM events e LEFT JOIN sessions s ON s.id=e.session_id WHERE e.created>=? AND e.created<?`, from, to).Scan(&sessions, &nodes); err != nil {
		return err
	}
	c["sessions"], c["nodes"] = sessions, nodes
	for _, q := range []struct{ id, sql string }{
		{"alerts_new", "SELECT count(*) FROM alerts WHERE created>=? AND created<?"},
		{"agent", "SELECT count(*) FROM agent_events WHERE created>=? AND created<?"},
		{"ssh_closed", "SELECT count(*) FROM ssh_lifecycle WHERE stage='closed' AND created>=? AND created<?"},
		{"notifications_new", "SELECT count(*) FROM notification_deliveries WHERE created>=? AND created<?"},
		{"cases_new", "SELECT count(*) FROM investigation_cases WHERE created_ms>=round(?*1000) AND created_ms<round(?*1000)"},
		{"cases_closed", "SELECT count(*) FROM investigation_case_assignment_history WHERE action='close' AND changed_ms>=round(?*1000) AND changed_ms<round(?*1000)"},
	} {
		var n int64
		if err := tx.QueryRowContext(ctx, q.sql, from, to).Scan(&n); err != nil {
			return err
		}
		c[q.id] = n
	}
	rows, err := tx.QueryContext(ctx, `SELECT action,count(*) FROM audit WHERE created>=? AND created<? AND
 action IN ('evidence_requested','evidence_approved','evidence_rejected','evidence_revoked','operator_denied','retention_pruned') GROUP BY action`, from, to)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var action string
		var n int64
		if err := rows.Scan(&action, &n); err != nil {
			return err
		}
		c[action] = n
	}
	return rows.Err()
}

func snapshot(ctx context.Context, tx *sql.Tx, now time.Time, c counts) error {
	for _, set := range []struct {
		prefix, q string
		args      []any
	}{
		{"alerts_", `SELECT CASE WHEN status IN ('open','acknowledged','closed') THEN status ELSE 'unknown' END,count(*) FROM alerts GROUP BY 1`, nil},
		{"delivery_", `SELECT CASE WHEN status IN ('pending','sending','delivered','dead_letter','replay_approval','canceled','retracted','retraction_pending','retraction_failed') THEN status ELSE 'unknown' END,count(*) FROM notification_deliveries GROUP BY 1`, nil},
		{"requests_", `SELECT CASE WHEN state IN ('pending','approved','rejected','revoked') THEN state ELSE 'unknown' END,count(*) FROM evidence_access_requests WHERE requested<=? AND expires>? GROUP BY 1`, []any{now.Unix(), now.Unix()}},
		{"queue_", `SELECT CASE WHEN a.status='closed' THEN 'closed' WHEN a.owner IS NULL OR a.owner='' THEN 'unassigned' ELSE 'assigned' END,
 count(*) FROM investigation_cases c LEFT JOIN investigation_case_assignments a ON a.case_id=c.id GROUP BY 1`, nil},
	} {
		rows, err := tx.QueryContext(ctx, set.q, set.args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var key string
			var n int64
			if err := rows.Scan(&key, &n); err != nil {
				rows.Close()
				return err
			}
			c[set.prefix+key] = n
			c[set.prefix+"all"] += n
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

func Generate(ctx context.Context, tx *sql.Tx, window Window, now time.Time, retentionDays int, auditKey []byte) (Report, error) {
	var schema int
	if tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&schema) != nil || schema != store.SchemaVersion {
		return Report{}, ErrSchema
	}
	if window.Days < 1 || window.Days > 90 || window.End.After(now) {
		return Report{}, ErrWindow
	}
	if c := window.Calendar; c != nil && (len(c.edges) != window.Days+1 || window.Partial ||
		c.PreviousDays < 1 || c.PreviousDays > 31 || len(c.previousEdges) != c.PreviousDays+1 ||
		!window.PreviousStart.Equal(c.previousEdges[0]) || !window.Start.Equal(c.previousEdges[c.PreviousDays]) ||
		!window.Start.Equal(c.edges[0]) || !window.End.Equal(c.edges[window.Days])) {
		return Report{}, ErrCalendar
	}
	r := Report{Version: 1, Generated: now.In(window.Start.Location()), Window: window, RetentionDays: retentionDays, Daily: make([]Day, window.Days)}
	if window.Calendar != nil {
		r.Comparison = &Comparison{
			DurationSeconds:         int64(window.End.Sub(window.Start) / time.Second),
			PreviousDurationSeconds: int64(window.Start.Sub(window.PreviousStart) / time.Second),
			NoEventDates:            []string{}, PreviousNoEventDates: []string{},
		}
	}
	var minTime, maxTime sql.NullFloat64
	if err := tx.QueryRowContext(ctx, "SELECT (SELECT min(created) FROM events),(SELECT max(created) FROM events)").Scan(&minTime, &maxTime); err != nil {
		return Report{}, err
	}
	if minTime.Valid {
		first := time.UnixMilli(int64(minTime.Float64 * 1000)).In(window.Start.Location())
		last := time.UnixMilli(int64(maxTime.Float64 * 1000)).In(window.Start.Location())
		r.Earliest = &first
		r.Latest = &last
	}
	cur, prev, snap := counts{}, counts{}, counts{}
	if err := readPeriods(ctx, tx, window, r.Daily, cur, prev, r.Comparison); err != nil {
		return Report{}, err
	}
	if err := activity(ctx, tx, window.Start, window.End, cur); err != nil {
		return Report{}, err
	}
	if err := activity(ctx, tx, window.PreviousStart, window.Start, prev); err != nil {
		return Report{}, err
	}
	if err := snapshot(ctx, tx, now, snap); err != nil {
		return Report{}, err
	}
	if err := operationalMetrics(ctx, tx, &r, cur, prev, snap, auditKey); err != nil {
		return Report{}, err
	}
	r.ObservedDays = cur["observed_days"]
	r.populate(cur, prev, snap)
	return r, nil
}
