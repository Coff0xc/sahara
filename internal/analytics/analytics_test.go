package analytics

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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/risk"
	"github.com/Coff0xc/sahara/internal/siem"
	"github.com/Coff0xc/sahara/internal/siemexport"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
)

// A synthetic ECS v1 export, compatible with the offline SIEM verifier.
const ledgerSchema = `CREATE TABLE destination(id INTEGER PRIMARY KEY CHECK(id=1),origin TEXT NOT NULL,format TEXT NOT NULL) STRICT;
CREATE TABLE seen(event_id TEXT PRIMARY KEY) STRICT, WITHOUT ROWID;
CREATE TABLE pages(id INTEGER PRIMARY KEY,stream TEXT NOT NULL,start INTEGER NOT NULL,cursor INTEGER NOT NULL,
 watermark INTEGER NOT NULL,added INTEGER NOT NULL,duplicates INTEGER NOT NULL,missing INTEGER NOT NULL,
 size INTEGER NOT NULL,digest TEXT NOT NULL,gaps TEXT NOT NULL,accepted_at TEXT NOT NULL,pending BLOB) STRICT;
CREATE UNIQUE INDEX one_pending ON pages((1)) WHERE pending IS NOT NULL;
PRAGMA user_version=1;`

const streamA = "00000000-0000-4000-8000-000000000001"
const streamB = "00000000-0000-4000-8000-000000000002"
const stamp = "2025-01-01T00:00:00Z"
const jan int64 = 1706745599 // 2024-01-31T23:59:59Z
type fixture struct {
	t             testing.TB
	source, store string
	db            *sql.DB
	page          int64
}

