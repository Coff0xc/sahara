package opsreport

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// operationalMetrics uses the same read transaction as all other report
// figures. A site without the optional regression ledger still has a valid
// historical report with an explicit coverage flag.
func operationalMetrics(ctx context.Context, tx *sql.Tx, r *Report, cur, prev, snap counts, auditKey []byte) error {
	var stream string
	if err := tx.QueryRowContext(ctx, "SELECT uuid FROM siem_stream WHERE id=1").Scan(&stream); err != nil {
		return err
	}
	if id, err := uuid.Parse(stream); err != nil || id == uuid.Nil || id.String() != stream {
		return ErrSchema
	}
	// Public reports can be reconciled within this window without exposing
	// the internal stream UUID or a stable identifier across reporting periods.
	if len(auditKey) < 32 {
		return ErrSchema
	}
	mac := hmac.New(sha256.New, auditKey)
	mac.Write([]byte("sahara:ops-report-window:v1\n" + stream + "\n" + r.Window.Start.UTC().Format(time.RFC3339Nano) + "\n" + r.Window.End.UTC().Format(time.RFC3339Nano)))
	r.SiteReference = hex.EncodeToString(mac.Sum(nil)[:16])
	for _, p := range []struct {
		from, to time.Time
		into     counts
	}{
		{r.Window.Start, r.Window.End, cur}, {r.Window.PreviousStart, r.Window.Start, prev},
	} {
		var closed, elapsed int64
		// First retained close per case, with a sane elapsed time. Subsequent
		// reopen/close actions are reported separately by the existing metric.
		if err := tx.QueryRowContext(ctx, `WITH first_close AS (
            SELECT case_id, min(changed_ms) AS closed FROM investigation_case_assignment_history WHERE action='close' GROUP BY case_id
        ) SELECT count(*), COALESCE(sum((f.closed-c.created_ms)/1000),0)
        FROM first_close f JOIN investigation_cases c ON c.id=f.case_id
        WHERE f.closed>=? AND f.closed<? AND f.closed>=c.created_ms`, p.from.UnixMilli(), p.to.UnixMilli()).Scan(&closed, &elapsed); err != nil {
			return err
		}
		p.into["cases_first_closed"], p.into["case_close_seconds"] = closed, elapsed
	}
	var pages, free, size int64
	if err := tx.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pages); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&free); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, "PRAGMA page_size").Scan(&size); err != nil {
		return err
	}
	if pages < 0 || free < 0 || free > pages || size <= 0 || pages > (1<<53-1)/size {
		return ErrSchema
	}
	snap["storage_bytes"], snap["storage_free_bytes"] = pages*size, free*size
	var sensors, pending, fresh int64
	if err := tx.QueryRowContext(ctx, `SELECT count(*),COALESCE(sum(pending),0),
        COALESCE(sum(CASE WHEN last_seen>=? AND last_seen<=? THEN 1 ELSE 0 END),0) FROM sensors`, epoch(r.Generated.Add(-90*time.Second)), epoch(r.Generated)).Scan(&sensors, &pending, &fresh); err != nil {
		return err
	}
	snap["sensors"], snap["sensors_fresh"], snap["sensors_pending"] = sensors, fresh, pending
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE name='defense_regressions' AND type='table')").Scan(&r.RegressionLedger); err != nil {
		return err
	}
	if !r.RegressionLedger {
		return nil
	}
	rows, err := tx.QueryContext(ctx, "SELECT record FROM defense_regressions")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		if err := countRegression(raw, r.Window, cur, prev, snap); err != nil {
			return err
		}
	}
	return rows.Err()
}

func countRegression(raw []byte, w Window, cur, prev, snap counts) error {
	// Count the stored transcript without interpreting raw evidence or
	// claiming independent replay. One run maps to its own archived result.
	var record struct {
		Version int `json:"version"`
		Runs    int `json:"runs"`
		Events  []struct {
			Action string `json:"action"`
			At     int64  `json:"at_unix_ms"`
			Run    int    `json:"run"`
		} `json:"events"`
		Details []struct {
			Verdict string `json:"verdict"`
		} `json:"runs_detail"`
	}
	if json.Unmarshal(raw, &record) != nil || record.Version != 1 || record.Runs != len(record.Details) || record.Runs > 64 || len(record.Events) == 0 || len(record.Events) > 256 {
		return ErrSchema
	}
	runCount := 0
	for i, e := range record.Events {
		if e.At <= 0 || (i == 0) != (e.Action == "create") {
			return ErrSchema
		}
		into := counts{}
		if e.At >= w.Start.UnixMilli() && e.At < w.End.UnixMilli() {
			into = cur
		} else if e.At >= w.PreviousStart.UnixMilli() && e.At < w.Start.UnixMilli() {
			into = prev
		}
		switch e.Action {
		case "create":
			into["regression_created"]++
		case "run":
			runCount++
			if e.Run != runCount || runCount > len(record.Details) {
				return ErrSchema
			}
			verdict := record.Details[runCount-1].Verdict
			switch verdict {
			case "pass", "fail", "unknown":
			default:
				return ErrSchema
			}
			into["regression_runs"]++
			into["regression_"+verdict]++
		case "signoff":
			into["regression_signoffs"]++
		case "release":
			into["regression_releases"]++
		case "followup":
			into["regression_followups"]++
		case "approve", "reject", "verify":
		default:
			return ErrSchema
		}
	}
	if runCount != record.Runs {
		return ErrSchema
	}
	snap["regression_records"]++
	return nil
}
