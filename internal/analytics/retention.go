package analytics

import (
	"context"
	"database/sql"
	"slices"
	"time"
)

// Detailed reconciliation is explicit. It scans the local aggregate tables
// and the retained identity index, never the source export.
func verify(ctx context.Context, tx *sql.Tx) (Snapshot, error) {
	s, err := snapshot(ctx, tx)
	if err != nil {
		return Snapshot{}, err
	}
	var check string
	var refs int64
	if tx.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&check) != nil || check != "ok" ||
		tx.QueryRowContext(ctx, "SELECT count(*) FROM seen").Scan(&refs) != nil || refs != s.Retained {
		return Snapshot{}, ErrStore
	}
	for _, m := range s.Months {
		var rows, events int64
		if tx.QueryRowContext(ctx, "SELECT count(*) FROM seen WHERE month=?", m.Month).Scan(&refs) != nil || refs != m.Events {
			return Snapshot{}, ErrStore
		}
		values, err := tx.QueryContext(ctx, "SELECT * FROM "+table(m.Month)+" ORDER BY hour,protocol,page")
		if err != nil {
			return Snapshot{}, ErrStore
		}
		for values.Next() {
			var hour, page int64
			var protocol string
			var c Counts
			if values.Scan(&hour, &protocol, &page, &c.Interactions, &c.Closures, &c.Low, &c.Medium, &c.High, &c.Denied, &c.Gaps, &c.NoCapture) != nil ||
				page < 1 || page > s.Pages || !slices.Contains(protocols, protocol) || hour < 0 || hour > 2_000_000 ||
				monthKey(time.Unix(hour*3600, 0).UTC()) != m.Month || !c.valid() || c.Closures+c.Interactions > 500 {
				values.Close()
				return Snapshot{}, ErrStore
			}
			rows++
			events += c.Interactions + c.Closures
		}
		if values.Close() != nil || values.Err() != nil || rows != m.Rows || events != m.Events {
			return Snapshot{}, ErrStore
		}
	}
	return s, nil
}

func Status(ctx context.Context, dir string) (Snapshot, error) {
	root, err := directory(dir)
	if err != nil {
		return Snapshot{}, err
	}
	d, err := store(ctx, root, false, false)
	if err != nil {
		return Snapshot{}, err
	}
	defer d.close()
	tx, err := d.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Snapshot{}, ErrStore
	}
	defer tx.Rollback()
	result, err := verify(ctx, tx)
	if err != nil || tx.Rollback() != nil || !d.valid() {
		return Snapshot{}, ErrStore
	}
	return result, nil
}

type Retention struct {
	Store, Before, Approval string
}
type Retirement struct {
	State     string  `json:"state"`
	Before    string  `json:"before_utc"`
	Origin    string  `json:"origin_sha256"`
	Prefix    string  `json:"source_prefix_sha256"`
	Pages     int64   `json:"committed_pages"`
	OldFloor  int     `json:"previous_floor"`
	Months    []Month `json:"selected_partitions"`
	Events    int64   `json:"selected_events_and_id_fingerprints"`
	Remaining int64   `json:"remaining_if_applied"`
	Approval  string  `json:"confirmation_sha256,omitempty"`
}

func Retain(ctx context.Context, c Retention) (Retirement, error) {
	return retainAt(ctx, c, time.Now().UTC())
}

func retainAt(ctx context.Context, c Retention, now time.Time) (Retirement, error) {
	cutoff, err := time.Parse(time.DateOnly, c.Before)
	key := monthKey(cutoff)
	if err != nil || cutoff.Day() != 1 || !validMonth(key) || key > monthKey(now.UTC()) {
		return Retirement{}, ErrRetention
	}
	write := c.Approval != ""
	if write && !digestRE.MatchString(c.Approval) {
		return Retirement{}, ErrApproval
	}
	root, err := directory(c.Store)
	if err != nil {
		return Retirement{}, err
	}
	d, err := store(ctx, root, write, false)
	if err != nil {
		return Retirement{}, err
	}
	defer d.close()
	tx, err := d.BeginTx(ctx, &sql.TxOptions{ReadOnly: !write})
	if err != nil {
		return Retirement{}, ErrStore
	}
	defer tx.Rollback()
	s, err := verify(ctx, tx)
	if err != nil {
		return Retirement{}, err
	}
	if key <= s.Floor {
		return Retirement{}, ErrRetention
	}
	out := Retirement{State: "retention_plan", Before: c.Before, Origin: s.Origin, Prefix: s.Prefix, Pages: s.Pages, OldFloor: s.Floor, Months: []Month{}}
	for _, m := range s.Months {
		if m.Month >= key {
			break
		}
		out.Months = append(out.Months, m)
		out.Events += m.Events
	}
	out.Remaining = s.Retained - out.Events
	digest := commitment("retain", struct {
		Store, Before string
		Snapshot      Snapshot
	}{root, c.Before, s})
	if !write {
		if tx.Rollback() != nil || !d.valid() {
			return Retirement{}, ErrStore
		}
		out.Approval = digest
		return out, nil
	}
	if c.Approval != digest {
		return Retirement{}, ErrApproval
	}
	// All objects are local secondary data. A rollback preserves the old
	// lower bound together with the old partitions and identity index.
	for _, m := range out.Months {
		if _, err := tx.ExecContext(ctx, "DROP TABLE "+table(m.Month)); err != nil {
			return Retirement{}, ErrStore
		}
		res, err := tx.ExecContext(ctx, "DELETE FROM seen WHERE month=?", m.Month)
		if err != nil {
			return Retirement{}, ErrStore
		}
		if n, err := res.RowsAffected(); err != nil || n != m.Events {
			return Retirement{}, ErrStore
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM months WHERE month=?", m.Month); err != nil {
			return Retirement{}, ErrStore
		}
	}
	h := s.Head
	h.Floor = key
	h.Retained -= out.Events
	h.Retired += out.Events
	if writeHead(ctx, tx, h) != nil {
		return Retirement{}, ErrStore
	}
	if next, err := snapshot(ctx, tx); err != nil || next.Head != h || !d.sameFile() || tx.Commit() != nil || !d.valid() {
		return Retirement{}, ErrStore
	}
	out.State = "retention_applied"
	return out, nil
}
