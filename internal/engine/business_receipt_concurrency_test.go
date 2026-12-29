package engine

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestBusinessReceiptConcurrency(t *testing.T) {
	for _, template := range []string{"purchase-review", "artifact-search"} {
		t.Run(template, func(t *testing.T) { runEnterpriseWorkflow(t, template, verifyReceiptConcurrency) })
	}
}

func receiptEvidence(t *testing.T, registry *nodes.Registry) func(model.Observation) model.Observation {
	t.Helper()
	key, err := registry.EvidenceKey(t.Context(), "pilot")
	if err != nil {
		t.Fatal(err)
	}
	// Retries carry the original encrypted bytes, including after reopening.
	seals := map[string]string{}
	return func(obs model.Observation) model.Observation {
		t.Helper()
		if sealed, ok := seals[obs.EventID.String()]; ok {
			obs.Evidence = sealed
			return obs
		}
		sealed, err := evidence.Capture(key, "192.0.2.20", obs.Transport, "synthetic review", string(obs.Target), obs.EventID, obs.SensorID, nil)
		if err != nil {
			t.Fatal(err)
		}
		obs.Evidence = sealed
		seals[obs.EventID.String()] = sealed
		return obs
	}
}

// Section 6.3 case 06. The two writers use independent handles to the same
// file. The business clock stays inside the first approval window.
func verifyReceiptConcurrency(t *testing.T, template, path string, e *Engine, obs model.Observation, initial job.Object) {
	t.Helper()
	ctx := t.Context()
	key := strings.Repeat("k", 48)
	db := e.Store
	id := obs.EventID.String()
	// Interrupt the final evidence write after the handoff has been consumed
	// in the transaction. No receipt, redemption or confirmation can survive.
	if _, err := db.DB.ExecContext(ctx, `CREATE TRIGGER fail_review_commit AFTER INSERT ON event_evidence
 BEGIN SELECT RAISE(ABORT,'synthetic receipt interruption'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Interact(ctx, obs, "synthetic"); err == nil || !strings.Contains(err.Error(), "synthetic receipt interruption") {
		t.Fatal("expected interrupted receipt", err)
	}
	if _, err := db.DB.ExecContext(ctx, `DROP TRIGGER fail_review_commit`); err != nil {
		t.Fatal(err)
	}

	counts := func(s *store.Store, want int) {
		t.Helper()
		var events, proofs, redemptions, confirmed int
		err := s.DB.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM events WHERE target=?1),
 (SELECT count(*) FROM event_evidence WHERE event_id=?2 AND node_id='pilot' AND sealed<>''),
 (SELECT count(*) FROM workflow_handoffs WHERE redeemed_event=?2),
 (SELECT count(*) FROM workflow_investigation_revisions WHERE destination_event=?2 AND status='confirmed')`, job.Receipt, id).Scan(&events, &proofs, &redemptions, &confirmed)
		if err != nil || events != want || proofs != want || redemptions != want || confirmed != want {
			t.Fatalf("expected %d receipt/event proof/redemption/confirmation, got %d/%d/%d/%d (%v)", want, events, proofs, redemptions, confirmed, err)
		}
	}
	counts(db, 0)
	second, err := store.Open(ctx, path, key)
	if err != nil {
		t.Fatal(err)
	}
	other := *e
	other.Store = second
	type attempt struct {
		reply  model.Reply
		replay bool
		err    error
	}
	start := make(chan struct{})
	results := make(chan attempt, 24)
	var ready sync.WaitGroup
	ready.Add(cap(results))
	for i := range cap(results) {
		go func() {
			writer := e
			if i%2 == 1 {
				writer = &other
			}
			ready.Done()
			<-start
			reply, _, replay, err := writer.InteractDelivery(ctx, obs, "synthetic", false)
			results <- attempt{reply, replay, err}
		}()
	}
	ready.Wait()
	close(start)
	var original model.Reply
	committed := 0
	for i := range cap(results) {
		got := <-results
		if i == 0 {
			original = got.reply
		}
		if got.err != nil || got.reply.Status != 200 || got.reply != original {
			t.Errorf("delivery %d status=%d replay=%t err=%v", i, got.reply.Status, got.replay, got.err)
		}
		if !got.replay {
			committed++
		}
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if committed != 1 || t.Failed() {
		t.Fatalf("final receipt committed %d times", committed)
	}
	var receipt struct {
		Receipt string
		Object  job.Object
	}
	if err := json.Unmarshal([]byte(original.Body), &receipt); err != nil {
		t.Fatal(err)
	}
	obj := receipt.Object
	if obj.ID != initial.ID || obj.Business == nil || obj.Business.Record == nil || obj.Revision != 1 || obj.Business.Edition != 42 || obj.Business.Status != "approved" ||
		obj.Business.ContentSHA256 == "" || obj.Business.ContentSHA256 != initial.Business.ContentSHA256 || !reflect.DeepEqual(obj.Business.Record, initial.Business.Record) {
		t.Fatal("receipt diverged from the approved object")
	}
	if template == "purchase-review" {
		p := obj.Business.Record.Purchase
		if receipt.Receipt != "purchase_review" || p == nil || p.Number != "PO-000042" || p.Units != 48 || p.Amount != 3120 || p.Reserved != 3120 || p.Allocated != 48 || p.Budget-p.Reserved != 1880 {
			t.Fatal("wrong purchase reservation")
		}
	} else if receipt.Receipt != "artifact_review" || obj.Business.Record.Location != "releases/42/manifest.json" {
		t.Fatal("wrong artifact manifest")
	}
	check := func(s *store.Store) {
		t.Helper()
		writer := *e
		writer.Store = s
		changed := obs
		changed.PeerRef = strings.Repeat("d", 24)
		if _, err := writer.Interact(ctx, changed, "synthetic"); !errors.Is(err, ErrDuplicateContent) {
			t.Fatal("expected content conflict", err)
		}
		got, _, replay, err := writer.InteractDelivery(ctx, obs, "synthetic", false)
		if err != nil || !replay || got != original {
			t.Fatal("original receipt was lost or altered", err)
		}
		counts(s, 1)
		if err := s.Read(ctx, func(tx *sql.Tx) error {
			tasks, err := store.WorkflowTasksTx(ctx, tx, original.SessionID)
			if err != nil {
				return err
			}
			if len(tasks) != 1 || len(tasks[0].Edges) != 2 || len(tasks[0].Sessions) != 3 {
				return errors.New("unexpected tasks or handoffs")
			}
			d, err := store.WorkflowDeploymentTx(ctx, tx, "pilot")
			if err != nil {
				return err
			}
			if !d.Loaded || d.Definition.Enterprise == nil {
				return errors.New("lost deployment")
			}
			live, r := d.Definition.Enterprise.ProjectAt("http", writer.clock())
			if r != 1 || !reflect.DeepEqual(live.Record, initial.Business.Record) {
				return errors.New("retries changed the live reservation or manifest")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.VerifyAudit(ctx); err != nil || !ok {
			t.Fatal("invalid audit log", err)
		}
	}
	check(db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	e.Store = nil
	secondary := filepath.Join(t.TempDir(), "secondary.db")
	reopened, err := store.OpenWriter(ctx, path, key, secondary)
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer func() {
			if err := reopened.Close(); err != nil {
				t.Fatal(err)
			}
		}()
		check(reopened)
	}()
	restoredPath := filepath.Join(t.TempDir(), "restored.db")
	if err := store.MaterializeReplica(ctx, secondary, restoredPath, key); err != nil {
		t.Fatal(err)
	}
	restored, err := store.Open(ctx, restoredPath, key)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	check(restored)
	t.Log("24 deliveries, 1 commit, 23 replays, 1 receipt, 1 proof, 1 confirmation. Unchanged after conflict, restart and replica restore.")
}
