package enterprise

import (
	"database/sql"
	"testing"
)

func fairAdmissionQueue(t testing.TB) *FairQueue {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(t.Context(), "PRAGMA foreign_keys=ON;"+fairSchema); err != nil {
		t.Fatal(err)
	}
	return &FairQueue{db: db}
}

func TestFairEnqueueCursors(t *testing.T) {
	ctx := t.Context()
	q := fairAdmissionQueue(t)
	// Active rules can have different frontiers, including for the same category.
	if _, err := q.db.ExecContext(ctx, `INSERT INTO fair_rules
		(slot,version,category,quota,daily,scan,active,mode,note) VALUES
		(1,1,'access',6,1200,0,0,'resume',''), (1,2,'access',6,1200,1,1,'resume',''),
		(2,1,'business',6,1200,0,1,'resume',''), (3,1,'access',6,1200,3,1,'resume',''),
		(4,1,'health',6,1200,2,1,'resume','')`); err != nil {
		t.Fatal(err)
	}
	events := []fairEvent{
		{id: "a", task: "one", revision: 1, category: "access"},
		{id: "b", task: "two", revision: 1, category: "business"},
		{id: "c", task: "one", revision: 2, category: "access"},
		{id: "d", task: "three", revision: 1, category: "access"},
	}
	for range 2 {
		if err := q.enqueue(ctx, events); err != nil {
			t.Fatal(err)
		}
	}
	var work, rules string
	if err := q.db.QueryRowContext(ctx, `SELECT group_concat(slot||':'||version||':'||seq ORDER BY slot,version,seq) FROM fair_work`).Scan(&work); err != nil || work != "1:2:3,1:2:4,2:1:2,3:1:4" {
		t.Fatal(work, err)
	}
	if err := q.db.QueryRowContext(ctx, `SELECT group_concat(scan||':'||input ORDER BY slot,version) FROM fair_rules`).Scan(&rules); err != nil || rules != "0:0,4:2,4:1,4:1,4:0" {
		t.Fatal(rules, err)
	}
}

// Keep the eight active rules and the last single-event admission of E36.
// Use an in-memory database to separate query cost from filesystem latency.
func BenchmarkFairEnqueue(b *testing.B) {
	ctx := b.Context()
	q := fairAdmissionQueue(b)
	if _, err := q.db.ExecContext(ctx, `WITH RECURSIVE ids(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM ids WHERE i<1019)
		INSERT INTO fair_events SELECT i,printf('e%d',i),printf('%064x',i),1,'access','proof',i,'[]' FROM ids;
		INSERT INTO fair_rules SELECT seq,1,'access',6,1200,1019,1,'resume','',0 FROM fair_events WHERE seq<=8`); err != nil {
		b.Fatal(err)
	}
	last := []fairEvent{{id: "last", task: "last", revision: 1, category: "access", received: 1020, signal: "[]"}}
	for b.Loop() {
		if err := q.enqueue(ctx, last); err != nil {
			b.Fatal(err)
		}
		b.StopTimer()
		if _, err := q.db.ExecContext(ctx, `DELETE FROM fair_work; DELETE FROM fair_events WHERE seq=1020; UPDATE fair_rules SET scan=1019,input=0`); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
	}
}
