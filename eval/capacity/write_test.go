package main

import (
	"context"
	"database/sql"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/store"
)

type writeBudget struct {
	starts, batches, items, init, flush uint64
}

func measured(before, after store.WriteWait) writeBudget {
	return writeBudget{after.Starts - before.Starts, after.Batches - before.Batches,
		after.Items - before.Items, after.IngressInit - before.IngressInit, after.IngressFlush - before.IngressFlush}
}

func (b writeBudget) check(count, init, flush uint64, serial bool) error {
	if b.items != count || b.init != init || b.flush != flush || b.batches > count ||
		b.batches*16 < count || serial && b.batches != count || b.starts != b.batches+init+flush {
		return fmt.Errorf("unexplained writes: %+v, expected items=%d init=%d flush=%d serial=%v", b, count, init, flush, serial)
	}
	return nil
}

func budgetLab(t *testing.T) (*lab, func(time.Duration)) {
	t.Helper()
	origin := time.Now()
	var elapsed atomic.Int64
	ctx := control.WithIngressClockForTest(t, func() time.Time { return origin.Add(time.Duration(elapsed.Load())) })
	l, err := openLab(ctx, t.TempDir(), 12000, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.close)
	if err = seed(ctx, l, 10000, origin.Unix()); err != nil {
		t.Fatal(err)
	}
	s := l.center.Store
	s.DB.SetMaxOpenConns(1)
	if _, err = s.DB.Exec("PRAGMA wal_autocheckpoint=0; PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	return l, func(d time.Duration) { elapsed.Store(int64(d)) }
}

func checkWAL(t *testing.T, s *store.Store) {
	t.Helper()
	var busy, frames, done int
	if err := s.DB.QueryRow("PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &frames, &done); err != nil || busy != 0 || frames < 1 || frames != done {
		t.Fatalf("checkpoint %d/%d busy=%d err=%v", done, frames, busy, err)
	}
	t.Logf("wal_frames=%d", frames)
	var redundant int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM sqlite_schema WHERE type='index' AND name='events_session'").Scan(&redundant); err != nil || redundant != 0 {
		t.Fatal("redundant session index", err)
	}
}

func TestOrdinaryIngestWriteBudget(t *testing.T) {
	for _, tc := range []struct {
		name  string
		at    time.Duration
		first uint64
	}{
		{"immediate", 0, 0}, {"before", 4900 * time.Millisecond, 0},
		{"exact", 5 * time.Second, 1}, {"after", 5100 * time.Millisecond, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, advance := budgetLab(t)
			s := l.center.Store
			advance(tc.at)
			index, rows, receipts := 0, 0, 0
			check := func(count int, init, flush uint64, persisted int) {
				t.Helper()
				before := s.WriteWait()
				for range count {
					if err := l.record(t.Context(), index, 200); err != nil {
						t.Fatal(err)
					}
					index++
				}
				b := measured(before, s.WriteWait())
				if err := b.check(uint64(count), init, flush, true); err != nil {
					t.Fatal(err)
				}
				var events int
				if err := s.DB.QueryRow("SELECT COUNT(*) FROM events").Scan(&events); err != nil || events != 10000+index {
					t.Fatalf("events=%d want=%d err=%v", events, 10000+index, err)
				}
				rows += int(flush)
				receipts += persisted
				got, n := 0, 0
				if err := s.VisitIngress(t.Context(), 0, 1<<63-1, func(_, _ int64, data []byte) error { got++; n += len(data) / 9; return nil }); err != nil || got != rows || n != receipts {
					t.Fatalf("ledger rows=%d/%d persisted=%d/%d err=%v", got, rows, n, receipts, err)
				}
				t.Logf("at=%v events=%d %+v ledger_rows=%d receipts=%d", tc.at, index, b, got, n)
			}
			check(120, tc.first, tc.first, int(tc.first))
			switch tc.name {
			case "immediate":
				check(7, 0, 0, 0) // 127 pending
				check(1, 1, 1, 128)
				check(127, 0, 0, 0)
				check(1, 0, 1, 128)
			case "exact":
				// The persisted span is half open, ending at the first receipt + 1ns.
				advance(10*time.Second + 1)
				check(1, 0, 1, 120)
			}
			checkWAL(t, s)
		})
	}
}

func TestConcurrentIngestWriteBudget(t *testing.T) {
	l, _ := budgetLab(t)
	s := l.center.Store
	before := s.WriteWait()
	const count = 48
	start := make(chan struct{})
	results := make(chan error, count)
	for i := range count {
		go func() { <-start; results <- l.record(context.Background(), i, 200) }()
	}
	close(start)
	for range count {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	b := measured(before, s.WriteWait())
	if err := b.check(count, 0, 0, false); err != nil {
		t.Fatal(err)
	}
	if peak := s.WriteWait().MaxGroup; peak == 0 || peak > 16 {
		t.Fatalf("invalid batch peak %d", peak)
	}
	t.Logf("parallel=%d peak=%d %+v", count, s.WriteWait().MaxGroup, b)
	var events int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM events").Scan(&events); err != nil || events != 10000+count {
		t.Fatal(events, err)
	}
	checkWAL(t, s)
	if err := s.Write(t.Context(), func(*sql.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if measured(before, s.WriteWait()).check(count, 0, 0, false) == nil {
		t.Fatal("extra write escaped accounting")
	}
}

func TestIngressFlushBackoffAndRecovery(t *testing.T) {
	l, advance := budgetLab(t)
	s := l.center.Store
	advance(5 * time.Second)
	if err := l.record(t.Context(), 0, 200); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec("CREATE TRIGGER stop_ingress BEFORE INSERT ON ingress_batches BEGIN SELECT RAISE(ABORT,'ledger full'); END"); err != nil {
		t.Fatal(err)
	}
	before := s.WriteWait()
	for i, at := range []time.Duration{10*time.Second + 1, 14 * time.Second, 15*time.Second + 1} {
		if i == 1 {
			if _, err := s.DB.Exec("DROP TRIGGER stop_ingress"); err != nil {
				t.Fatal(err)
			}
		}
		advance(at)
		if err := l.record(t.Context(), i+1, 200); err != nil {
			t.Fatal(err)
		}
		flushes := []uint64{1, 1, 2}
		if err := measured(before, s.WriteWait()).check(uint64(i+1), 0, flushes[i], true); err != nil {
			t.Fatal(err)
		}
	}
	var n, rows int
	if err := s.DB.QueryRow("SELECT count(*),sum(length(payload)/9) FROM ingress_batches").Scan(&rows, &n); err != nil || rows != 2 || n != 4 {
		t.Fatal(rows, n, err)
	}
}