func ok(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func newFixture(t testing.TB) *fixture {
	t.Helper()
	root := t.TempDir()
	src, err := privatefile.MkdirTemp(root, "ecs-")
	ok(t, err)
	dir, err := privatefile.MkdirTemp(root, "stats-")
	ok(t, err)
	path := filepath.Join(src, ledgerName)
	ok(t, privatefile.WriteExclusive(path, nil))
	dsn, err := sqliteutil.DSN(path, url.Values{"mode": {"rw"}, "_pragma": {"busy_timeout(2000)"}})
	ok(t, err)
	db, err := sql.Open("sqlite", dsn)
	ok(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(ledgerSchema)
	ok(t, err)
	_, err = db.Exec("INSERT INTO destination VALUES(1,?,'ecs')", hash([]byte("synthetic-status")))
	ok(t, err)
	return &fixture{t: t, source: src, store: dir, db: db}
}
func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	_, err := f.db.Exec(query, args...)
	ok(f.t, err)
}
func row(id, seq, at int64, protocol string) siem.Event {
	return siem.FromRecord(siem.Record{
		ID: fmt.Sprintf("10000000-0000-4000-8000-%012d", id), Session: fmt.Sprintf("20000000-0000-4000-8000-%012d", id),
		Sequence: seq, Created: float64(at), Protocol: protocol, Action: "status", HasEvidence: true,
		Decision: &risk.Decision{Version: risk.Version, Level: "low", Reason: "read_only_action"},
	}, nil, nil)
}
func (f *fixture) append(stream string, start, end, water int64, gaps []span, events ...siem.Event) {
	f.t.Helper()
	f.page++
	if gaps == nil {
		gaps = []span{}
	}
	missing := int64(0)
	for _, g := range gaps {
		missing += g.Through - g.From + 1
	}
	tx, err := f.db.Begin()
	ok(f.t, err)
	defer tx.Rollback()
	stmt, err := tx.Prepare("INSERT OR IGNORE INTO seen VALUES(?)")
	ok(f.t, err)
	defer stmt.Close()
	var buf bytes.Buffer
	writer := json.NewEncoder(&buf)
	for _, e := range events {
		ok(f.t, writer.Encode(e))
		_, err := stmt.Exec(e.Event.ID)
		ok(f.t, err)
	}
	if buf.Len() > 0 {
		ok(f.t, privatefile.WriteExclusive(f.part(f.page), buf.Bytes()))
	}
	ranges, _ := json.Marshal(gaps)
	_, err = tx.Exec("INSERT INTO pages VALUES(?,?,?,?,?,?,?,?,?,?,?,?,NULL)", f.page, stream, start, end, water, len(events),
		end-start-missing-int64(len(events)), missing, buf.Len(), hash(buf.Bytes()), string(ranges), stamp)
	ok(f.t, err)
	ok(f.t, tx.Commit())
}
func (f *fixture) part(i int64) string {
	return filepath.Join(f.source, fmt.Sprintf("part-%016d.ndjson", i))
}
func (f *fixture) config() Batch { return Batch{Source: f.source, Store: f.store} }
func (f *fixture) approve() Batch {
	f.t.Helper()
	c := f.config()
	plan, err := PlanBatch(f.t.Context(), c)
	ok(f.t, err)
	c.Approval, c.From, c.Through = plan.Approval, plan.From, plan.Through
	return c
}
func (f *fixture) load() Plan {
	f.t.Helper()
	result, err := Ingest(f.t.Context(), f.approve())
	ok(f.t, err)
	return result
}
func read(t testing.TB, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(name)
	ok(t, err)
	return data
}
func (f *fixture) example() {
	a := row(1, 1, jan, "http")
	b := row(2, 2, jan+1, "ssh")
	b.Sahara.Risk = &siem.Risk{Level: "high", Reason: "validated_write_denied", Version: risk.Version, Outcome: "rejected_unchanged"}
	b.Event.Severity = 3
	b.Event.Outcome = "failure"
	b.Event.Type = []string{"denied"}
	c := siem.FromRecord(siem.Record{ID: "30000000-0000-4000-8000-000000000004", Sequence: 4, Created: float64(jan + 200), Protocol: "ssh", Kind: "ssh_closed"}, nil, nil)
	f.append(streamA, 0, 2, 4, nil, a, b)
	f.append(streamA, 2, 4, 4, []span{{3, 3}}, c)
	f.append(streamB, 0, 2, 2, nil, row(3, 2, jan+3601, "redis"))
}

func TestAnalyticsLocalECSAndQuery(t *testing.T) {
	f := newFixture(t)
	f.example()
	ctx := t.Context()
	verify, err := siemexport.Status(ctx, f.source)
	ok(t, err)
	if verify.Pages != 3 || verify.Events != 4 || verify.Duplicates != 1 || verify.StreamChanges != 1 || verify.Missing != 1 {
		t.Fatal("fixture drift")
	}
	sourceHash := hash(read(t, filepath.Join(f.source, ledgerName)))
	c := f.approve()
	files, err := os.ReadDir(f.store)
	ok(t, err)
	if len(files) != 0 {
		t.Fatal("plan initialized a store")
	}
	res, err := Ingest(ctx, c)
	ok(t, err)
	if res.State != "committed" || res.Stored != 4 || res.Applied != 3 || res.Duplicates != 1 || res.Missing != 1 || res.StreamChanges != 1 || res.Approval != "" {
		t.Fatalf("%+v", res)
	}
	disk := read(t, filepath.Join(f.store, storeName))
	res, err = Ingest(ctx, c)
	ok(t, err)
	if res.Replayed != 3 || res.Stored != 0 || res.Applied != 0 {
		t.Fatal("replay changed counts")
	}
	report, err := Status(ctx, f.store)
	ok(t, err)
	if report.Pages != 3 || report.Retained != 4 || len(report.Months) != 2 || report.Months[1].Events != 3 {
		t.Fatalf("%+v", report)
	}
	opts := Filter{Store: f.store, From: "2024-01-31", To: "2024-02-03", Bucket: "day"}
	q, err := Query(ctx, opts)
	ok(t, err)
	if q.Partitions != 2 || len(q.Series) != 3 || q.EmptyBuckets != 1 || q.Series[2].Observed != nil || q.Series[0].Observed.Records != 1 ||
		q.Observed.Records != 4 || q.Observed.Assessed != 3 || q.Observed.High != 1 || q.Observed.Denied != 1 || q.Observed.NoCapture != 1 ||
		q.Observed.Closures != 1 || q.Protocols["ssh"].Records != 2 || q.Scope != "retained_ecs_observations_only" {
		t.Fatalf("%+v", q)
	}
	out, _ := json.Marshal(q)
	for _, token := range []string{streamA, streamB, stamp, row(1, 1, jan, "http").Event.ID, row(1, 1, jan, "http").Sahara.SessionID, "read_only_action", "validated_write_denied", f.source} {
		if bytes.Contains(disk, []byte(token)) || bytes.Contains(out, []byte(token)) {
			t.Fatal("identity or source detail retained")
		}
	}
	opts.From, opts.To, opts.Bucket, opts.Protocol = "2024-02-01", "2024-02-02", "hour", "ssh"
	q, err = Query(ctx, opts)
	ok(t, err)
	if q.Partitions != 1 || len(q.Series) != 24 || q.Series[0].Observed.Records != 2 || q.Observed.Interactions != 1 || q.EmptyBuckets != 23 {
		t.Fatal("hour/protocol")
	}
	opts.Protocol, opts.Bucket = "mysql", "month"
	q, err = Query(ctx, opts)
	ok(t, err)
	if q.Observed != nil || q.EmptyBuckets != 1 || q.Series[0].State != "no_observations" || q.Series[0].End.Day() != 2 {
		t.Fatal("empty observations")
	}
	if !bytes.Equal(disk, read(t, filepath.Join(f.store, storeName))) || hash(read(t, filepath.Join(f.source, ledgerName))) != sourceHash {
		t.Fatal("read/replay wrote data")
	}
}

func TestAnalyticsInterruptedBatchAndReplay(t *testing.T) {
	f := newFixture(t)
	f.example()
	c := f.approve()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	report, err := process(ctx, c, true, cancel)
	if !errors.Is(err, context.Canceled) || report.State != "incomplete" || report.Applied != 1 {
		t.Fatalf("%+v %v", report, err)
	}
	s, err := Status(t.Context(), f.store)
	ok(t, err)
	if s.Pages != 1 || s.Retained != 2 {
		t.Fatal("wrong durable prefix")
	}
	approved := f.approve()
	if approved.From != 2 || approved.Through != 3 {
		t.Fatal("resume range")
	}
	res, err := Ingest(t.Context(), c)
	ok(t, err)
	if res.Replayed != 1 || res.Applied != 2 || res.Stored != 2 {
		t.Fatal("duplicated retry")
	}
	f.append(streamB, 2, 3, 3, nil, row(4, 3, jan+1, "ftp"))
	if f.load().Stored != 1 {
		t.Fatal("append")
	}
	res, err = Ingest(t.Context(), c)
	ok(t, err)
	if res.Replayed != 3 || res.Stored != 0 {
		t.Fatal("early retry changed history")
	}
	f.exec("UPDATE pages SET accepted_at='2025-01-02T00:00:00Z' WHERE id=1")
	if _, err = Ingest(t.Context(), c); !errors.Is(err, ErrConflict) {
		t.Fatalf("old metadata rewrite: %v", err)
	}
}

func TestAnalyticsRetentionAndLateArrival(t *testing.T) {
	f := newFixture(t)
	f.example()
	c := f.approve()
	_, err := Ingest(t.Context(), c)
	ok(t, err)
	ctx := t.Context()
	r := Retention{Store: f.store, Before: "2024-02-01"}
	prev := read(t, filepath.Join(f.store, storeName))
	p, err := Retain(ctx, r)
	ok(t, err)
	if p.Events != 1 || p.Remaining != 3 || len(p.Months) != 1 || p.State != "retention_plan" {
		t.Fatalf("%+v", p)
	}
	r.Approval = strings.Repeat("0", 64)
	if _, err := Retain(ctx, r); !errors.Is(err, ErrApproval) {
		t.Fatal("wrong pin")
	}
	if !bytes.Equal(prev, read(t, filepath.Join(f.store, storeName))) {
		t.Fatal("plan/invalid confirmation mutated")
	}
	r.Approval = p.Approval
	f.append(streamB, 2, 3, 3, nil, row(4, 3, jan+9, "ftp"))
	f.load()
	if _, err := Retain(ctx, r); !errors.Is(err, ErrApproval) {
		t.Fatal("stale retention")
	}
	r.Approval = ""
	p, err = Retain(ctx, r)
	ok(t, err)
	sourceHash := hash(read(t, filepath.Join(f.source, ledgerName)))
	r.Approval = p.Approval
	result, err := Retain(ctx, r)
	ok(t, err)
	if result.State != "retention_applied" || result.Remaining != 4 || result.Approval != "" {
		t.Fatal("retirement")
	}
	if sourceHash != hash(read(t, filepath.Join(f.source, ledgerName))) {
		t.Fatal("retirement changed source")
	}
	if _, err = siemexport.Status(ctx, f.source); err != nil {
		t.Fatal("source damaged")
	}
	if _, err = Ingest(ctx, c); !errors.Is(err, ErrApproval) {
		t.Fatal("advance floor must invalidate old authorization")
	}
	f.append(streamB, 3, 5, 5, nil, row(5, 4, jan-1, "ftp"), row(6, 5, jan+15, "http"))
	out := f.load()
	if out.Late != 1 || out.Stored != 1 {
		t.Fatal("late intake")
	}
	s, err := Status(ctx, f.store)
	ok(t, err)
	if s.Retired != 1 || s.Retained != 5 || s.Late != 1 || len(s.Months) != 1 || s.Months[0].Month != 202402 {
		t.Fatalf("%+v", s)
	}
	q, err := Query(ctx, Filter{Store: f.store, From: "2024-01-01", To: "2024-04-01", Bucket: "month"})
	ok(t, err)
	if q.RetiredBuckets != 1 || q.Series[0].State != "retired" || q.Series[0].Observed != nil || q.EmptyBuckets != 1 || q.Series[1].Observed.Records != 5 {
		t.Fatal("retired vs missing")
	}
	for _, date := range []string{"2024-01-01", "2024-02-01", "2024-03-02", "2099-12-01"} {
		if _, err := retainAt(ctx, Retention{Store: f.store, Before: date}, time.Date(2025, 1, 1, 1, 0, 0, 0, time.UTC)); !errors.Is(err, ErrRetention) {
			t.Fatal("invalid bound accepted")
		}
	}
}

func TestAnalyticsParallelReaders(t *testing.T) {
	f := newFixture(t)
	f.example()
	f.load()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 5 {
				r, err := Query(t.Context(), Filter{Store: f.store, From: "2024-01-31", To: "2024-02-03"})
				if err != nil || r.Observed == nil || r.Observed.Records != 4 {
					t.Errorf("reader %v", err)
					return
				}
			}
		})
	}
	wg.Wait()
}
