package main

import (
	"context"
	"testing"
	"time"
)

func TestOrdinaryIngestWriteBudget(t *testing.T) {
	ctx := context.Background()
	lab, err := openLab(ctx, t.TempDir(), 12000, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lab.close()
	if err = seed(ctx, lab, 10000, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	s := lab.center.Store
	s.DB.SetMaxOpenConns(1)
	if _, err = s.DB.Exec("PRAGMA wal_autocheckpoint=0; PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	// Ingress receipt batches are written independently from ordinary
	// observations. Slow runners may cross the five-second flush interval
	// during this test; count those actual ledger transactions separately.
	ingressWrites := func() uint64 {
		t.Helper()
		var exists bool
		if err := s.DB.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='ingress_batches' AND type='table')").Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if !exists {
			return 0
		}
		var batches uint64
		if err := s.DB.QueryRow("SELECT COUNT(*) FROM ingress_batches").Scan(&batches); err != nil {
			t.Fatal(err)
		}
		// First use creates the optional ledger in a separate transaction.
		return 1 + batches
	}
	const count = 120
	ingressBefore := ingressWrites()
	start := s.WriteWait().Starts
	for i := 0; i < count; i++ {
		if err = lab.record(ctx, i, 200); err != nil {
			t.Fatal(err)
		}
	}
	writes := s.WriteWait().Starts - start
	ledgerWrites := ingressWrites() - ingressBefore
	var busy, frames, done int
	if err = s.DB.QueryRow("PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &frames, &done); err != nil || busy != 0 || frames < 1 || frames != done {
		t.Fatalf("checkpoint %d/%d busy=%d err=%v", done, frames, busy, err)
	}
	t.Logf("events=%d transactions=%d ingress_writes=%d wal_frames=%d", count, writes, ledgerWrites, frames)
	if writes != count+ledgerWrites {
		t.Errorf("ordinary observations and ingress batches started %d writes, want %d events + %d ingress writes", writes, count, ledgerWrites)
	}
	var redundant int
	if err = s.DB.QueryRow("SELECT COUNT(*) FROM sqlite_schema WHERE type='index' AND name='events_session'").Scan(&redundant); err != nil || redundant != 0 {
		t.Fatal("redundant session index", err)
	}
}
