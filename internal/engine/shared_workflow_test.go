package engine

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

// Separate DB handles exercise SQLite's transaction boundary rather than a
// common Go mutex. A paired store deliberately uses a single pinned writer.
func TestSharedBusinessCommitRestartRestore(t *testing.T) {
	ctx := t.Context()
	key := strings.Repeat("x", 48)
	root := t.TempDir()
	path := filepath.Join(root, "control.db")
	open := func(path, secondary string) *store.Store {
		db, err := store.OpenWriter(ctx, path, key, secondary)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	first, second := open(path, ""), open(path, "")
	if _, ok, err := first.ChangePolicy(ctx, model.PolicyChange{ExpectedVersion: 1, Mode: "adaptive", ChallengeEnabled: true, SamplePercent: 100, TTLSeconds: 600}, ""); err != nil || !ok {
		t.Fatal(err)
	}
	obs := model.Observation{EventID: uuid.New(), SensorID: "demo-http", SessionKey: strings.Repeat("a", 64), PeerRef: strings.Repeat("b", 24), Transport: "http", Respond: true, Method: "GET", Target: job.Open}
	race := func(obs model.Observation, dbs ...*store.Store) model.Reply {
		t.Helper()
		type result struct {
			reply  model.Reply
			replay bool
			err    error
		}
		results := make(chan result, 24)
		start := make(chan struct{})
		for i := range cap(results) {
			go func() {
				<-start
				e := Engine{Store: dbs[i%len(dbs)], MaxEvents: 100}
				reply, _, replay, err := e.InteractDelivery(ctx, obs, "", false)
				results <- result{reply, replay, err}
			}()
		}
		close(start)
		var expected model.Reply
		committed := 0
		for i := range cap(results) {
			got := <-results
			if got.err != nil || got.reply.Status != 200 {
				t.Fatalf("delivery %v %+v", got.err, got.reply)
			}
			if i == 0 {
				expected = got.reply
			}
			if got.reply != expected {
				t.Fatal("different business snapshots for identical delivery")
			}
			if !got.replay {
				committed++
			}
		}
		if committed != 1 {
			t.Fatalf("%d commits", committed)
		}
		return expected
	}
	opened := race(obs, first, second)
	var payload struct{ Ticket string }
	if json.Unmarshal([]byte(opened.Body), &payload) != nil || payload.Ticket == "" {
		t.Fatal("ticket missing")
	}
	list := obs
	list.EventID, list.Method, list.Target = uuid.New(), "POST", job.List
	list.JobProof, _ = job.Proof(job.List, payload.Ticket, "")
	listed := race(list, second, first)
	if listed.SessionID != opened.SessionID {
		t.Fatal("business session changed")
	}
	abort := errors.New("synthetic interrupted transaction")
	if err := second.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE sessions SET steps=99 WHERE id=?", listed.SessionID); err != nil {
			return err
		}
		return abort
	}); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	check := func(db *store.Store) {
		t.Helper()
		var steps, events int
		if err := db.DB.QueryRow("SELECT steps,(SELECT count(*) FROM events WHERE session_id=s.id) FROM sessions s WHERE s.id=?", listed.SessionID).Scan(&steps, &events); err != nil || steps != 2 || events != 2 {
			t.Fatalf("steps=%d events=%d err=%v", steps, events, err)
		}
		e := Engine{Store: db, MaxEvents: 100}
		reply, _, replay, err := e.InteractDelivery(ctx, list, "", false)
		if err != nil || !replay || reply != listed {
			t.Fatal("replay changed", err)
		}
		if valid, err := db.VerifyAudit(ctx); err != nil || !valid {
			t.Fatal("audit changed", err)
		}
	}
	check(first)
	if err := errors.Join(first.Close(), second.Close()); err != nil {
		t.Fatal(err)
	}
	secondary := filepath.Join(t.TempDir(), "secondary.db")
	paired := open(path, secondary)
	check(paired)
	third := obs
	third.EventID = uuid.New()
	third.SessionKey = strings.Repeat("c", 64)
	independent := race(third, paired)
	if independent.SessionID == listed.SessionID {
		t.Fatal("independent session merged")
	}
	if err := paired.Close(); err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(t.TempDir(), "restored.db")
	if err := store.MaterializeReplica(ctx, secondary, restored, key); err != nil {
		t.Fatal(err)
	}
	copy := open(restored, "")
	check(copy)
	e := Engine{Store: copy, MaxEvents: 100}
	reply, _, replay, err := e.InteractDelivery(ctx, third, "", false)
	if err != nil || !replay || reply != independent {
		t.Fatal("post-pairing state missing", err)
	}
}
