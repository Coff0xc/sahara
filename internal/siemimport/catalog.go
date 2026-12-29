package siemimport

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const MaxPage = 100

var ErrNotFound = errors.New("external observation not found")

func Exists(dir string) (bool, error) {
	_, err := os.Lstat(filepath.Join(dir, ledgerFile))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

type SourcePage struct {
	Version int      `json:"schema_version"`
	Items   []Source `json:"items"`
	Next    string   `json:"next,omitempty"`
}

type RecordPage struct {
	Version int     `json:"schema_version"`
	Source  string  `json:"source_id"`
	Items   []Event `json:"items"`
	Next    int64   `json:"next,omitempty"`
}

type Reference struct {
	Version     int        `json:"schema_version"`
	Source      string     `json:"source_id"`
	ID          string     `json:"event_id"`
	Sequence    int64      `json:"sequence"`
	State       string     `json:"state"`
	Receipt     Receipt    `json:"receipt"`
	Observation *Event     `json:"observation,omitempty"`
	RetiredAt   *time.Time `json:"retired_at,omitempty"`
}

func Sources(ctx context.Context, dir, after string, limit int) (SourcePage, error) {
	out := SourcePage{Version: Version, Items: []Source{}}
	if after != "" && !validID(after) || limit < 1 || limit > MaxPage {
		return out, ErrInput
	}
	ok, err := Exists(dir)
	if err != nil || !ok {
		return out, err
	}
	db, err := open(ctx, dir, false)
	if err != nil {
		return out, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return out, ErrLedger
	}
	defer tx.Rollback()
	extra := ""
	if hasSupplements(ctx, tx) {
		extra = " + (SELECT COALESCE(sum(through_seq-first_seq+1),0) FROM supplements WHERE source=sources.id)"
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,authorization,cursor,
        (SELECT COALESCE(sum(accepted),0) FROM batches WHERE source=sources.id)`+extra+`,
        (SELECT count(*) FROM records WHERE source=sources.id)
        FROM sources WHERE id>? ORDER BY id LIMIT ?`, after, limit+1)
	if err != nil {
		return out, ErrLedger
	}
	defer rows.Close()
	for rows.Next() {
		var s Source
		if rows.Scan(&s.ID, &s.Authorization, &s.Through, &s.Accepted, &s.Retained) != nil || !validID(s.ID) || !validID(s.Authorization) ||
			s.Through < 0 || s.Through > maxSequence || s.Accepted < 0 || s.Accepted > s.Through || s.Retained < 0 || s.Retained > s.Accepted {
			return out, ErrLedger
		}
		s.Missing = s.Through - s.Accepted
		s.Pruned = s.Accepted - s.Retained
		if len(out.Items) == limit {
			out.Next = out.Items[len(out.Items)-1].ID
			break
		}
		out.Items = append(out.Items, s)
	}
	if rows.Err() != nil {
		return out, ErrLedger
	}
	if err := rows.Close(); err != nil {
		return out, ErrLedger
	}
	retired, err := hasRetired(ctx, tx)
	if err != nil {
		return out, ErrLedger
	}
	for _, s := range out.Items {
		var count int64
		if retired && tx.QueryRowContext(ctx, "SELECT count(*) FROM retired_records WHERE source=?", s.ID).Scan(&count) != nil || count != s.Pruned {
			return out, ErrLedger
		}
	}
	return out, nil
}

func Records(ctx context.Context, dir, source string, after int64, limit int) (RecordPage, error) {
	out := RecordPage{Version: Version, Source: source, Items: []Event{}}
	if !validID(source) || after < 0 || after > maxSequence || limit < 1 || limit > MaxPage {
		return out, ErrInput
	}
	exists, err := Exists(dir)
	if err != nil {
		return out, err
	}
	if !exists {
		return out, ErrNotFound
	}
	db, err := open(ctx, dir, false)
	if err != nil {
		return out, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return out, ErrLedger
	}
	defer tx.Rollback()
	var found bool
	if tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sources WHERE id=?)", source).Scan(&found) != nil {
		return out, ErrLedger
	}
	if !found {
		return out, ErrNotFound
	}
	rows, err := tx.QueryContext(ctx, "SELECT id,sequence,observed,protocol,outcome FROM records WHERE source=? AND sequence>? ORDER BY sequence LIMIT ?", source, after, limit+1)
	if err != nil {
		return out, ErrLedger
	}
	defer rows.Close()
	for rows.Next() {
		var e Event
		var stamp string
		if rows.Scan(&e.ID, &e.Sequence, &stamp, &e.Protocol, &e.Outcome) != nil {
			return out, ErrLedger
		}
		e.Observed, err = time.Parse(time.RFC3339Nano, stamp)
		if err != nil || !validEvent(e) {
			return out, ErrLedger
		}
		if len(out.Items) == limit {
			out.Next = out.Items[len(out.Items)-1].Sequence
			break
		}
		out.Items = append(out.Items, e)
	}
	if rows.Err() != nil {
		return out, ErrLedger
	}
	return out, nil
}

func Lookup(ctx context.Context, dir, source, id string) (Reference, error) {
	out := Reference{Version: Version, Source: source, ID: id}
	if !validID(source) || !validID(id) {
		return out, ErrInput
	}
	exists, err := Exists(dir)
	if err != nil {
		return out, err
	}
	if !exists {
		return out, ErrNotFound
	}
	db, err := open(ctx, dir, false)
	if err != nil {
		return out, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return out, ErrLedger
	}
	defer tx.Rollback()
	e := Event{ID: id}
	var stamp string
	err = tx.QueryRowContext(ctx, "SELECT sequence,observed,protocol,outcome FROM records WHERE source=? AND id=?", source, id).Scan(&e.Sequence, &stamp, &e.Protocol, &e.Outcome)
	if err == nil {
		e.Observed, err = time.Parse(time.RFC3339Nano, stamp)
		if err != nil || !validEvent(e) {
			return out, ErrLedger
		}
		out.Observation = &e
		out.Sequence = e.Sequence
		out.State = "retained"
	} else if errors.Is(err, sql.ErrNoRows) {
		retired, err := hasRetired(ctx, tx)
		if err != nil {
			return out, ErrLedger
		}
		if !retired {
			return out, ErrNotFound
		}
		err = tx.QueryRowContext(ctx, "SELECT sequence,retired_at FROM retired_records WHERE source=? AND id=?", source, id).Scan(&out.Sequence, &stamp)
		if errors.Is(err, sql.ErrNoRows) {
			return out, ErrNotFound
		}
		if err != nil {
			return out, ErrLedger
		}
		when, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			return out, ErrLedger
		}
		out.RetiredAt = &when
		out.State = "retention_pruned"
	} else {
		return out, ErrLedger
	}
	r := Receipt{Version: Version, Source: source}
	if err := tx.QueryRowContext(ctx, `SELECT s.authorization,b.first_seq,b.through_seq,b.accepted,b.digest,b.accepted_at
        FROM batches b JOIN sources s ON s.id=b.source
        WHERE b.source=? AND b.first_seq<=? AND b.through_seq>=?`, source, out.Sequence, out.Sequence).Scan(&r.Authorization, &r.First, &r.Through, &r.Accepted, &r.SHA256, &stamp); err != nil {
		return out, ErrLedger
	}
	if hasSupplements(ctx, tx) {
		var first, through int64
		var digest, when string
		err := tx.QueryRowContext(ctx, "SELECT first_seq,through_seq,digest,accepted_at FROM supplements WHERE source=? AND ? BETWEEN first_seq AND through_seq AND parent_digest=?", source, out.Sequence, r.SHA256).Scan(&first, &through, &digest, &when)
		if err == nil {
			if first < r.First || through > r.Through || through-first >= maxRecords {
				return out, ErrLedger
			}
			r.Parent, r.First, r.Through, r.Accepted, r.SHA256, stamp = r.SHA256, first, through, int(through-first+1), digest, when
		} else if !errors.Is(err, sql.ErrNoRows) {
			return out, ErrLedger
		}
	}
	r.AcceptedAt, err = time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return out, ErrLedger
	}
	r.Missing = r.Through - r.First + 1 - int64(r.Accepted)
	if out.State == "retained" {
		b, err := batchRecords(ctx, tx, r)
		if err != nil || len(b.Events) != r.Accepted || !digestMatches(b, r.SHA256) {
			return out, ErrLedger
		}
		r.Verification = "retained_digest_verified"
	} else {
		var retained int
		if tx.QueryRowContext(ctx, "SELECT count(*) FROM retired_records WHERE "+receiptScope(ctx, tx, "retired_records", r), r.Source, r.First, r.Through).Scan(&r.Pruned) != nil ||
			tx.QueryRowContext(ctx, "SELECT count(*) FROM records WHERE "+receiptScope(ctx, tx, "records", r), r.Source, r.First, r.Through).Scan(&retained) != nil ||
			r.Pruned != r.Accepted || retained != 0 {
			return out, ErrLedger
		}
		r.Verification = "records_pruned"
	}
	out.Receipt = r
	return out, nil
}
