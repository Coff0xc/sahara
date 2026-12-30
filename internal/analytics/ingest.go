package analytics

import (
	"context"
	"database/sql"
	"path/filepath"
)

type Batch struct {
	Source, Store string
	From, Through int64
	Approval      string
}

type Plan struct {
	State         string `json:"state"`
	Origin        string `json:"origin_sha256"`
	From          int64  `json:"from_page"`
	Through       int64  `json:"through_page"`
	Available     int64  `json:"source_pages_at_review"`
	PreviousPages int64  `json:"previously_committed_pages"`
	Floor         int    `json:"retain_from_utc_month"`
	Events        int64  `json:"source_events_in_range"`
	Bytes         int64  `json:"source_bytes_in_range"`
	Duplicates    int64  `json:"source_duplicates_in_range"`
	Missing       int64  `json:"unavailable_sequences_in_range"`
	StreamChanges int64  `json:"stream_changes_in_range"`
	Cursor        int64  `json:"cursor_at_range_end"`
	Watermark     int64  `json:"high_watermark_at_range_end"`
	Prefix        string `json:"prefix_at_range_end_sha256"`
	Approval      string `json:"confirmation_sha256,omitempty"`
	Replayed      int64  `json:"already_committed_pages"`
	Applied       int64  `json:"pages_added"`
	Stored        int64  `json:"events_added"`
	Late          int64  `json:"late_before_retention"`
}

func PlanBatch(ctx context.Context, c Batch) (Plan, error) {
	if c.Approval != "" {
		return Plan{}, ErrApproval
	}
	return process(ctx, c, false, nil)
}

func Ingest(ctx context.Context, c Batch) (Plan, error) {
	if c.From <= 0 || c.Through <= 0 || !digestRE.MatchString(c.Approval) {
		return Plan{}, ErrApproval
	}
	return process(ctx, c, true, nil)
}

func readSnapshot(ctx context.Context, d *database) (Snapshot, error) {
	tx, err := d.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Snapshot{}, ErrStore
	}
	defer tx.Rollback()
	s, err := snapshot(ctx, tx)
	var fingerprints int64
	if err != nil || tx.QueryRowContext(ctx, "SELECT count(*) FROM seen").Scan(&fingerprints) != nil ||
		fingerprints != s.Retained || tx.Rollback() != nil || !d.valid() {
		return Snapshot{}, ErrStore
	}
	return s, nil
}

func process(ctx context.Context, c Batch, write bool, afterCommit func()) (Plan, error) {
	if err := ctx.Err(); err != nil {
		return Plan{}, err
	}
	root, err := directory(c.Store)
	if err != nil {
		return Plan{}, err
	}
	src, err := directory(c.Source)
	if err != nil || nested(root, src) || nested(src, root) {
		return Plan{}, ErrPath
	}
	d, err := store(ctx, root, write, true)
	if err != nil {
		return Plan{}, err
	}
	if d != nil {
		defer d.close()
	}
	s, err := connect(ctx, filepath.Join(src, ledgerName), false, false)
	if err != nil {
		return Plan{}, err
	}
	defer s.close()
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Plan{}, ErrSource
	}
	defer tx.Rollback()
	origin, available, err := bounds(ctx, tx)
	if err != nil {
		return Plan{}, err
	}
	h := initial(origin)
	if d != nil {
		state, err := readSnapshot(ctx, d)
		if err != nil {
			return Plan{}, err
		}
		h = state.Head
	}
	plan, pages, err := selected(ctx, tx, c, h, origin, available)
	if err != nil {
		return Plan{}, err
	}
	if !s.valid() {
		return Plan{}, ErrSource
	}
	// The exact prefix, selection, two local directories and retention floor
	// are bound. Do not bind the changing local cursor: a retry after a crash
	// must accept the same reviewed range and skip the committed prefix.
	confirm := commitment("ingest", struct {
		Source, Store, Origin, Prefix string
		From, Through                 int64
		Floor                         int
	}{src, root, origin, plan.Prefix, plan.From, plan.Through, h.Floor})
	if write && c.Approval != confirm {
		return Plan{}, ErrApproval
	}
	if !write {
		for _, p := range pages {
			items, err := readSegment(ctx, tx, src, origin, p)
			if err != nil {
				return Plan{}, err
			}
			if p.Number <= h.Pages {
				plan.Replayed++
				continue
			}
			for _, i := range items {
				if i.month < h.Floor {
					plan.Late++
				}
			}
		}
		if tx.Rollback() != nil || !s.valid() {
			return Plan{}, ErrSource
		}
		if d != nil {
			current, err := readSnapshot(ctx, d)
			if err != nil || current.Head != h {
				return Plan{}, ErrStore
			}
		}
		if len(pages) > 0 {
			plan.Approval = confirm
		}
		return plan, nil
	}
	plan.State = "incomplete"
	for _, p := range pages {
		if err := ctx.Err(); err != nil {
			return plan, err
		}
		items, err := readSegment(ctx, tx, src, origin, p)
		if err != nil {
			return plan, err
		}
		if !s.valid() {
			return plan, ErrSource
		}
		if p.Number <= h.Pages {
			plan.Replayed++
			continue
		}
		if d == nil {
			d, err = createStore(ctx, root, h)
			if err != nil {
				return plan, err
			}
			defer d.close()
		}
		next, err := appendPage(ctx, d, h, p, items)
		if err != nil {
			return plan, err
		}
		plan.Applied++
		plan.Stored += next.Retained - h.Retained
		plan.Late += next.Late - h.Late
		h = next
		if afterCommit != nil {
			afterCommit()
		}
	}
	if tx.Rollback() != nil || !s.valid() {
		return plan, ErrSource
	}
	if d == nil || !d.valid() || h.Pages < plan.Through || h.Pages == plan.Through && h.Prefix != plan.Prefix {
		return plan, ErrStore
	}
	plan.State = "committed"
	return plan, nil
}

