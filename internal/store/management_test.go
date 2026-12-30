package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func managementFixture(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "state", "control.db"), strings.Repeat("m", 48))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func emptyRelease(revision int) ReleaseCommand {
	return ReleaseCommand{Expected: revision, Owner: "operator:synthetic", Cards: []ReleaseCard{}, Trial: []byte("null")}
}

func TestManagementLegacy23AndConcurrentPublish(t *testing.T) {
	s := managementFixture(t)
	ctx := t.Context()
	records, draft, err := s.ReleaseHistory(ctx, "owner", 2)
	if err != nil || len(records) != 0 || draft != nil {
		t.Fatal(records, draft, err)
	}
	if err = CheckControlUpgradeLayout(ctx, s.DB, 23); err != nil {
		t.Fatal(err)
	}
	// Plans-only schema from before draft and trial metadata.
	if _, err = s.DB.Exec("CREATE TABLE swarm_plans (revision INTEGER PRIMARY KEY, cards BLOB NOT NULL); INSERT INTO swarm_plans VALUES(1,'[]')"); err != nil {
		t.Fatal(err)
	}
	records, draft, err = s.ReleaseHistory(ctx, "owner", 2)
	if err != nil || len(records) != 1 || records[0].Revision != 1 || records[0].Trial != nil || draft != nil {
		t.Fatal(records, draft, err)
	}
	if err = s.SaveReleaseDraft(ctx, "a", 1, 0, []ReleaseCard{}); err != nil {
		t.Fatal(err)
	}
	if err = s.SaveReleaseDraft(ctx, "a", 1, 0, []ReleaseCard{}); !errors.Is(err, ErrReleaseConflict) {
		t.Fatal(err)
	}
	if _, d, err := s.ReleaseHistory(ctx, "b", 2); err != nil || d != nil {
		t.Fatal(d, err)
	}
	results := make(chan error, 24)
	for range cap(results) {
		go func() { results <- s.CommitRelease(ctx, emptyRelease(1)) }()
	}
	successes := 0
	for range cap(results) {
		if err = <-results; err == nil {
			successes++
		} else if !errors.Is(err, ErrReleaseConflict) {
			t.Fatal(err)
		}
	}
	if successes != 1 {
		t.Fatalf("commits=%d", successes)
	}
	if err = s.ConfirmManagement(ctx, ManagementUpdate{"swarm", 0, 1}); err != nil {
		t.Fatal(err)
	}
	var pending, logged int
	if err = s.DB.QueryRow("SELECT revision,(SELECT count(*) FROM audit WHERE action='swarm_published') FROM management_updates WHERE topic='swarm'").Scan(&pending, &logged); err != nil || pending != 2 || logged != 1 {
		t.Fatal(pending, logged, err)
	}
	if err = s.ConfirmManagement(ctx, ManagementUpdate{"swarm", 0, 2}); err != nil {
		t.Fatal(err)
	}
	if err = s.DB.QueryRow("SELECT count(*) FROM management_updates").Scan(&pending); err != nil || pending != 0 {
		t.Fatal(pending, err)
	}
	if ok, err := s.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

func TestManagementRollbackAndCursor(t *testing.T) {
	s := managementFixture(t)
	ctx := t.Context()
	exec := func(q string) {
		t.Helper()
		if _, err := s.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TRIGGER stop_audit BEFORE INSERT ON audit WHEN NEW.action='swarm_published' BEGIN SELECT RAISE(ABORT,'audit unavailable'); END")
	if err := s.CommitRelease(ctx, emptyRelease(0)); err == nil {
		t.Fatal("missing audit accepted")
	}
	exec("DROP TRIGGER stop_audit")
	if err := CheckControlUpgradeLayout(ctx, s.DB, 23); err != nil {
		t.Fatalf("DDL survived rollback: %v", err)
	}
	if err := s.CommitRelease(ctx, emptyRelease(0)); err != nil {
		t.Fatal(err)
	}
	exec("CREATE TRIGGER stop_update BEFORE INSERT ON management_updates BEGIN SELECT RAISE(ABORT,'queue unavailable'); END")
	change := RuleChange{Slot: 1, Options: []byte(`{"task":"z","enabled":false,"cooldown":60}`)}
	if err := s.SaveReviewRule(ctx, change); err == nil {
		t.Fatal("missing update accepted")
	}
	if err := s.CommitRelease(ctx, emptyRelease(1)); err == nil {
		t.Fatal("publication lost update")
	}
	var count int
	if err := s.DB.QueryRow("SELECT count(*) FROM audit WHERE action IN ('swarm_published','review_rule_updated')").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if rows, _, err := s.ReleaseHistory(ctx, "", 2); err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	if rules, err := s.ReviewRules(ctx); err != nil || len(rules) != 0 {
		t.Fatal(rules, err)
	}
	exec("DROP TRIGGER stop_update")
	if err := s.SaveReviewRule(ctx, change); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveReviewRule(ctx, change); !errors.Is(err, ErrReviewVersion) {
		t.Fatal(err)
	}
	var detail string
	if err := s.DB.QueryRow("SELECT detail FROM audit WHERE action='review_rule_updated'").Scan(&detail); err != nil || detail != `{"config":{"cooldown":60,"enabled":false,"task":"z"},"feed_replaced":false,"slot":1,"version":1}` {
		t.Fatal(detail, err)
	}
	if err := s.CommitReviewBatch(ctx, ReviewBatch{Slot: 1, Version: 1, End: 1}); !errors.Is(err, ErrReviewVersion) {
		t.Fatal("cursor moved beyond the actual empty stream", err)
	}
	// A normal retained synthetic observation creates its real stream offset
	// via the production SQLite trigger, so the successful watermark is
	// independently grounded in an existing event.
	exec(`INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 VALUES('2e51a1e0-3b3d-4ae2-a62a-19073517bb30','fixture-http','fixture','private','http',1,1,1,'observed',0,'unknown','[]','','','[]');
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES('3d795848-0dc2-402e-a0cc-9ccca4ac467e','2e51a1e0-3b3d-4ae2-a62a-19073517bb30',1,1,'status','GET','[]','observed',0,'{}')`)
	head, err := s.ReviewHead(ctx)
	if err != nil || head != 1 {
		t.Fatal("invalid actual stream watermark", head, err)
	}
	if err := s.CommitReviewBatch(ctx, ReviewBatch{Slot: 1, Version: 1, End: head, Gaps: []ReviewStreamGap{{First: head, Last: head}}}); !errors.Is(err, ErrReviewVersion) {
		t.Fatal("signed gap could conceal actual retained offset", err)
	}
	batch := ReviewBatch{Slot: 1, Version: 1, End: head, Completed: []ReviewCompletion{{Sequence: head, Raw: []byte("{")}}}
	if err := s.CommitReviewBatch(ctx, batch); err == nil {
		t.Fatal("malformed row committed")
	}
	batch.Completed = nil
	if err := s.CommitReviewBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitReviewBatch(ctx, batch); !errors.Is(err, ErrReviewVersion) {
		t.Fatal(err)
	}
	if ok, err := s.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

func TestManagementReplicaRecovery(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	primary, secondary, restored := filepath.Join(dir, "state", "control.db"), filepath.Join(dir, "copy.db"), filepath.Join(dir, "restore.db")
	key := strings.Repeat("a", 48)
	s, err := OpenWriter(ctx, primary, key, secondary)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for v := range 2 {
		if err = s.CommitRelease(ctx, emptyRelease(v)); err != nil {
			t.Fatal(err)
		}
		if err = s.SaveReviewRule(ctx, RuleChange{Slot: 2, Expected: v, Options: []byte(`{"enabled":false}`)}); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := s.ReserveReview(ctx, 2, 1, 10); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if err = MaterializeReplica(ctx, secondary, restored, key); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, restored, key)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if rows, _, err := db.ReleaseHistory(ctx, "", 2); err != nil || len(rows) != 2 || rows[0].Revision != 2 {
		t.Fatal(rows, err)
	}
	if rules, err := db.ReviewRules(ctx); err != nil || len(rules) != 1 || rules[0].Version != 2 {
		t.Fatal(rules, err)
	}
	if ok, err := db.ReserveReview(ctx, 2, 1, 10); err != nil || ok {
		t.Fatal(ok, err)
	}
	if ok, err := db.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err = db.CommitRelease(ctx, emptyRelease(2)); err != nil {
		t.Fatal(err)
	}
}

func TestManagementReplicaLegacyPlan(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path, secondary := filepath.Join(dir, "state", "control.db"), filepath.Join(dir, "copy.db")
	key := strings.Repeat("m", 48)
	original, err := Open(ctx, path, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = original.DB.Exec("CREATE TABLE swarm_plans (revision INTEGER PRIMARY KEY, cards BLOB NOT NULL); INSERT INTO swarm_plans VALUES(1,'[]')"); err != nil {
		original.Close()
		t.Fatal(err)
	}
	if err = original.Close(); err != nil {
		t.Fatal(err)
	}
	writer, err := OpenWriter(ctx, path, key, secondary)
	if err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(dir, "restored.db")
	if err = MaterializeReplica(ctx, secondary, restored, key); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, restored, key)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, draft, err := db.ReleaseHistory(ctx, "owner", 2)
	if err != nil || draft != nil || len(rows) != 1 || rows[0].Revision != 1 || rows[0].Trial != nil {
		t.Fatal(rows, draft, err)
	}
	if err = db.CommitRelease(ctx, emptyRelease(1)); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

func BenchmarkManagementRelease(b *testing.B) {
	ctx := b.Context()
	db, err := Open(ctx, filepath.Join(b.TempDir(), "state", "control.db"), strings.Repeat("m", 48))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	for v := 0; b.Loop(); v++ {
		if err = db.CommitRelease(ctx, emptyRelease(v)); err != nil {
			b.Fatal(err)
		}
		if err = db.ConfirmManagement(ctx, ManagementUpdate{"swarm", 0, v + 1}); err != nil {
			b.Fatal(err)
		}
	}
}
