package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

type watchCase struct {
	ID             string `json:"case_id"`
	Session        string `json:"session"`
	Event          string `json:"event"`
	Owner          string `json:"owner"`
	Updated        int64  `json:"updated_ms"`
	Severity       string `json:"severity"`
	Missing        bool   `json:"missing"`
	Expiring       bool   `json:"expiring"`
	Outstanding    bool   `json:"outstanding"`
	BusinessChange bool   `json:"business_change"`
	LastAction     string `json:"last_action"`
}

// Rank all open cases, not just the page most recently opened by the operator.
// A pending handoff is a request to check the record, never a verified link.
func (s *Server) watchList(ctx context.Context, now time.Time) ([]watchCase, error) {
	rows, err := s.Store.DB.QueryContext(ctx, `WITH candidates AS (
 SELECT c.id,c.anchor_session,c.anchor_event,coalesce(a.owner,'') owner,coalesce(a.updated_ms,c.created_ms) changed,
 coalesce(l.severity,'') severity,e.id IS NULL missing,
 coalesce(e.created<=?,0) expiring,
 h.origin_event IS NOT NULL AND h.redeemed_event='' AND r.origin_event IS NULL outstanding,
 EXISTS(SELECT 1 FROM json_each(e.signals) WHERE value IN ('job_denied','job_changed','restore_write_attempt','restore_selected')) business_change,
 coalesce(hist.action,'created')
 FROM investigation_cases c LEFT JOIN investigation_case_assignments a ON a.case_id=c.id
 LEFT JOIN investigation_case_assignment_history hist ON hist.case_id=c.id AND hist.version=a.version
 LEFT JOIN events e ON e.id=c.anchor_event
 LEFT JOIN alerts l ON l.session_id=c.anchor_session AND l.status='open'
 LEFT JOIN workflow_handoffs h ON h.origin_event=c.anchor_event
 LEFT JOIN workflow_handoff_revocations r ON r.origin_event=h.origin_event
 WHERE coalesce(a.status,'open')='open')
 SELECT * FROM candidates ORDER BY (4*(severity='high')+3*business_change+3*expiring+2*outstanding+missing+(owner='')+min(3,max(0,(?-changed)/86400000))) DESC,changed,id LIMIT 3`,
		now.Add(-time.Duration(s.Config.RetentionDays)*24*time.Hour+6*time.Hour).Unix(), now.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []watchCase{}
	for rows.Next() {
		var x watchCase
		if err := rows.Scan(&x.ID, &x.Session, &x.Event, &x.Owner, &x.Updated, &x.Severity, &x.Missing, &x.Expiring, &x.Outstanding, &x.BusinessChange, &x.LastAction); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

type capacityPoint struct {
	At       int64 `json:"at"`
	Retained int   `json:"retained"`
	Pending  int   `json:"pending"`
	Offline  int   `json:"offline"`
}
type capacityTrend struct {
	Flow           *flowSample     `json:"flow,omitempty"`
	Quality        forecastQuality `json:"backtest"`
	Points         []capacityPoint `json:"points"`
	Windows        int             `json:"windows"`
	NetRates       []float64       `json:"net_per_hour"`
	Hours          []*float64      `json:"hours"`
	BacklogChange  int             `json:"backlog_change"`
	BacklogWindows int             `json:"backlog_windows"`
	Capacity       int             `json:"capacity"`
	Stale          bool            `json:"stale"`
}

func (s *Server) sampleCapacity(ctx context.Context, now time.Time) error {
	sample := s.flow.finish(now)
	body, err := json.Marshal(sample)
	if err != nil {
		return err
	}
	return s.Store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS capacity_samples(at INTEGER PRIMARY KEY,retained INTEGER NOT NULL,pending INTEGER NOT NULL,offline INTEGER NOT NULL);CREATE TABLE IF NOT EXISTS capacity_latest(id INTEGER PRIMARY KEY CHECK(id=1),body BLOB NOT NULL)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO capacity_samples SELECT ?,
 coalesce((SELECT total FROM center_counts WHERE kind='total' AND name='events'),0),
 coalesce(sum(pending) FILTER(WHERE last_seen>?),0),count(*) FILTER(WHERE last_seen<=?) FROM sensors`,
			now.Unix(), now.Unix()-90, now.Unix()-90); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO capacity_latest VALUES(1,?)", body); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM capacity_samples WHERE at<?", now.Add(-24*time.Hour).Unix())
		return err
	})
}

func (s *Server) capacityHistory(ctx context.Context, now time.Time) (capacityTrend, error) {
	out := capacityTrend{Capacity: s.Config.MaxEvents, Stale: true}
	var exists bool
	db := s.Store.DB
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='capacity_samples')`).Scan(&exists); err != nil || !exists {
		return out, err
	}
	rows, err := db.QueryContext(ctx, `SELECT at,retained,pending,offline FROM capacity_samples WHERE at>=? AND at<=? ORDER BY at`, now.Add(-time.Hour).Unix(), now.Unix())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var x capacityPoint
		if err = rows.Scan(&x.At, &x.Retained, &x.Pending, &x.Offline); err != nil {
			return out, err
		}
		out.Points = append(out.Points, x)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	out.forecast(now)
	out.backtest()
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='capacity_latest')").Scan(&exists); err != nil || !exists {
		return out, err
	}
	var raw []byte
	if err := db.QueryRowContext(ctx, "SELECT body FROM capacity_latest WHERE id=1").Scan(&raw); err != nil {
		return out, err
	}
	var flow flowSample
	if err := json.Unmarshal(raw, &flow); err != nil {
		return out, err
	}
	if !out.Stale && len(out.Points) > 0 && flow.Until == out.Points[len(out.Points)-1].At && flow.From < flow.Until {
		out.Flow = &flow
	}
	return out, nil
}

