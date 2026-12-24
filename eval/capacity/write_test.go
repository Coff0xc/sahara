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
	const count = 120
	start := s.WriteWait().Starts
	for i := 0; i < count; i++ {
		if err = lab.record(ctx, i, 200); err != nil {
			t.Fatal(err)
		}
	}
	writes := s.WriteWait().Starts - start
	var busy, frames, done int
	if err = s.DB.QueryRow("PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &frames, &done); err != nil || busy != 0 || frames < 1 || frames != done {
		t.Fatalf("checkpoint %d/%d busy=%d err=%v", done, frames, busy, err)
	}
	t.Logf("events=%d transactions=%d wal_frames=%d", count, writes, frames)
	if writes != count {
		t.Errorf("ordinary observations started %d writes for %d events", writes, count)
	}
	var redundant int
	if err = s.DB.QueryRow("SELECT COUNT(*) FROM sqlite_schema WHERE type='index' AND name='events_session'").Scan(&redundant); err != nil || redundant != 0 {
		t.Fatal("redundant session index", err)
	}
}
