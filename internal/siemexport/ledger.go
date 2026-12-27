package siemexport

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/siem"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

const (
	ledgerName      = "siem-export.db"
	maxSegmentBytes = 8 << 20
	schema          = `
CREATE TABLE destination(id INTEGER PRIMARY KEY CHECK(id=1), origin TEXT NOT NULL, format TEXT NOT NULL) STRICT;
CREATE TABLE seen(event_id TEXT PRIMARY KEY) STRICT, WITHOUT ROWID;
CREATE TABLE pages(
 id INTEGER PRIMARY KEY, stream TEXT NOT NULL, start INTEGER NOT NULL, cursor INTEGER NOT NULL,
 watermark INTEGER NOT NULL, added INTEGER NOT NULL, duplicates INTEGER NOT NULL, missing INTEGER NOT NULL,
 size INTEGER NOT NULL, digest TEXT NOT NULL, gaps TEXT NOT NULL, accepted_at TEXT NOT NULL,
 pending BLOB
) STRICT;
CREATE UNIQUE INDEX one_pending ON pages((1)) WHERE pending IS NOT NULL;
PRAGMA user_version=1;`
)

var (
	errLocal    = errors.New("SIEM export directory, ledger or segment is unavailable or inconsistent")
	errMismatch = errors.New("SIEM directory already bound to another center or format")
	errCapacity = errors.New("SIEM output byte limit reached")
)

type ledger struct {
	db   *sql.DB
	dir  string
	info os.FileInfo
}

func (l *ledger) available() bool {
	info, err := privatefile.StatRegular(filepath.Join(l.dir, ledgerName))
	return err == nil && os.SameFile(info, l.info) && privatefile.CheckDirectory(l.dir) == nil
}

func openLedger(ctx context.Context, dir, source, format string, readOnly bool) (*ledger, error) {
	if !readOnly && source != "" && privatefile.MkdirAll(dir) != nil || privatefile.CheckDirectory(dir) != nil {
		return nil, errLocal
	}
	path := filepath.Join(dir, ledgerName)
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		if _, err := privatefile.StatRegular(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, errLocal
		}
	}
	created := false
	if _, err := privatefile.StatRegular(path); err != nil {
		if readOnly || source == "" || !errors.Is(err, os.ErrNotExist) {
			return nil, errLocal
		}
		items, err := os.ReadDir(dir)
		if err != nil || len(items) != 0 {
			return nil, errLocal
		}
		if privatefile.WriteExclusive(path, nil) != nil {
			return nil, errLocal
		}
		created = true
	}
	info, err := privatefile.StatRegular(path)
	if err != nil {
		return nil, errLocal
	}
	q := url.Values{"mode": {"rw"}, "_txlock": {"immediate"}, "_pragma": {"busy_timeout(1500)", "trusted_schema(OFF)", "synchronous(FULL)", "secure_delete(ON)"}}
	if readOnly {
		q.Set("mode", "ro")
		q.Del("_txlock")
	}
	dsn, err := sqliteutil.DSN(path, q)
	if err != nil {
		return nil, errLocal
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, errLocal
	}
	db.SetMaxOpenConns(1)
	l := &ledger{db: db, dir: dir, info: info}
	if err := l.init(ctx, created, source, format); err != nil {
		_ = db.Close()
		return nil, err
	}
	return l, nil
}

func (l *ledger) init(ctx context.Context, created bool, source, format string) error {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return errLocal
	}
	defer tx.Rollback()
	if created {
		if _, err := tx.ExecContext(ctx, schema); err != nil {
			return errLocal
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO destination VALUES(1,?,?)", source, format); err != nil {
			return errLocal
		}
	}
	var version int
	var bound, kind, check string
	if tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version) != nil || version != 1 ||
		tx.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&check) != nil || check != "ok" ||
		tx.QueryRowContext(ctx, "SELECT origin,format FROM destination WHERE id=1").Scan(&bound, &kind) != nil ||
		!validFormat(kind) || !digestPattern.MatchString(bound) {
		return errLocal
	}
	if source != "" && (source != bound || format != kind) {
		return errMismatch
	}
	if tx.Commit() != nil {
		return errLocal
	}
	return nil
}

func segmentName(n int64) string { return fmt.Sprintf("part-%016d.ndjson", n) }

type Range struct {
	From    int64 `json:"from"`
	Through int64 `json:"through"`
}