// Five-minute net growth includes catch-up and retention. Do not interpolate
// unobserved intervals or treat stale queue readings as an empty backlog.
func (out *capacityTrend) forecast(now time.Time) {
	p := out.Points
	if len(p) == 0 {
		return
	}
	end := p[len(p)-1]
	out.Stale = now.Unix()-end.At > 90
	if out.Stale {
		return
	}
	var rates []float64
	for i := len(p) - 1; i >= 5; i -= 5 {
		a, b := p[i-5], p[i]
		seconds := b.At - a.At
		if seconds < 270 || seconds > 330 || !continuousWindow(p[i-5:i+1]) {
			continue
		}
		rates = append(rates, float64(b.Retained-a.Retained)*3600/float64(seconds))
		if b.Offline == 0 && a.Offline == 0 {
			out.BacklogChange += b.Pending - a.Pending
			out.BacklogWindows++
		}
	}
	out.Windows = len(rates)
	if len(rates) < 3 {
		return
	}
	slices.Sort(rates)
	for _, rate := range []float64{rates[0], rates[len(rates)/2], rates[len(rates)-1]} {
		out.NetRates = append(out.NetRates, rate)
		var hours *float64
		free := out.Capacity - end.Retained - end.Pending
		if rate > 0 || free <= 0 {
			h := 0.0
			if free > 0 {
				h = float64(free) / rate
			}
			hours = &h
		}
		out.Hours = append(out.Hours, hours)
	}
}

// Count ordinary interaction attempts only. P95 covers the most recent
// 4096 handler timings per cohort, without copying request bodies or IDs.
type loadCohort struct {
	Attempts int   `json:"attempts"`
	Accepted int   `json:"accepted"`
	Refused  int   `json:"refused"`
	Capacity int   `json:"capacity_refusals"`
	Replayed int   `json:"replayed"`
	Failed   int   `json:"failed"`
	Sampled  int   `json:"sampled"`
	P95      int64 `json:"p95_us"`
	times    []int64
}
type flowSample struct {
	From       int64                  `json:"from"`
	Until      int64                  `json:"until"`
	Removed    int                    `json:"removed"`
	New        int                    `json:"accepted"`
	Late       int                    `json:"late"`
	Concurrent int                    `json:"concurrent"`
	Cohorts    map[string]*loadCohort `json:"cohorts"`
}
type flowMeter struct {
	mu      sync.Mutex
	reading atomic.Int32
	pruned  atomic.Int64
	pending flowSample
}

