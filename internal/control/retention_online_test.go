package control

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPeriodicOnlineRetentionResumesAndCountsConfirmedBatch(t *testing.T) {
	f := newControlFixture(t)
	s := f.server.Store
	ctx, at := t.Context(), time.Now().UTC()
	// Each normal event owns a request identity and a SIEM offset. This fixture exceeds
	// the actual maintenance logical-row limit without creating user data.
	count := maintenanceRetentionRows/2 + 76
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 VALUES('online-retention','edge-01-http','retention','local','http',1,?,?,'observed',0,'unknown','[]','','','[]')`, float64(at.Unix()), count); err != nil {
			return err
		}
		for i := 1; i <= count; i++ {
			id := fmt.Sprintf("fixture-retired-%05d", i)
			if _, err := tx.Exec(`INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES(?,'online-retention',?,1,'test','GET','[]','observed',0,'{}')`, id, i); err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT INTO requests(event_id,fingerprint) VALUES(?,?)", id, "synthetic-"+id); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	release := holdIngestTestWriter(t, s)
	defer release()
	budget, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() { f.server.maintenanceTick(budget, at); close(done) }()
	wait := func(want uint64) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for s.WriteWait().WritePending != want {
			if time.Now().After(deadline) {
				t.Fatal("maintenance writer did not queue", s.WriteWait())
			}
			time.Sleep(time.Millisecond)
		}
	}
	wait(1)
	interruption := make(chan error, 1)
	go func() {
		// A normal writer is queued between the first maintenance commit and
		// its next attempt. Cancellation must not hide the committed batch.
		interruption <- s.Write(ctx, func(*sql.Tx) error { cancel(); return nil })
	}()
	wait(2)
	release()
	select {
	case err := <-interruption:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("retention did not yield the writer between batches")
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("canceled maintenance remained active")
	}
	var remaining, receiptCount, accounted, maxRows int
	var logicalRows int64
	read := func() {
		t.Helper()
		if err := s.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM events),COUNT(*),SUM(json_extract(detail,'$.events')),
 MAX(json_extract(detail,'$.logical_rows')), SUM(json_extract(detail,'$.logical_rows'))
 FROM audit WHERE action='retention_pruned'`).Scan(&remaining, &receiptCount, &accounted, &maxRows, &logicalRows); err != nil {
			t.Fatal(err)
		}
	}
	read()
	if remaining <= 0 || remaining >= count || receiptCount != 1 || accounted != count-remaining || maxRows > maintenanceRetentionRows ||
		f.server.retentionPruneBatches.Load() != 1 || f.server.retentionPruneErrors.Load() != 1 || f.server.flow.pruned.Load() != int64(accounted) {
		t.Fatalf("partial maintenance state: remaining=%d receipts=%d accounted=%d maxrows=%d", remaining, receiptCount, accounted, maxRows)
	}
	f.server.maintenanceTick(ctx, at)
	read()
	if remaining != 0 || receiptCount < 2 || accounted != count || maxRows > maintenanceRetentionRows || logicalRows != int64(3*count+1) || f.server.flow.pruned.Load() != int64(count) || f.server.retentionPruneRows.Load() != uint64(logicalRows) {
		t.Fatalf("maintenance retry did not drain exactly: remaining=%d receipts=%d accounted=%d maxrows=%d", remaining, receiptCount, accounted, maxRows)
	}
	metrics := f.request(t, http.MethodGet, "/metrics", f.admin, nil)
	for _, line := range []string{
		"sahara_control_retention_prune_runs_total 2\n",
		"sahara_control_retention_prune_errors_total 1\n",
		fmt.Sprintf("sahara_control_retention_prune_batches_total %d\n", receiptCount),
		fmt.Sprintf("sahara_control_retention_prune_logical_rows_total %d\n", logicalRows),
		"sahara_control_retention_budget_stops_total 0\n",
	} {
		if metrics.Code != 200 || !strings.Contains(metrics.Body.String(), line) {
			t.Fatalf("missing maintenance metric %q", line)
		}
	}
	if ok, err := s.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal("invalid signed maintenance audit", err)
	}
	t.Logf("periodic maintenance %d events removed in %d confirmed commits, maximum %d existing logical rows; cancellation recovered", count, receiptCount, maxRows)
}
