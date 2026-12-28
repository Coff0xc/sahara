package analytics

import (
	"context"
	"database/sql"
	"slices"
	"time"
)

var protocols = []string{"http", "ssh", "mcp", "redis", "ftp", "smtp", "mysql", "unknown"}

type Counts struct {
	Interactions int64 `json:"interactions"`
	Closures     int64 `json:"ssh_lifecycle"`
	Low          int64 `json:"risk_low"`
	Medium       int64 `json:"risk_medium"`
	High         int64 `json:"risk_high"`
	Denied       int64 `json:"rejected_unchanged"`
	Gaps         int64 `json:"events_with_evidence_gaps"`
	NoCapture    int64 `json:"capture_unavailable"`
}

func (v Counts) plus(b Counts) Counts {
	return Counts{v.Interactions + b.Interactions, v.Closures + b.Closures, v.Low + b.Low, v.Medium + b.Medium,
		v.High + b.High, v.Denied + b.Denied, v.Gaps + b.Gaps, v.NoCapture + b.NoCapture}
}
func (v Counts) valid() bool {
	for _, n := range []int64{v.Interactions, v.Closures, v.Low, v.Medium, v.High, v.Denied, v.Gaps, v.NoCapture} {
		if n < 0 || n > maxPages*500 {
			return false
		}
	}
	return v.Interactions+v.Closures > 0 && v.Low+v.Medium+v.High <= v.Interactions && v.Denied <= v.High &&
		v.NoCapture <= v.Gaps && v.Gaps <= v.Interactions+v.Closures
}

type Totals struct {
	Counts
	Records    int64 `json:"records"`
	Assessed   int64 `json:"assessed_interactions"`
	Unassessed int64 `json:"unassessed_interactions"`
}

func (c Counts) totals() Totals {
	n := c.Low + c.Medium + c.High
	return Totals{c, c.Interactions + c.Closures, n, c.Interactions - n}
}

type Filter struct {
	Store, From, To, Bucket, Protocol string
}

type Point struct {
	Start    time.Time `json:"start"`
	End      time.Time `json:"end_exclusive"`
	State    string    `json:"state"`
	Observed *Totals   `json:"observed,omitempty"`
}
type Result struct {
	Head
	Bucket         string            `json:"bucket"`
	Protocol       string            `json:"protocol_filter,omitempty"`
	Scope          string            `json:"coverage"`
	RetiredBuckets int               `json:"retired_buckets"`
	EmptyBuckets   int               `json:"buckets_without_observations"`
	Partitions     int               `json:"partitions_read"`
	Observed       *Totals           `json:"observed,omitempty"`
	Protocols      map[string]Totals `json:"observed_by_protocol"`
	Series         []Point           `json:"series"`
}

func (f Filter) bins() (time.Time, time.Time, []Point, error) {
	start, err1 := time.Parse(time.DateOnly, f.From)
	end, err2 := time.Parse(time.DateOnly, f.To)
	if err1 != nil || err2 != nil || !start.Before(end) || start.Year() < 1970 || end.After(time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)) ||
		!slices.Contains([]string{"hour", "day", "month"}, f.Bucket) || f.Protocol != "" && !slices.Contains(protocols, f.Protocol) ||
		end.Sub(start) > 3660*24*time.Hour || f.Bucket == "hour" && end.Sub(start) > 31*24*time.Hour {
		return start, end, nil, ErrRange
	}
	var bins []Point
	for cur := start; cur.Before(end); {
		next := cur.AddDate(0, 0, 1)
		switch f.Bucket {
		case "hour":
			next = cur.Add(time.Hour)
		case "month":
			next = monthTime(monthKey(cur)).AddDate(0, 1, 0)
		}
		if next.After(end) {
			next = end
		}
		bins = append(bins, Point{Start: cur, End: next, State: "no_observations"})
		cur = next
	}
	return start, end, bins, nil
}

