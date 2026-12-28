package app

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/analytics"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/siem"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
)

func TestAnalyticsCLI(t *testing.T) {
	root := t.TempDir()
	src, err := privatefile.MkdirTemp(root, "source-")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := privatefile.MkdirTemp(root, "archive-")
	if err != nil {
		t.Fatal(err)
	}
	// Synthetic single-page, already authorized local export. No listener,
	// authentication or network operation is used by this CLI test.
	const ref = "62000000-0000-4000-8000-000000000001"
	ev := siem.FromRecord(siem.Record{ID: ref, Created: 1706745599, Sequence: 1, Protocol: "http", Action: "status"}, nil, nil)
	line, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	line = append(line, '\n')
	path := filepath.Join(src, "siem-export.db")
	if privatefile.WriteExclusive(path, nil) != nil || privatefile.WriteExclusive(filepath.Join(src, "part-0000000000000001.ndjson"), line) != nil {
		t.Fatal("fixture")
	}
	dsn, err := sqliteutil.DSN(path, url.Values{"mode": {"rw"}})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version=1;
	CREATE TABLE destination(id INTEGER PRIMARY KEY,origin TEXT,format TEXT);
	CREATE TABLE pages(id INTEGER PRIMARY KEY,stream TEXT,start INTEGER,cursor INTEGER,watermark INTEGER,added INTEGER,
	duplicates INTEGER,missing INTEGER,size INTEGER,digest TEXT,gaps TEXT,accepted_at TEXT,pending BLOB);
	CREATE TABLE seen(event_id TEXT PRIMARY KEY);
	INSERT INTO destination VALUES(1,lower(hex(zeroblob(32))),'ecs');`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO seen VALUES(?)", ref); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO pages VALUES(1,'61000000-0000-4000-8000-000000000002',0,1,1,1,0,0,?,?,'[]','2024-02-10T00:00:00Z',NULL)`, len(line), fmt.Sprintf("%x", sha256.Sum256(line))); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	run := func(dest any, args ...string) {
		t.Helper()
		var out, logs bytes.Buffer
		if err := Run(t.Context(), append([]string{"analytics"}, args...), &out, &logs); err != nil {
			t.Fatal(err)
		}
		if logs.Len() != 0 || strings.Contains(out.String(), ref) || strings.Contains(out.String(), "archive-") || strings.Contains(out.String(), "source-") || json.Unmarshal(out.Bytes(), dest) != nil {
			t.Fatal("invalid or identifying output")
		}
	}
	var plan analytics.Plan
	run(&plan, "plan", "--source", src, "--store", dir)
	if plan.From != 1 || plan.Through != 1 || len(plan.Approval) != 64 {
		t.Fatal("plan")
	}
	var applied analytics.Plan
	run(&applied, "ingest", "--source", src, "--store", dir, "--from-page", "1", "--through-page", "1", "--approve-sha256", plan.Approval)
	if applied.Stored != 1 || applied.State != "committed" {
		t.Fatal("ingest")
	}
	var q analytics.Result
	run(&q, "query", "--store", dir, "--from", "2024-01-31", "--to", "2024-02-02", "--protocol", "http")
	if q.Observed == nil || q.Observed.Records != 1 || q.EmptyBuckets != 1 || q.Observed.Unassessed != 1 {
		t.Fatal("query")
	}
	var keep analytics.Retirement
	run(&keep, "retain", "--store", dir, "--before", "2024-02-01")
	if keep.Events != 1 || keep.Remaining != 0 || keep.Approval == "" {
		t.Fatal("retention plan")
	}
	var retired analytics.Retirement
	run(&retired, "retain", "--store", dir, "--before", "2024-02-01", "--approve-sha256", keep.Approval)
	var result analytics.Snapshot
	run(&result, "status", "--store", dir)
	if retired.State != "retention_applied" || result.Retained != 0 || result.Retired != 1 || len(result.Months) != 0 {
		t.Fatal("retained state")
	}
	data, err := os.ReadFile(filepath.Join(src, "part-0000000000000001.ndjson"))
	if err != nil || !bytes.Equal(data, line) {
		t.Fatal("source modified")
	}
}

func TestAnalyticsCLIPathIsolation(t *testing.T) {
	root := t.TempDir()
	makeDir := func(parent, name string) string {
		t.Helper()
		path := filepath.Join(parent, name)
		if err := privatefile.Mkdir(path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	site := makeDir(root, "site")
	inside := makeDir(site, "inside")
	sibling := makeDir(root, "statistics")
	source := makeDir(root, "export")
	for _, name := range []string{"site.json", "role.lock"} {
		if err := privatefile.WriteExclusive(filepath.Join(site, name), []byte("synthetic")); err != nil {
			t.Fatal(err)
		}
	}
	if analyticsDirectory(inside, true) || !analyticsDirectory(sibling, true) || !analyticsDirectory(source, false) {
		t.Fatal("mixed site and sibling boundaries")
	}
	for _, cmd := range [][]string{
		{"ingest", "--source", source, "--store", inside, "--from-page", "1", "--through-page", "1", "--approve-sha256", strings.Repeat("a", 64)},
		{"retain", "--store", inside, "--before", "2024-02-01", "--approve-sha256", strings.Repeat("a", 64)},
	} {
		var logs bytes.Buffer
		if err := runAnalytics(t.Context(), cmd, &logs, &logs); err != analytics.ErrPath || logs.Len() != 0 {
			t.Fatal("managed destination accepted")
		}
	}
	link := filepath.Join(root, "alias")
	parent := makeDir(root, "data")
	_ = makeDir(parent, "child")
	if err := os.Symlink(parent, link); err == nil && analyticsDirectory(filepath.Join(link, "child"), true) {
		t.Fatal("redirected ancestor accepted")
	}
	for _, path := range []string{inside, sibling, source} {
		if names, err := os.ReadDir(path); err != nil || len(names) != 0 {
			t.Fatal("invalid operation wrote files")
		}
	}
}

func TestAnalyticsCLIArguments(t *testing.T) {
	for _, cmd := range []string{"plan", "ingest", "status", "query", "retain"} {
		var out, logs bytes.Buffer
		if err := runAnalytics(t.Context(), []string{cmd, "--help"}, &out, &logs); err != nil || !strings.Contains(logs.String(), "store") || out.Len() > 0 {
			t.Fatal("missing help", cmd)
		}
	}
	for _, args := range [][]string{
		nil, {"other"}, {"plan", "--source", "sample"}, {"ingest", "--source", "one", "--store", "two"},
		{"query", "--store", "one", "--protocol", ""}, {"retain", "--store", "one", "--approve-sha256="},
		{"status", "--store", "one", "--store", "other"}, {"plan", "--source", "one", "--store", "two", "--through-page", "0"},
		{"status", "--unsupported-synthetic-value"}, {"query", "--store", "one", "--from", "2024-05-01", "--from", "2024-05-02", "--to", "2024-05-20"},
	} {
		var out, logs bytes.Buffer
		err := runAnalytics(t.Context(), args, &out, &logs)
		if err == nil || out.Len() != 0 || logs.Len() != 0 || strings.Contains(err.Error(), "unsupported-synthetic-value") {
			t.Fatalf("unexpected result for %q", args)
		}
	}
}