func gaps(p siem.Page, after int64) []Range {
	result := []Range{}
	for _, e := range p.Events {
		if e.Event.Sequence-after > 1 {
			result = append(result, Range{after + 1, e.Event.Sequence - 1})
		}
		after = e.Event.Sequence
	}
	if p.NextCursor > after {
		result = append(result, Range{after + 1, p.NextCursor})
	}
	return result
}

func encode(out *json.Encoder, format string, event siem.Event) error {
	switch format {
	case "elastic":
		// Each document has its own action line. Re-imports use the same ID.
		if err := out.Encode(map[string]any{"index": map[string]string{"_index": "sahara-events", "_id": event.Event.ID}}); err != nil {
			return err
		}
	case "splunk":
		return out.Encode(map[string]any{"sourcetype": "sahara:ecs", "source": "sahara", "time": float64(event.Timestamp.UnixMilli()) / 1000, "event": event})
	}
	return out.Encode(event)
}

// Persist the exact payload alongside the new IDs. Readers cannot observe
// this page as committed until publication has also succeeded. The expected
// page number fences concurrent workers that read an older cursor.
func (l *ledger) stage(ctx context.Context, prev int64, after int64, p siem.Page, format string, maxBytes int64) error {
	if !l.available() {
		return errLocal
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return errLocal
	}
	defer tx.Rollback()
	var last, used, pending int64
	if tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(id),0),COALESCE(SUM(size),0),count(pending) FROM pages").Scan(&last, &used, &pending) != nil ||
		last != prev || pending != 0 {
		return errLocal
	}
	var buf bytes.Buffer
	out := json.NewEncoder(&buf)
	insert, err := tx.PrepareContext(ctx, "INSERT INTO seen VALUES(?) ON CONFLICT(event_id) DO NOTHING")
	if err != nil {
		return errLocal
	}
	defer insert.Close()
	added := 0
	for _, event := range p.Events {
		r, err := insert.ExecContext(ctx, event.Event.ID)
		if err != nil {
			return errLocal
		}
		n, err := r.RowsAffected()
		if err != nil {
			return errLocal
		}
		if n == 0 {
			continue
		}
		if encode(out, format, event) != nil || buf.Len() > maxSegmentBytes {
			return errResponse
		}
		added++
	}
	if int64(buf.Len()) > maxBytes-used {
		return errCapacity
	}
	missing, _ := json.Marshal(gaps(p, after))
	var payload []byte
	if added > 0 {
		payload = buf.Bytes()
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO pages VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		prev+1, p.StreamID, after, p.NextCursor, p.HighWatermark, added, len(p.Events)-added, p.Missing,
		len(payload), digest(payload), string(missing), time.Now().UTC().Format(time.RFC3339Nano), payload)
	if err != nil || tx.Commit() != nil {
		return errLocal
	}
	return nil
}

// Finish an interrupted publication before fetching another page. Linking a
// flushed private file prevents a partial segment from acquiring its final
// name. A crash after linking is recovered by checking the original digest.
func (l *ledger) publish(ctx context.Context) error {
	if !l.available() {
		return errLocal
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return errLocal
	}
	defer tx.Rollback()
	var n, size int64
	var checksum string
	var payload []byte
	err = tx.QueryRowContext(ctx, "SELECT id,size,digest,pending FROM pages WHERE pending IS NOT NULL").Scan(&n, &size, &checksum, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil || n <= 0 || size <= 0 || size > maxSegmentBytes || int64(len(payload)) != size || digest(payload) != checksum ||
		privatefile.CheckDirectory(l.dir) != nil {
		return errLocal
	}
	dest := filepath.Join(l.dir, segmentName(n))
	if _, err := os.Lstat(dest); errors.Is(err, os.ErrNotExist) {
		tmp := filepath.Join(l.dir, ".stage-"+uuid.NewString())
		if privatefile.WriteExclusive(tmp, payload) != nil {
			return errLocal
		}
		defer os.Remove(tmp)
		if privatefile.Publish(tmp, dest) != nil {
			return errLocal
		}
	}
	raw, err := readPrivate(dest, size)
	if err != nil || digest(raw) != checksum {
		return errLocal
	}
	if _, err = tx.ExecContext(ctx, "UPDATE pages SET pending=NULL WHERE id=?", n); err != nil || tx.Commit() != nil {
		return errLocal
	}
	return nil
}
