package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
)

func privateDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "private")
	if err := privatefile.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func sampleOptions(t *testing.T) Options {
	t.Helper()
	cfg := config.Defaults()
	cfg.StateDir = privateDir(t)
	cfg.AuditKey = strings.Repeat("x", 32)
	return Options{Root: cfg.StateDir, Settings: map[string]config.Config{"state": cfg}, MaxSnapshotBytes: 128 << 20}
}

func testDatabase(t *testing.T, path string, query string, args ...any) {
	t.Helper()
	if err := privatefile.WriteExclusive(path, nil); err != nil {
		t.Fatal(err)
	}
	dsn, err := sqliteutil.DSN(path, url.Values{"mode": {"rw"}})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(query, args...)
	if err = errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
}

// Test-only access for the cross-package domain test. The real journal
// depends on storage, so that test must live in package storage_test.
var (
	InspectAt     = inspect
	SampleOptions = sampleOptions
	PrivateDir    = privateDir
)

func TestStorageBudgetAndExpiry(t *testing.T) {
	opts := sampleOptions(t)
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	testDatabase(t, filepath.Join(opts.Root, "publicai-budget.db"), `
 PRAGMA user_version=1;
 CREATE TABLE budget_meta(id INTEGER PRIMARY KEY,day TEXT,high_ns INTEGER);
 INSERT INTO budget_meta VALUES(1,'2026-11-20',?1);
 CREATE TABLE budget_daily(dimension TEXT,calls INTEGER,tokens INTEGER);
 INSERT INTO budget_daily VALUES('key',10,50),('ip',10,50);
 CREATE TABLE budget_window(category TEXT,latest_ns INTEGER);
 INSERT INTO budget_window VALUES('models',?1-60000000000),('inference',?1-10000000000);`, now.Add(10*time.Second).UnixNano())
	for i := 0; i <= 1; i++ {
		r, err := inspect(t.Context(), opts, now.AddDate(0, 0, i))
		if err != nil || !r.Complete {
			t.Fatalf("incomplete public AI query: %+v, %v", r, err)
		}
		stats := r.Domains[0].Statistics
		if *stats.Buckets["models_window"].Expired != 1 || *stats.Buckets["inference_window"].Expired != int64(i) || stats.Counters["daily_calls"] != int64(10-10*i) || stats.Counters["daily_tokens"] != int64(50-50*i) || *stats.Buckets["daily_subjects"].Expired != int64(2*i) {
			t.Fatal(stats)
		}
	}
}

func TestStorageSampleBindingAndTrend(t *testing.T) {
	opts := sampleOptions(t)
	now := time.Now().UTC()
	testDatabase(t, filepath.Join(opts.Root, "operators.db"), "PRAGMA user_version=1; CREATE TABLE operators(id TEXT); CREATE TABLE operator_changes(id TEXT)")
	opts.BackupDir = privateDir(t)
	opts.Replica = filepath.Join(privateDir(t), "copy.db")
	if err := privatefile.WriteExclusive(opts.Replica, []byte("private")); err != nil {
		t.Fatal(err)
	}
	first, err := inspect(t.Context(), opts, now)
	if err != nil || first.MAC == "" || first.Replica.Files != 1 {
		t.Fatalf("first sample: %+v %v", first, err)
	}
	write := func(r Report) string {
		file := filepath.Join(privateDir(t), "report.json")
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if err := privatefile.WriteExclusive(file, raw); err != nil {
			t.Fatal(err)
		}
		return file
	}
	opts.Baseline = write(first)
	if err := privatefile.WriteExclusive(filepath.Join(opts.BackupDir, "copy.db"), make([]byte, 8192)); err != nil {
		t.Fatal(err)
	}
	later := now.Add(24 * time.Hour)
	second, err := inspect(t.Context(), opts, later)
	if err != nil || !second.Complete || second.Trend == nil || second.Trend.Window != 86400 || second.Trend.Delta != second.Copies.Allocated || second.Trend.Domains["backup/backup"] != second.Copies.Allocated {
		t.Fatal(second, err)
	}
	for _, badTime := range []time.Time{now.Add(-time.Second), now.Add(59 * time.Minute), now.Add(91 * 24 * time.Hour)} {
		if _, err := inspect(t.Context(), opts, badTime); !errors.Is(err, errBaseline) {
			t.Fatal("accepted invalid sample window", err)
		}
	}
	for _, change := range []string{"edited", "new_directory", "missing_replica", "replaced_root"} {
		changed := opts
		switch change {
		case "edited":
			first.Total.Allocated++
			changed.Baseline = write(first)
		case "new_directory":
			changed.BackupDir = privateDir(t)
		case "missing_replica":
			changed.Replica = ""
		case "replaced_root":
			changed.Root = privateDir(t)
			testDatabase(t, filepath.Join(changed.Root, "operators.db"), "PRAGMA user_version=1; CREATE TABLE operators(id TEXT); CREATE TABLE operator_changes(id TEXT)")
		}
		if _, err := inspect(t.Context(), changed, later); !errors.Is(err, errBaseline) {
			t.Fatal("accepted mismatched baseline", change, err)
		}
	}
	if p := project(20, 110, 10, 86400); p.Days == nil || *p.Days != 5 {
		t.Fatal(p)
	}
	if p := project(-10, 110, 10, 86400); p.Days != nil {
		t.Fatal(p)
	}
	if p := project(0, 9, 10, 86400); p.Days == nil || *p.Days != 0 {
		t.Fatal(p)
	}
}

func TestStorageUnsupportedSchemaAndMissingData(t *testing.T) {
	opts := sampleOptions(t)
	r, err := Inspect(t.Context(), opts)
	if err != nil || r.Complete || r.MAC != "" {
		t.Fatal(r, err)
	}
	testDatabase(t, filepath.Join(opts.Root, "operators.db"), "PRAGMA user_version=99")
	if err := privatefile.WriteExclusive(filepath.Join(opts.Root, "control.db"), []byte("invalid sqlite")); err != nil {
		t.Fatal(err)
	}
	if err := privatefile.WriteExclusive(filepath.Join(opts.Root, "trials.db-wal"), []byte("orphan")); err != nil {
		t.Fatal(err)
	}
	r, err = Inspect(t.Context(), opts)
	if err != nil || r.Complete || len(r.Domains) != 3 || r.MAC != "" {
		t.Fatal(r, err)
	}
	for _, d := range r.Domains {
		if d.Statistics != nil || d.Status == "ok" {
			t.Fatal(d)
		}
	}
	if err := os.Symlink(opts.Root, filepath.Join(opts.Root, "unsafe")); err == nil {
		if _, err := Inspect(t.Context(), opts); !errors.Is(err, ErrUnsafe) {
			t.Fatal("symlink accepted")
		}
	}
}
