package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestReadOnlyReviewClaimTwoConnectionsExpiryAndVersionFence(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state", "control.db")
	key := strings.Repeat("r", 48)
	one, err := Open(ctx, path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer one.Close()
	options := []byte(`{"enabled":true,"assist":false,"task":"check_event_gap","triggers":["visit"],"cooldown":0}`)
	if err := one.SaveReviewRule(ctx, RuleChange{Slot: 1, Options: options}); err != nil {
		t.Fatal(err)
	}
	if err := one.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 VALUES('2e51a1e0-3b3d-4ae2-a62a-19073517bb30','fixture-http','fixture','private','http',1,1,1,'observed',0,'unknown','[]','','','[]');
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES('3d795848-0dc2-402e-a0cc-9ccca4ac467e','2e51a1e0-3b3d-4ae2-a62a-19073517bb30',1,1,'status','GET','[]','observed',0,'{}')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	two, err := Open(ctx, path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer two.Close()
	owners := []string{uuid.NewString(), uuid.NewString()}
	if _, err := one.DB.Exec(`CREATE TRIGGER stop_review_claim BEFORE INSERT ON audit WHEN NEW.action='review_claim_acquired' BEGIN SELECT RAISE(ABORT,'claim audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if _, won, err := one.ClaimReadOnlyReview(ctx, ReviewClaimRequest{Slot: 1, Version: 1, Owner: owners[0]}); err == nil || won {
		t.Fatal("claim survived failed signed acquisition", err)
	}
	if _, err := one.DB.Exec(`DROP TRIGGER stop_review_claim`); err != nil {
		t.Fatal(err)
	}
	type result struct {
		claim ReadOnlyReviewClaim
		won   bool
		err   error
		index int
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for index, db := range []*Store{one, two} {
		go func() {
			<-start
			claim, won, err := db.ClaimReadOnlyReview(ctx, ReviewClaimRequest{Slot: 1, Version: 1, Owner: owners[index]})
			results <- result{claim, won, err, index}
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.won == b.won {
		t.Fatalf("claims a=%v b=%v", a.err, b.err)
	}
	first := a
	if b.won {
		first = b
	}
	if first.claim.Generation != 1 {
		t.Fatal("first generation", first.claim.Generation)
	}
	currentStore := []*Store{one, two}[first.index]
	otherStore := []*Store{one, two}[1-first.index]
	idempotent, won, err := currentStore.ClaimReadOnlyReview(ctx, ReviewClaimRequest{Slot: 1, Version: 1, Owner: owners[first.index]})
	if err != nil || !won || idempotent != first.claim {
		t.Fatal("exact claim retry changed generation", idempotent, err)
	}
	var count int
	if err := one.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='review_claim_acquired'`).Scan(&count); err != nil || count != 1 {
		t.Fatal("concurrent or idempotent claim produced duplicate signed acquisition", err, count)
	}
	if err := currentStore.Write(ctx, func(tx *sql.Tx) error { return currentStore.releaseReadOnlyReviewClaimTx(ctx, tx, first.claim, 1) }); !errors.Is(err, ErrReviewClaimStale) {
		t.Fatal("claim released before cursor CAS", err)
	}
	if wait := time.Until(time.UnixMilli(first.claim.ExpiresMS)); wait > 0 {
		time.Sleep(wait + 10*time.Millisecond)
	}
	second, won, err := otherStore.ClaimReadOnlyReview(ctx, ReviewClaimRequest{Slot: 1, Version: 1, Owner: owners[1-first.index]})
	if err != nil || !won || second.Generation != 2 {
		t.Fatal("expired claim takeover failed", second, err)
	}
	check := func(db *Store, claim ReadOnlyReviewClaim, version int) error {
		return db.Write(ctx, func(tx *sql.Tx) error {
			return db.checkReadOnlyReviewClaimTx(ctx, tx, claim, ReviewBatch{Slot: 1, Version: version, End: 1})
		})
	}
	if err := check(currentStore, first.claim, 1); !errors.Is(err, ErrReviewClaimStale) {
		t.Fatal("old owner remained authorized after takeover", err)
	}
	if err := check(otherStore, second, 1); err != nil {
		t.Fatal("current owner rejected", err)
	}
	if err := one.SaveReviewRule(ctx, RuleChange{Slot: 1, Expected: 1, Options: options, BacklogMode: "resume"}); err != nil {
		t.Fatal(err)
	}
	third, won, err := currentStore.ClaimReadOnlyReview(ctx, ReviewClaimRequest{Slot: 1, Version: 2, Owner: uuid.NewString()})
	if err != nil || !won || third.Generation != 3 {
		t.Fatal("rule replacement did not fence current owner", third, err)
	}
	if err := check(otherStore, second, 1); !errors.Is(err, ErrReviewClaimStale) && !errors.Is(err, ErrReviewVersion) {
		t.Fatal("old-version worker remained authorized", err)
	}
	if err := check(currentStore, third, 2); err != nil {
		t.Fatal("new version owner rejected", err)
	}
	disabled := []byte(`{"enabled":false,"assist":false,"task":"check_event_gap","triggers":["visit"],"cooldown":0}`)
	if err := one.SaveReviewRule(ctx, RuleChange{Slot: 1, Expected: 2, Options: disabled, BacklogMode: "pause"}); err != nil {
		t.Fatal(err)
	}
	if _, won, err := otherStore.ClaimReadOnlyReview(ctx, ReviewClaimRequest{Slot: 1, Version: 3, Owner: uuid.NewString()}); won || !errors.Is(err, ErrReviewVersion) {
		t.Fatal("disabled rule acquired claim", err)
	}
	if err := check(currentStore, third, 2); !errors.Is(err, ErrReviewVersion) && !errors.Is(err, ErrReviewClaimStale) {
		t.Fatal("disabled rule left prior owner authorized", err)
	}
	if err := one.SaveReviewRule(ctx, RuleChange{Slot: 1, Expected: 3, Options: options, BacklogMode: "resume"}); err != nil {
		t.Fatal(err)
	}
	fourth, won, err := otherStore.ClaimReadOnlyReview(ctx, ReviewClaimRequest{Slot: 1, Version: 4, Owner: uuid.NewString()})
	if err != nil || !won || fourth.Generation != 4 {
		t.Fatal("resumption reused stopped owner generation", fourth, err)
	}
	if err := one.SaveReviewRule(ctx, RuleChange{Slot: 2, Options: []byte(`{"enabled":true,"assist":true}`)}); err != nil {
		t.Fatal(err)
	}
	if _, won, err := one.ClaimReadOnlyReview(ctx, ReviewClaimRequest{Slot: 2, Version: 1, Cursor: 1, Owner: uuid.NewString()}); won || !errors.Is(err, ErrReviewVersion) {
		t.Fatal("assisted rule gained read-only claim", err)
	}
	if ok, err := one.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal("claim audit chain", err)
	}
	var ownerRawCount int
	if err := one.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit WHERE action='review_claim_acquired' AND (detail LIKE ? OR detail LIKE ?)`, "%"+owners[0]+"%", "%"+owners[1]+"%").Scan(&ownerRawCount); err != nil || ownerRawCount != 0 {
		t.Fatal("private owner capability exposed in audit", err)
	}
}

func TestReadOnlyReviewClaimPairedRestoreRetainsGeneration(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	primary, secondary, restored := filepath.Join(dir, "state", "control.db"), filepath.Join(dir, "copy.db"), filepath.Join(dir, "restored.db")
	key := strings.Repeat("r", 48)
	s, err := OpenWriter(ctx, primary, key, secondary)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// Ordinary status observations do not qualify for this anomaly-only
	// rule. Its empty but fully scanned batch still releases the real claim
	// with the same transaction as its authoritative cursor.
	options := []byte(`{"enabled":true,"assist":false,"task":"check_event_gap","triggers":["anomaly"]}`)
	if err := s.SaveReviewRule(ctx, RuleChange{Slot: 1, Options: options}); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 VALUES('2e51a1e0-3b3d-4ae2-a62a-19073517bb30','fixture-http','fixture','private','http',1,1,1,'observed',0,'unknown','[]','','','[]');
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES('3d795848-0dc2-402e-a0cc-9ccca4ac467e','2e51a1e0-3b3d-4ae2-a62a-19073517bb30',1,1,'status','GET','[]','observed',0,'{}');
 INSERT INTO requests(event_id,fingerprint) VALUES('3d795848-0dc2-402e-a0cc-9ccca4ac467e',?)`, reviewRunDigest([]byte("synthetic status request 1")))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	first, won, err := s.ClaimReadOnlyReview(ctx, ReviewClaimRequest{Slot: 1, Version: 1, Owner: uuid.NewString()})
	if err != nil || !won {
		t.Fatal(first, err)
	}
	if err := s.CommitReviewBatch(ctx, ReviewBatch{Slot: 1, Version: 1, End: 1}); !errors.Is(err, ErrReviewClaimStale) {
		t.Fatal("enabled read-only cursor committed without claim", err)
	}
	if err := s.CommitReviewBatch(ctx, ReviewBatch{Slot: 1, Version: 1, End: 1, Claim: &first}); err != nil {
		t.Fatal("claimed ordinary empty commit", err)
	}
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE sessions SET steps=2,last_seen=2 WHERE id='2e51a1e0-3b3d-4ae2-a62a-19073517bb30';
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES('80f93507-e5ec-497c-bd02-b0fc0390d019','2e51a1e0-3b3d-4ae2-a62a-19073517bb30',2,2,'status','GET','[]','observed',0,'{}');
 INSERT INTO requests(event_id,fingerprint) VALUES('80f93507-e5ec-497c-bd02-b0fc0390d019',?)`, reviewRunDigest([]byte("synthetic status request 2")))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	second, won, err := s.ClaimReadOnlyReview(ctx, ReviewClaimRequest{Slot: 1, Version: 1, Cursor: 1, Owner: uuid.NewString()})
	if err != nil || !won || second.Generation != 2 {
		t.Fatal(second, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := MaterializeReplica(ctx, secondary, restored, key); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, restored, key)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var generation, cursor int64
	var active bool
	if err := db.DB.QueryRow(`SELECT generation,cursor,active FROM review_readonly_claims WHERE slot=1`).Scan(&generation, &cursor, &active); err != nil || generation != 2 || cursor != 1 || !active {
		t.Fatal("active claim not restored", generation, cursor, active, err)
	}
	if err := db.SaveReviewRule(ctx, RuleChange{Slot: 1, Expected: 1, Options: options, BacklogMode: "resume"}); err != nil {
		t.Fatal(err)
	}
	third, won, err := db.ClaimReadOnlyReview(ctx, ReviewClaimRequest{Slot: 1, Version: 2, Cursor: 1, Owner: uuid.NewString()})
	if err != nil || !won || third.Generation != 3 {
		t.Fatal("restored generation reused", third, err)
	}
	if err := db.CommitReviewBatch(ctx, ReviewBatch{Slot: 1, Version: 1, Cursor: 1, End: 2, Claim: &second}); !errors.Is(err, ErrReviewClaimStale) && !errors.Is(err, ErrReviewVersion) {
		t.Fatal("stale restored claim permitted commit", err)
	}
	if err := db.CommitReviewBatch(ctx, ReviewBatch{Slot: 1, Version: 2, Cursor: 1, End: 2, Claim: &third}); err != nil {
		t.Fatal(err)
	}
	if err := db.DB.QueryRow(`SELECT generation,cursor,active FROM review_readonly_claims WHERE slot=1`).Scan(&generation, &cursor, &active); err != nil || generation != 3 || cursor != 2 || active {
		t.Fatal("restored completion did not release correct generation", generation, cursor, active, err)
	}
	if ok, err := db.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal("paired claim audit", err)
	}
}
