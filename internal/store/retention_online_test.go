package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func insertOnlineRetentionFixture(t *testing.T, s *Store, at time.Time, session string, prefix string, count int) {
	t.Helper()
	if err := s.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 VALUES(?,'node-01-http',?,'local','http',1,?,?,'observed',0,'unknown','[]','','','[]')`, session, prefix, float64(at.Unix()), count); err != nil {
			return err
		}
		for i := 1; i <= count; i++ {
			id := fmt.Sprintf("%s-%03d", prefix, i)
			if _, err := tx.Exec(`INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES(?,?,?,1,'test','GET','[]','observed',0,'{}')`, id, session, i); err != nil {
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
}

func TestOnlineRetentionBoundedCommitCancellationAndInterleavedHold(t *testing.T) {
	s, _, existing := readRetentionFixture(t)
	ctx, at := t.Context(), time.Now().UTC()
	const limit = 16
	protected := uuid.NewString()
	insertOnlineRetentionFixture(t, s, at, uuid.NewString(), "aa-old", 24)
	insertOnlineRetentionFixture(t, s, at, protected, "zz-protected", 3)
	searchExec(t, s, `INSERT INTO connectors(id,label,url,secret,status,version,created,updated) VALUES
 ('online','fixture','https://example.test','fixture','active',1,1,1);
 INSERT INTO notification_events VALUES('finished','fixture','{}',1),('waiting','fixture','{}',1);
 INSERT INTO notification_deliveries(id,connector_id,event_id,status,next_attempt,created,updated) VALUES
 ('finished-delivery','online','finished','delivered',1,1,1),('pending-delivery','online','waiting','pending',1,1,1)`)
	before := boundaryFixtureRows(t, s)
	proof, err := s.PreviewRetentionBoundary(ctx, at, 7, limit, false)
	if err != nil || proof.Next == nil || proof.Full.Rows <= limit {
		t.Fatal(proof, err)
	}
	// Queue a genuine ordinary transaction behind the first online step.
	// FIFO handoff lets it cancel the next step after the first has committed,
	// without adding a production test hook or canceling the first transaction.
	pruneCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type outcome struct {
		result OnlineRetentionResult
		err    error
	}
	finished := make(chan outcome, 1)
	interrupted := make(chan error, 1)
	s.writeMu.Lock()
	var once sync.Once
	release := func() { once.Do(s.writeMu.Unlock) }
	defer release()
	go func() {
		r, err := s.PruneOnline(pruneCtx, at, 7, limit, 50)
		finished <- outcome{r, err}
	}()
	wait := func(want uint64) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for s.WriteWait().WritePending != want {
			if time.Now().After(deadline) {
				t.Fatal("retention writer did not enqueue", s.WriteWait())
			}
			time.Sleep(time.Millisecond)
		}
	}
	wait(1)
	go func() {
		interrupted <- s.Write(ctx, func(*sql.Tx) error { cancel(); return nil })
	}()
	wait(2)
	release()
	select {
	case err := <-interrupted:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ordinary write could not interleave")
	}
	var first outcome
	select {
	case first = <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("canceled online pass did not return")
	}
	after := boundaryFixtureRows(t, s)
	actual := boundaryBatch(proof.Next.Rule, proof.Next.DirectRows, boundaryDifference(t, before, after))
	if !errors.Is(first.err, context.Canceled) || first.result.Complete || first.result.Batches != 1 || first.result.RemovedRows != int64(proof.Next.Rows) || !reflect.DeepEqual(actual, *proof.Next) {
		t.Fatalf("wrong confirmed partial result: %+v %v scope=%+v expected=%+v", first.result, first.err, actual, *proof.Next)
	}
	var saved int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM events WHERE session_id=?", protected).Scan(&saved); err != nil || saved != 3 {
		t.Fatal("pre-hold records were not retained by the first batch", saved, err)
	}
	// An actual pending/approved access request made between transactions
	// protects the remaining eligible events through the original rules.
	requester := WithActor(ctx, "operator:fixture-evidence", "evidence", "fixture-session")
	approval, err := s.RequestEvidenceAccess(requester, AccessInput{Resource: "session", Object: protected, Reason: "triage"}, at)
	if err != nil {
		t.Fatal(err)
	}
	approver := WithActor(ctx, "operator:fixture-approver", "approver", "fixture-approval")
	if _, err := s.DecideEvidence(approver, approval.ID, "approve", approval.Version, at); err != nil {
		t.Fatal(err)
	}
	totalRows, totalEvents := first.result.RemovedRows, first.result.RemovedEvents
	batches := int64(1)
	for steps := 0; ; steps++ {
		if steps >= 100 {
			t.Fatal("bounded maintenance did not drain eligible rows")
		}
		prior := boundaryFixtureRows(t, s)
		preview, err := s.PreviewRetentionBoundary(ctx, at, 7, limit, false)
		if err != nil {
			t.Fatal(err)
		}
		result, err := s.PruneOnline(ctx, at, 7, limit, 1)
		if err != nil {
			t.Fatal(err)
		}
		if result.Complete {
			if preview.Next != nil || result.Batches != 0 || !reflect.DeepEqual(prior, boundaryFixtureRows(t, s)) {
				t.Fatal("false completion", result, preview)
			}
			break
		}
		if preview.Next == nil || result.Batches != 1 || result.RemovedRows > limit || result.RemovedRows == 0 {
			t.Fatal(result, preview)
		}
		gone := boundaryDifference(t, prior, boundaryFixtureRows(t, s))
		if got := boundaryBatch(preview.Next.Rule, preview.Next.DirectRows, gone); !reflect.DeepEqual(got, *preview.Next) || result.RemovedRows != int64(got.Rows) || result.RemovedEvents != int64(len(gone["events"])) {
			t.Fatalf("actual committed difference disagrees with candidate: %+v %+v", got, *preview.Next)
		}
		totalRows += result.RemovedRows
		totalEvents += result.RemovedEvents
		batches++
	}
	var retained, pending, swarmMissing, receiptCount, maxRows int
	var countedRows, countedEvents int64
	if err := s.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM events WHERE session_id=?),
 (SELECT COUNT(*) FROM notification_deliveries WHERE id='pending-delivery'),
 (SELECT missing FROM swarm_read_totals WHERE node_id='node-01'),
 COUNT(*), MAX(json_extract(detail,'$.logical_rows')), SUM(json_extract(detail,'$.logical_rows')), SUM(json_extract(detail,'$.events'))
 FROM audit WHERE action='retention_pruned'`, protected).Scan(&retained, &pending, &swarmMissing, &receiptCount, &maxRows, &countedRows, &countedEvents); err != nil {
		t.Fatal(err)
	}
	if retained != 3 || pending != 1 || swarmMissing != 1 || totalEvents != 25 || int64(receiptCount) != batches || maxRows > limit || countedRows != totalRows || countedEvents != totalEvents {
		t.Fatalf("wrong actual retained/removed/accounted outcomes: %d %d %d batches=%d max=%d rows=%d/%d events=%d/%d", retained, pending, swarmMissing, receiptCount, maxRows, countedRows, totalRows, countedEvents, totalEvents)
	}
	if _, exists := boundaryFixtureRows(t, s)["swarm_read_results"][fmt.Sprintf("[%q]", existing.Outcomes[0].EventID)]; exists {
		t.Fatal("event read result was not cascaded")
	}
	if ok, err := s.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal("invalid audited retention", err)
	}
	t.Logf("%d confirmed bounded batches, %d logical removed rows, %d events, protected 3 events and pending delivery", batches, totalRows, totalEvents)
}