func (m *flowMeter) record(r ingressReceipt, late, concurrent bool, elapsed time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := &m.pending
	if p.Cohorts == nil {
		p.Cohorts = map[string]*loadCohort{}
	}
	key := "normal"
	if late {
		key = "late"
	}
	if concurrent {
		key = "investigation"
		p.Concurrent++
	}
	c := p.Cohorts[key]
	if c == nil {
		c = &loadCohort{}
		p.Cohorts[key] = c
	}
	if len(c.times) < 4096 {
		c.times = append(c.times, elapsed.Microseconds())
	} else {
		c.times[c.Attempts%4096] = elapsed.Microseconds()
	}
	c.Attempts++
	switch r.state {
	case admittedIngress:
		c.Accepted++
		p.New++
		if late {
			p.Late++
		}
	case replayIngress:
		c.Replayed++
	case failedIngress:
		c.Failed++
	default:
		c.Refused++
		if r.capacity {
			c.Capacity++
		}
	}
}
func (m *flowMeter) finish(now time.Time) flowSample {
	m.mu.Lock()
	out := m.pending
	out.Until = now.Unix()
	out.Removed = int(m.pruned.Swap(0))
	m.pending = flowSample{From: out.Until}
	m.mu.Unlock()
	for _, c := range out.Cohorts {
		slices.Sort(c.times)
		c.Sampled = len(c.times)
		c.P95 = c.times[(95*c.Sampled-1)/100]
	}
	return out
}

type forecastQuality struct {
	Count  int     `json:"count"`
	MAE    float64 `json:"mae_events"`
	False  int     `json:"false_alerts"`
	Missed int     `json:"missed_alerts"`
	Hits   int     `json:"hits"`
	Lead   int64   `json:"lead_seconds"`
}

func continuousWindow(points []capacityPoint) bool {
	for i := 1; i < len(points); i++ {
		if dt := points[i].At - points[i-1].At; dt < 45 || dt > 75 {
			return false
		}
	}
	return true
}

// Recompute the forecast using only pre-cutoff points. Evaluate a five-minute
// alert against the next five observed minutes, without overlapping targets.
func (out *capacityTrend) backtest() {
	p := out.Points
	q := &out.Quality
	for j := len(p) - 6; j >= 15; j -= 5 {
		past := capacityTrend{Capacity: out.Capacity, Points: p[:j+1]}
		past.forecast(time.Unix(p[j].At, 0))
		next := p[j : j+6]
		if len(past.Hours) != 3 || !continuousWindow(next) || slices.ContainsFunc(next, func(x capacityPoint) bool { return x.Offline != 0 }) || p[j].Retained >= out.Capacity {
			continue
		}
		seconds := next[5].At - next[0].At
		if seconds < 270 || seconds > 330 {
			continue
		}
		expected := float64(p[j].Retained) + past.NetRates[1]*float64(seconds)/3600
		q.MAE += math.Abs(expected - float64(next[5].Retained))
		q.Count++
		warn := past.Hours[1] != nil && *past.Hours[1]*3600 <= float64(seconds)
		hit := slices.IndexFunc(next, func(x capacityPoint) bool { return x.Retained >= out.Capacity })
		switch {
		case warn && hit >= 0:
			q.Hits++
			q.Lead += next[hit].At - next[0].At
		case warn:
			q.False++
		case hit >= 0:
			q.Missed++
		}
	}
	if q.Count > 0 {
		q.MAE /= float64(q.Count)
	}
	if q.Hits > 0 {
		q.Lead /= int64(q.Hits)
	}
}
