// Package analytics maintains a local, secondary store of aggregates derived
// from approved ECS export pages. It never opens a control database.
package analytics

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/storage"
	_ "modernc.org/sqlite"
)

const (
	storeName  = "analytics.db"
	ledgerName = "siem-export.db"
	maxPages   = 1_000_000
	maxBatch   = 1024
	maxInput   = 1 << 30
	epochMonth = 197001
	lastMonth  = 209912
	archiveID  = 0x53414e31 // SAN1, separate from all other Sahara SQLite files.
)

var (
	ErrPath      = errors.New("choose separate private local directories, with an empty or existing analytics store and no linked files")
	ErrSource    = errors.New("ECS export unavailable, inconsistent, changed, or pending. Stop export writes and verify the approved local directory")
	ErrStore     = errors.New("analytics store unavailable, busy, changed or inconsistent. Check private storage and retry the original approved range after interruption")
	ErrApproval  = errors.New("confirmation differs from the current plan. Review the exact page range, origin and retention floor")
	ErrConflict  = errors.New("source history, event identity or approved page conflicts with this store. Preserve both inputs for review")
	ErrBounds    = errors.New("select a contiguous available batch of at most 1024 pages and 1 GiB from a ledger with at most 1000000 pages")
	ErrRange     = errors.New("choose an explicit UTC date range within 1970..2099 (exclusive upper bound), supported bucket and protocol")
	ErrRetention = errors.New("choose the first UTC day of a month after the retained lower bound, no later than the current month")
	digestRE     = regexp.MustCompile("^[a-f0-9]{64}$")
)

func hash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// All callers use bounded structs containing only scalar values or arrays.
func commitment(domain string, value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return hash(append([]byte("sahara-analytics-v1:"+domain+"\n"), data...))
}

func directory(path string) (string, error) {
	clean, err := storage.CanonicalDirectory(path)
	if err != nil || strings.HasPrefix(filepath.ToSlash(clean), "//") {
		return "", ErrPath
	}
	return clean, nil
}

func nested(outer, inner string) bool {
	rel, err := filepath.Rel(outer, inner)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// Keep the original read-only handle until SQLite has closed. A source ledger
// must be a cold, rollback-mode export. Never open WAL in read-only mode: it
// can still create shared memory or update sidecars.
type database struct {
	*sql.DB
	path   string
	info   os.FileInfo
	source bool
}

// On POSIX an independent close(2) on the same inode can release SQLite's
// process-wide locks. Share the raw header handle across simultaneous users
// in this process, and only release it after the last database has closed.
type headerHandle struct {
	file  *os.File
	users int
}

var handles = struct {
	sync.Mutex
	byPath map[string]*headerHandle
}{byPath: make(map[string]*headerHandle)}

func acquire(path string) (*os.File, error) {
	handles.Lock()
	defer handles.Unlock()
	if h := handles.byPath[path]; h != nil {
		h.users++
		return h.file, nil
	}
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return nil, err
	}
	handles.byPath[path] = &headerHandle{f, 1}
	return f, nil
}
func release(path string) {
	handles.Lock()
	defer handles.Unlock()
	h := handles.byPath[path]
	h.users--
	if h.users == 0 {
		delete(handles.byPath, path)
		_ = h.file.Close()
	}
}

func (d *database) close() {
	if d == nil {
		return
	}
	_ = d.DB.Close()
	release(d.path)
}

func sidecars(path string, source bool) bool {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		name := path + suffix
		if _, err := os.Lstat(name); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if source || suffix != "-journal" {
			return false
		}
		f, err := storage.OpenPrivate(name)
		if err != nil {
			if _, e := os.Lstat(name); errors.Is(e, os.ErrNotExist) {
				continue
			}
			return false
		}
		_ = f.Close()
	}
	return true
}

func (d *database) valid() bool {
	return d.sameFile() && sidecars(d.path, d.source)
}

func (d *database) sameFile() bool {
	if privatefile.CheckDirectory(filepath.Dir(d.path)) != nil {
		return false
	}
	now, err := privatefile.StatRegular(d.path)
	return err == nil && os.SameFile(d.info, now) && (!d.source || now.Size() == d.info.Size() && now.ModTime().Equal(d.info.ModTime()))
}