func TestOnlineRetentionStepRollbackAndRetry(t *testing.T) {
	s, _, _ := readRetentionFixture(t)
	ctx, at := t.Context(), time.Now().UTC()
	before := boundaryFixtureRows(t, s)
	var auditHead int64
	if err := s.DB.QueryRow("SELECT max(id) FROM audit").Scan(&auditHead); err != nil {
		t.Fatal(err)
	}
	if r, err := s.PruneOnline(ctx, at, 7, 1, 1); !errors.Is(err, ErrRetentionBoundary) || r.Batches != 0 || !reflect.DeepEqual(before, boundaryFixtureRows(t, s)) {
		t.Fatal("atomic group was split", r, err)
	}
	rollback := errors.New("synthetic failure after actual delete and audit")
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		step, err := s.pruneOnlineStep(ctx, tx, at, 7, 16)
		if err != nil || step.rows != 6 || step.events != 1 {
			t.Fatal("expected actual scoped deletion before rollback", step, err)
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	var current int64
	if err := s.DB.QueryRow("SELECT max(id) FROM audit").Scan(&current); err != nil || current != auditHead || !reflect.DeepEqual(before, boundaryFixtureRows(t, s)) {
		t.Fatal("rolled-back batch changed retained data or its signed audit", current, err)
	}
	if r, err := s.PruneOnline(ctx, at, 7, 16, 1); err != nil || r.Batches != 1 || r.RemovedRows != 6 || r.RemovedEvents != 1 {
		t.Fatal("retry failed", r, err)
	}
}

func TestOnlineRetentionPairedRestartAndRestore(t *testing.T) {
	ctx, at := t.Context(), time.Now().UTC()
	path, replica := filepath.Join(t.TempDir(), "control.db"), filepath.Join(t.TempDir(), "second.db")
	key := strings.Repeat("k", 48)
	open := func() *Store {
		t.Helper()
		s, err := OpenWriter(ctx, path, key, replica)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	insertOnlineRetentionFixture(t, s, at, uuid.NewString(), "replica-fixture", 24)
	first, err := s.PruneOnline(ctx, at, 7, 16, 1)
	if err != nil || first.Batches != 1 || first.RemovedEvents <= 0 || first.RemovedEvents >= 24 || !s.ReplicaReady() {
		t.Fatal(first, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	checkReplica := func(want int64) {
		t.Helper()
		recovered := filepath.Join(t.TempDir(), "restored.db")
		if err := MaterializeReplica(ctx, replica, recovered, key); err != nil {
			t.Fatal(err)
		}
		db, err := Open(ctx, recovered, key)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var remaining, removed int64
		if err := db.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM events), SUM(json_extract(detail,'$.events')) FROM audit WHERE action='retention_pruned'`).Scan(&remaining, &removed); err != nil || remaining != 24-want || removed != want {
			t.Fatal("wrong recovered state", remaining, removed, err)
		}
		if ok, err := db.VerifyAudit(ctx); err != nil || !ok {
			t.Fatal("recovery audit", err)
		}
	}
	checkReplica(first.RemovedEvents)
	s = open()
	last, err := s.PruneOnline(ctx, at, 7, 16, 32)
	if err != nil || !last.Complete || first.RemovedEvents+last.RemovedEvents != 24 {
		t.Fatal(last, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	checkReplica(24)
}

func TestOnlineRetentionInvestigationReconciliationBoundaries(t *testing.T) {
	t.Run("due decisions are individually bounded", func(t *testing.T) {
		s := seedCredentials(t)
		ctx, at := t.Context(), time.Now().UTC()
		if err := s.Write(ctx, func(tx *sql.Tx) error {
			if err := s.ensureInvestigations(ctx, tx); err != nil {
				return err
			}
			for i := 1; i <= 3; i++ {
				if err := s.Audit(ctx, tx, "workflow_investigation_recorded", map[string]any{"fixture": i}); err != nil {
					return err
				}
				if _, err := tx.Exec(`INSERT INTO workflow_investigation_revisions
 VALUES ((SELECT max(id) FROM audit),?,1,1,'','missing-node','missing','destination_missing',1)`, fmt.Sprintf("missing-origin-%d", i)); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= 3; i++ {
			result, err := s.PruneOnline(ctx, at, 7, 1, 1)
			if err != nil || result.Batches != 1 || result.Complete || result.Reconciled != 1 || result.RemovedRows != 0 {
				t.Fatal(result, err)
			}
			var reviews int
			if err := s.DB.QueryRow("SELECT COUNT(*) FROM workflow_investigation_revisions WHERE status='review'").Scan(&reviews); err != nil || reviews != i {
				t.Fatal("bounded reconciliation count", reviews, err)
			}
		}
		result, err := s.PruneOnline(ctx, at, 7, 1, 1)
		if err != nil || !result.Complete || result.Batches != 0 {
			t.Fatal(result, err)
		}
		if ok, err := s.VerifyAudit(ctx); err != nil || !ok {
			t.Fatal(err)
		}
	})
	t.Run("deletion and affected conclusion commit together", func(t *testing.T) {
		f := investigationLab(t)
		ctx, at := t.Context(), time.Now().UTC()
		f.issue()
		f.redeem(true)
		before := f.history("destination_missing", "evidence_supplemented")
		searchExec(t, f.Store, `INSERT INTO evidence_access_requests (id,requester,session_ref,resource,object_id,reason,state,requested,expires,version)
 VALUES ('hold','fixture','fixture','session',?,'triage','pending',1,?,1)`, f.receipt.SessionID, at.Add(time.Hour).Unix())
		result, err := f.PruneOnline(ctx, at, 7, 64, 1)
		if err != nil || result.Batches != 1 || result.RemovedEvents != 1 || result.Reconciled != 1 {
			t.Fatal(result, err)
		}
		got := f.history("destination_missing", "evidence_supplemented", "evidence_pruned")
		if !reflect.DeepEqual(got[:2], before) || got[2].Status != "review" {
			t.Fatal("history changed or missed the committed source deletion", got)
		}
		var receipt int
		if err := f.DB.QueryRow("SELECT COUNT(*) FROM events WHERE id=?", f.receipt.ID).Scan(&receipt); err != nil || receipt != 1 {
			t.Fatal("held destination deleted", receipt, err)
		}
		if ok, err := f.VerifyAudit(ctx); err != nil || !ok {
			t.Fatal(err)
		}
	})
}
