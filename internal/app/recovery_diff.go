package app

import (
	"context"
	"database/sql"
	"math"
	"time"
)

type recoveryDelta struct {
	CurrentOnly    int        `json:"current_only"`
	HistoricalOnly int        `json:"current_only_at_or_before_backup,omitempty"`
	Gap            *commitGap `json:"gap,omitempty"`
	RestoredOnly   int        `json:"restored_only"`
	Changed        int        `json:"changed"`
	Compared       int        `json:"shared"`
	First          *float64   `json:"earliest_current_only_unix,omitempty"`
	Last           *float64   `json:"latest_current_only_unix,omitempty"`
}

// A run is measured in retained center commits, not in SIEM sequence
// numbers (the latter also include non-interaction records). Event times
// can arrive out of order, so the span uses both extrema within each run.
type commitGap struct {
	MaxConsecutive   int   `json:"max_consecutive_missing"`
	MaxSpanMS        int64 `json:"max_missing_span_ms"`
	count            int
	earliest, latest float64
}

func (g *commitGap) missing(at float64) {
	if g.count == 0 {
		g.earliest, g.latest = at, at
	}
	g.count++
	g.earliest = min(g.earliest, at)
	g.latest = max(g.latest, at)
	g.MaxConsecutive = max(g.MaxConsecutive, g.count)
	g.MaxSpanMS = max(g.MaxSpanMS, int64(math.Round((g.latest-g.earliest)*1000)))
}

type recoveryReport struct {
	Committed          recoveryDelta `json:"center_committed_events"`
	UnverifiedCurrent  int           `json:"current_without_commit_proof"`
	UnverifiedRestored int           `json:"restored_without_commit_proof"`
	ClientReceipts     string        `json:"client_receipts"`
	Unexplained        int           `json:"unexplained_retained_event_rows"`
	Nodes              recoveryDelta `json:"node_generations"`
	Events             recoveryDelta `json:"retained_events"`
	OpenCases          recoveryDelta `json:"open_cases"`
	Policies           recoveryDelta `json:"effective_policy_records"`
	Elapsed            int64         `json:"comparison_ms"`
}

// Merge two ordered streams under the existing offline leases. Do not attach
// databases to one another or include IDs, snapshots or policy text in output.
func compareRecoveryRows(ctx context.Context, a, b *sql.DB, query string, out *recoveryDelta, backup float64) error {
	left, err := a.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer left.Close()
	right, err := b.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer right.Close()
	var x, y struct {
		id, value string
		at        float64
	}
	l, r := left.Next(), right.Next()
	for l || r {
		if l {
			if err := left.Scan(&x.id, &x.value, &x.at); err != nil {
				return err
			}
		}
		if r {
			if err := right.Scan(&y.id, &y.value, &y.at); err != nil {
				return err
			}
		}
		switch {
		case !r || l && x.id < y.id:
			out.CurrentOnly++
			if x.at > 0 && x.at <= backup {
				out.HistoricalOnly++
			}
			if out.Gap != nil {
				out.Gap.missing(x.at)
			}
			if x.at > 0 {
				at := x.at
				if out.First == nil || at < *out.First {
					out.First = &at
				}
				if out.Last == nil || at > *out.Last {
					out.Last = &at
				}
			}
			l = left.Next()
		case !l || y.id < x.id:
			out.RestoredOnly++
			r = right.Next()
		default:
			out.Compared++
			if out.Gap != nil {
				out.Gap.count = 0
			}
			if x.value != y.value || x.at != y.at {
				out.Changed++
			}
			l, r = left.Next(), right.Next()
		}
	}
	if err := left.Err(); err != nil {
		return err
	}
	return right.Err()
}

func recoveryDifferences(ctx context.Context, current, restored accessSite, backup time.Time) (*recoveryReport, error) {
	started := time.Now()
	a, err := snapshotDatabase(current.dbPath)
	if err != nil {
		return nil, err
	}
	defer a.Close()
	b, err := snapshotDatabase(restored.dbPath)
	if err != nil {
		return nil, err
	}
	defer b.Close()
	out := recoveryReport{ClientReceipts: "not_assessed", Committed: recoveryDelta{Gap: &commitGap{}}}
	cutoff := float64(backup.Unix()) + float64(backup.Nanosecond())/1e9
	for _, part := range []struct {
		query string
		dst   *recoveryDelta
	}{
		{`SELECT e.id,json_array(e.session_id,e.seq,e.method,e.target,e.state,e.score,e.signals,
            r.fingerprint,o.sequence,d.decision,CASE WHEN json_valid(e.response) THEN json_extract(e.response,'$.status') END),e.created
          FROM events e LEFT JOIN requests r ON r.event_id=e.id
          LEFT JOIN siem_offsets o ON o.kind='interaction' AND o.source_id=e.id
          LEFT JOIN event_risk d ON d.event_id=e.id ORDER BY e.id`, &out.Events},
		// Renewal changes the SIEM stream ID but preserves every offset.
		// Count only complete transaction markers. Neither the request
		// fingerprint nor the SIEM offset is a receipt from the client.
		{`SELECT printf('%020d',o.sequence),e.id||':'||r.fingerprint,e.created
          FROM siem_offsets o JOIN events e ON e.id=o.source_id JOIN requests r ON r.event_id=e.id
          WHERE o.kind='interaction' AND o.sequence>0 AND length(r.fingerprint)=64
            AND r.fingerprint NOT GLOB '*[^0-9a-f]*' ORDER BY o.sequence`, &out.Committed},
		{`SELECT id,cast(version AS TEXT),created FROM nodes ORDER BY id`, &out.Nodes},
		{`SELECT c.id,json_array(c.revision,c.anchor_event,coalesce(a.version,0),coalesce(a.owner,'')),c.created_ms/1000.0 FROM investigation_cases c LEFT JOIN investigation_case_assignments a ON a.case_id=c.id WHERE coalesce(a.status,'open')='open' ORDER BY c.id`, &out.OpenCases},
		{`SELECT '' AS scope,value,0 FROM policy WHERE id=1 UNION ALL SELECT node_id,value,0 FROM node_policies ORDER BY scope`, &out.Policies},
	} {
		if err := compareRecoveryRows(ctx, a, b, part.query, part.dst, cutoff); err != nil {
			return nil, err
		}
	}
	out.UnverifiedCurrent = out.Events.CurrentOnly + out.Events.Compared - out.Committed.CurrentOnly - out.Committed.Compared
	out.UnverifiedRestored = out.Events.RestoredOnly + out.Events.Compared - out.Committed.RestoredOnly - out.Committed.Compared
	// Later arrivals are expected to differ. A historical timestamp, changed
	// row or restored-only record still needs independent reconciliation.
	out.Unexplained = out.Events.HistoricalOnly + out.Events.RestoredOnly + out.Events.Changed
	out.Elapsed = time.Since(started).Milliseconds()
	return &out, nil
}