func connect(ctx context.Context, path string, writable, create bool) (*database, error) {
	source := filepath.Base(path) == ledgerName
	bad := ErrStore
	if source {
		bad = ErrSource
		if writable || create {
			return nil, bad
		}
	}
	if !sidecars(path, source) {
		return nil, bad
	}
	if create && privatefile.WriteExclusive(path, nil) != nil {
		return nil, ErrStore
	}
	f, err := acquire(path)
	if err != nil {
		return nil, bad
	}
	info, err := f.Stat()
	if err != nil {
		release(path)
		return nil, bad
	}
	if !create {
		var header [20]byte
		if _, err := f.ReadAt(header[:], 0); err != nil || string(header[:16]) != "SQLite format 3\x00" || header[18] != 1 || header[19] != 1 {
			release(path)
			return nil, bad
		}
	}
	opt := url.Values{"mode": {"ro"}, "_pragma": {"trusted_schema(OFF)", "busy_timeout(2000)", "cache_size(-2048)", "temp_store(MEMORY)"}}
	if writable {
		opt.Set("mode", "rw")
		opt.Set("_txlock", "immediate")
		opt.Add("_pragma", "synchronous(FULL)")
		opt.Add("_pragma", "secure_delete(ON)")
	} else {
		opt.Add("_pragma", "query_only(ON)")
	}
	dsn, err := sqliteutil.DSN(path, opt)
	if err != nil {
		release(path)
		return nil, bad
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		release(path)
		return nil, bad
	}
	db.SetMaxOpenConns(1)
	d := &database{db, path, info, source}
	if db.PingContext(ctx) != nil || !d.valid() {
		d.close()
		return nil, bad
	}
	return d, nil
}

// A closed schema prevents a maintenance write from running unexpected
// triggers or targeting a similarly named database. Only validated month
// codes enter the dynamic SQL below.
var fixed = []struct{ name, statement string }{
	{"head", `CREATE TABLE head(id INTEGER PRIMARY KEY CHECK(id=1), body BLOB NOT NULL, digest TEXT NOT NULL) STRICT`},
	{"months", `CREATE TABLE months(month INTEGER PRIMARY KEY, events INTEGER NOT NULL CHECK(events>0), rows INTEGER NOT NULL CHECK(rows>0)) STRICT`},
	{"seen", `CREATE TABLE seen(ref BLOB PRIMARY KEY CHECK(length(ref)=32), month INTEGER NOT NULL) STRICT, WITHOUT ROWID`},
	{"seen_month", `CREATE INDEX seen_month ON seen(month)`},
}

func table(month int) string { return fmt.Sprintf("m%06d", month) }
func monthSchema(month int) string {
	return "CREATE TABLE " + table(month) + `(
	 hour INTEGER NOT NULL, protocol TEXT NOT NULL, page INTEGER NOT NULL,
	 interactions INTEGER NOT NULL, closures INTEGER NOT NULL,
	 low INTEGER NOT NULL, medium INTEGER NOT NULL, high INTEGER NOT NULL, denied INTEGER NOT NULL,
	 gaps INTEGER NOT NULL, no_capture INTEGER NOT NULL, PRIMARY KEY(hour, protocol, page)
	) STRICT, WITHOUT ROWID`
}
func monthKey(t time.Time) int  { return t.Year()*100 + int(t.Month()) }
func validMonth(m int) bool     { return m >= epochMonth && m <= lastMonth && m%100 >= 1 && m%100 <= 12 }
func monthTime(m int) time.Time { return time.Date(m/100, time.Month(m%100), 1, 0, 0, 0, 0, time.UTC) }

type Head struct {
	Version       int    `json:"schema_version"`
	Origin        string `json:"origin_sha256"`
	Prefix        string `json:"source_prefix_sha256"`
	Pages         int64  `json:"committed_pages"`
	Cursor        int64  `json:"cursor"`
	Watermark     int64  `json:"high_watermark"`
	Events        int64  `json:"source_events"`
	Duplicates    int64  `json:"source_duplicates"`
	Missing       int64  `json:"unavailable_sequences"`
	StreamChanges int64  `json:"stream_changes"`
	Floor         int    `json:"retain_from_utc_month"`
	Retired       int64  `json:"retired_events"`
	Late          int64  `json:"late_before_retention"`
	Retained      int64  `json:"retained_events"`
}