type bin struct {
	hour     int64
	protocol string
}

func appendPage(ctx context.Context, d *database, h Head, p page, items []item) (Head, error) {
	if !d.valid() {
		return Head{}, ErrStore
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return Head{}, ErrStore
	}
	defer tx.Rollback()
	current, err := readHead(ctx, tx)
	if err != nil || current != h {
		return Head{}, ErrStore
	}
	if err := h.advance(p, p.changed); err != nil {
		return Head{}, err
	}
	seen, err := tx.PrepareContext(ctx, `INSERT INTO seen(ref,month) VALUES(?,?) ON CONFLICT(ref) DO NOTHING`)
	if err != nil {
		return Head{}, ErrStore
	}
	defer seen.Close()
	parts := map[int]map[bin]Counts{}
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return Head{}, err
		}
		if item.month < h.Floor {
			var conflict bool
			if tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM seen WHERE ref=?)", item.ref[:]).Scan(&conflict) != nil {
				return Head{}, ErrStore
			}
			if conflict {
				return Head{}, ErrConflict
			}
			h.Late++
			continue
		}
		res, err := seen.ExecContext(ctx, item.ref[:], item.month)
		if err != nil {
			return Head{}, ErrStore
		}
		n, err := res.RowsAffected()
		if err != nil {
			return Head{}, ErrStore
		}
		if n != 1 {
			return Head{}, ErrConflict
		}
		if parts[item.month] == nil {
			parts[item.month] = map[bin]Counts{}
		}
		k := bin{item.hour, item.protocol}
		parts[item.month][k] = parts[item.month][k].plus(item.values)
		h.Retained++
	}
	for month, values := range parts {
		if err := writePartition(ctx, tx, month, p.Number, values); err != nil {
			return Head{}, err
		}
	}
	if writeHead(ctx, tx, h) != nil || !d.sameFile() || tx.Commit() != nil {
		return Head{}, ErrStore
	}
	return h, nil
}

func writePartition(ctx context.Context, tx *sql.Tx, month int, pageNo int64, values map[bin]Counts) error {
	var exists bool
	if !validMonth(month) || tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM months WHERE month=?)", month).Scan(&exists) != nil {
		return ErrStore
	}
	if !exists {
		if _, err := tx.ExecContext(ctx, monthSchema(month)); err != nil {
			return ErrStore
		}
	}
	put, err := tx.PrepareContext(ctx, "INSERT INTO "+table(month)+" VALUES (?,?,?,?,?,?,?,?,?,?,?)")
	if err != nil {
		return ErrStore
	}
	defer put.Close()
	var count int64
	for k, v := range values {
		if _, err := put.ExecContext(ctx, k.hour, k.protocol, pageNo, v.Interactions, v.Closures, v.Low, v.Medium, v.High, v.Denied, v.Gaps, v.NoCapture); err != nil {
			return ErrStore
		}
		count += v.Interactions + v.Closures
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO months VALUES(?,?,?) ON CONFLICT(month)
		 DO UPDATE SET events=events+excluded.events, rows=rows+excluded.rows`, month, count, len(values)); err != nil {
		return ErrStore
	}
	return nil
}