// Query never opens the source ledger, per-event index or other partitions.
// Empty periods and retired periods have no numeric observation object.
// Missing sequence numbers have no assignable timestamp and stay in Head.
func Query(ctx context.Context, f Filter) (Result, error) {
	if f.Bucket == "" {
		f.Bucket = "day"
	}
	start, end, points, err := f.bins()
	if err != nil {
		return Result{}, err
	}
	root, err := directory(f.Store)
	if err != nil {
		return Result{}, err
	}
	d, err := store(ctx, root, false, false)
	if err != nil {
		return Result{}, err
	}
	defer d.close()
	tx, err := d.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Result{}, ErrStore
	}
	defer tx.Rollback()
	s, err := snapshot(ctx, tx)
	if err != nil {
		return Result{}, err
	}
	out := Result{Head: s.Head, Bucket: f.Bucket, Protocol: f.Protocol, Scope: "retained_ecs_observations_only", Series: points, Protocols: map[string]Totals{}}
	var sum Counts
	i := 0
	for _, m := range s.Months {
		from := monthTime(m.Month)
		if !from.Before(end) || !from.AddDate(0, 1, 0).After(start) {
			continue
		}
		out.Partitions++
		err := readPartition(ctx, tx, m, f.Protocol, start, end, func(t time.Time, protocol string, c Counts) error {
			for i < len(points) && !t.Before(points[i].End) {
				i++
			}
			if i >= len(points) || t.Before(points[i].Start) {
				return ErrStore
			}
			point := &points[i]
			var z Counts
			if point.Observed != nil {
				z = point.Observed.Counts
			}
			current := z.plus(c).totals()
			point.Observed = &current
			point.State = "observed"
			out.Protocols[protocol] = out.Protocols[protocol].Counts.plus(c).totals()
			sum = sum.plus(c)
			return nil
		})
		if err != nil {
			return Result{}, err
		}
	}
	for i := range points {
		if monthKey(points[i].Start) < s.Floor {
			points[i].State = "retired"
			out.RetiredBuckets++
		} else if points[i].Observed == nil {
			out.EmptyBuckets++
		}
	}
	if sum.Interactions+sum.Closures > 0 {
		total := sum.totals()
		if total.Records > s.Retained {
			return Result{}, ErrStore
		}
		out.Observed = &total
	}
	if tx.Rollback() != nil || !d.valid() {
		return Result{}, ErrStore
	}
	return out, nil
}

func readPartition(ctx context.Context, tx *sql.Tx, m Month, filter string, start, end time.Time, visit func(time.Time, string, Counts) error) error {
	query := `SELECT hour,protocol,sum(interactions),sum(closures),sum(low),sum(medium),sum(high),sum(denied),sum(gaps),sum(no_capture)
		FROM ` + table(m.Month) + ` WHERE hour>=? AND hour<? `
	args := []any{start.Unix() / 3600, end.Unix() / 3600}
	if filter != "" {
		query += "AND protocol=? "
		args = append(args, filter)
	}
	rows, err := tx.QueryContext(ctx, query+"GROUP BY hour,protocol ORDER BY hour,protocol", args...)
	if err != nil {
		return ErrStore
	}
	defer rows.Close()
	var records int64
	for rows.Next() {
		var hour int64
		var protocol string
		var c Counts
		if rows.Scan(&hour, &protocol, &c.Interactions, &c.Closures, &c.Low, &c.Medium, &c.High, &c.Denied, &c.Gaps, &c.NoCapture) != nil ||
			!c.valid() || hour < start.Unix()/3600 || hour >= end.Unix()/3600 || !slices.Contains(protocols, protocol) {
			return ErrStore
		}
		t := time.Unix(hour*3600, 0).UTC()
		records += c.Interactions + c.Closures
		if records > m.Events || monthKey(t) != m.Month {
			return ErrStore
		}
		if err := visit(t, protocol, c); err != nil {
			return err
		}
	}
	first := monthTime(m.Month)
	if rows.Err() != nil || filter == "" && !start.After(first) && !end.Before(first.AddDate(0, 1, 0)) && records != m.Events {
		return ErrStore
	}
	return nil
}