func initial(origin string) Head {
	return Head{Version: 1, Origin: origin, Prefix: commitment("origin", origin), Floor: epochMonth}
}
func (h Head) valid() bool {
	return h.Version == 1 && digestRE.MatchString(h.Origin) && digestRE.MatchString(h.Prefix) &&
		h.Pages >= 0 && h.Pages <= maxPages && h.Cursor >= 0 && h.Watermark >= h.Cursor &&
		h.Events >= 0 && h.Events <= h.Pages*500 && h.Duplicates >= 0 && h.Duplicates <= h.Pages*500-h.Events &&
		h.Missing >= 0 && h.StreamChanges >= 0 && h.StreamChanges <= h.Pages && validMonth(h.Floor) &&
		h.Retired >= 0 && h.Retired <= h.Events && h.Late >= 0 && h.Late <= h.Events-h.Retired && h.Retained == h.Events-h.Retired-h.Late
}
func writeHead(ctx context.Context, tx *sql.Tx, h Head) error {
	if !h.valid() {
		return ErrStore
	}
	data, _ := json.Marshal(h)
	_, err := tx.ExecContext(ctx, `INSERT INTO head VALUES(1,?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body,digest=excluded.digest`, data, hash(data))
	if err != nil {
		return ErrStore
	}
	return nil
}
func readHead(ctx context.Context, tx *sql.Tx) (Head, error) {
	var v, id int
	var h Head
	var raw []byte
	var sha string
	if tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&id) != nil || id != archiveID ||
		tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v) != nil || v != 1 ||
		tx.QueryRowContext(ctx, "SELECT body,digest FROM head WHERE id=1 AND length(body)<=2048 AND length(digest)=64").Scan(&raw, &sha) != nil ||
		hash(raw) != sha || json.Unmarshal(raw, &h) != nil || !h.valid() {
		return Head{}, ErrStore
	}
	encoded, _ := json.Marshal(h)
	if !bytes.Equal(encoded, raw) {
		return Head{}, ErrStore
	}
	return h, nil
}

type Month struct {
	Month  int   `json:"utc_month"`
	Events int64 `json:"events"`
	Rows   int64 `json:"aggregate_rows"`
}
type Snapshot struct {
	Head
	Months []Month `json:"partitions"`
}

// This catalogue is bounded by the number of calendar months, never the
// event count. Queries visit aggregate rows only in selected partitions.
func snapshot(ctx context.Context, tx *sql.Tx) (Snapshot, error) {
	h, err := readHead(ctx, tx)
	if err != nil {
		return Snapshot{}, err
	}
	s := Snapshot{Head: h, Months: []Month{}}
	expected := make(map[string]string)
	for _, o := range fixed {
		expected[o.name] = o.statement
	}
	rows, err := tx.QueryContext(ctx, "SELECT month,events,rows FROM months ORDER BY month LIMIT 1561")
	if err != nil {
		return Snapshot{}, ErrStore
	}
	defer rows.Close()
	var total int64
	for rows.Next() {
		var m Month
		if rows.Scan(&m.Month, &m.Events, &m.Rows) != nil || !validMonth(m.Month) || m.Month < h.Floor ||
			m.Events <= 0 || m.Events > h.Retained-total || m.Rows <= 0 || m.Rows > m.Events {
			return Snapshot{}, ErrStore
		}
		total += m.Events
		s.Months = append(s.Months, m)
		expected[table(m.Month)] = monthSchema(m.Month)
	}
	if rows.Err() != nil || total != h.Retained {
		return Snapshot{}, ErrStore
	}
	defs, err := tx.QueryContext(ctx, "SELECT name,sql FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*' AND length(name)<=64 AND length(sql)<=4096")
	if err != nil {
		return Snapshot{}, ErrStore
	}
	defer defs.Close()
	var seen int
	for defs.Next() {
		var name, q string
		if defs.Scan(&name, &q) != nil || expected[name] != q || q == "" {
			return Snapshot{}, ErrStore
		}
		delete(expected, name)
		seen++
	}
	var n int
	if defs.Err() != nil || len(expected) != 0 || tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*'").Scan(&n) != nil || n != seen {
		return Snapshot{}, ErrStore
	}
	return s, nil
}

func createStore(ctx context.Context, dir string, h Head) (*database, error) {
	d, err := connect(ctx, filepath.Join(dir, storeName), true, true)
	if err != nil {
		return nil, err
	}
	err = func() error {
		tx, err := d.BeginTx(ctx, nil)
		if err != nil {
			return ErrStore
		}
		defer tx.Rollback()
		for _, obj := range fixed {
			if _, err := tx.ExecContext(ctx, obj.statement); err != nil {
				return ErrStore
			}
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=1", archiveID)); err != nil {
			return ErrStore
		}
		if writeHead(ctx, tx, h) != nil || tx.Commit() != nil {
			return ErrStore
		}
		return nil
	}()
	if err != nil {
		d.close()
		return nil, err
	}
	return d, nil
}

func store(ctx context.Context, dir string, write, allowEmpty bool) (*database, error) {
	fd, err := os.Open(dir)
	if err != nil {
		return nil, ErrPath
	}
	names, err := fd.Readdirnames(3)
	fd.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, ErrPath
	}
	if len(names) == 0 && allowEmpty {
		return nil, nil
	}
	found := false
	for _, name := range names {
		switch name {
		case storeName:
			found = true
		case storeName + "-journal":
		default:
			return nil, ErrPath
		}
	}
	if !found {
		return nil, ErrStore
	}
	return connect(ctx, filepath.Join(dir, storeName), write, false)
}
