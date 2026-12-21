package delivery

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/insider"
	"github.com/google/uuid"
)

func testAgentAction() insider.Action {
	return insider.Action{
		EventID: uuid.NewString(), AgentID: "review-agent", Principal: "ci-bot",
		ExecutionID: uuid.NewString(), Action: "read", Resource: "/workspace/catalog",
		ObservedAt: float64(time.Now().UnixNano()) / 1e9,
	}
}

func TestAgentOutboxQuarantinesCorruptHeadAndReturnsHealthyTail(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name string
		raw  string
	}{
		{name: "invalid JSON", raw: "{\"event_id\":"},
		{name: "identity mismatch", raw: "{\"event_id\":\"00000000-0000-4000-8000-000000000001\",\"agent_id\":\"review-agent\",\"principal\":\"ci-bot\",\"execution_id\":\"run-1\",\"action\":\"read\",\"resource\":\"/workspace/catalog\",\"observed_at\":1}"},
	} {
		t.Run(test.name, func(t *testing.T) {
			outbox, err := OpenAgentOutbox(ctx, filepath.Join(t.TempDir(), "agent-outbox.db"), 10)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = outbox.Close() })
			damaged, healthy := testAgentAction(), testAgentAction()
			if err := outbox.Put(ctx, damaged); err != nil {
				t.Fatal(err)
			}
			if err := outbox.Put(ctx, healthy); err != nil {
				t.Fatal(err)
			}
			var created float64
			if err := outbox.DB.QueryRowContext(ctx, "SELECT created FROM agent_outbox WHERE id=?", damaged.EventID).Scan(&created); err != nil {
				t.Fatal(err)
			}
			if _, err := outbox.DB.ExecContext(ctx, "UPDATE agent_outbox SET payload=? WHERE id=?", test.raw, damaged.EventID); err != nil {
				t.Fatal(err)
			}
			batch, err := outbox.Batch(ctx)
			if err != nil || len(batch) != 1 || batch[0].EventID != healthy.EventID {
				t.Fatalf("healthy tail did not advance: batch=%+v err=%v", batch, err)
			}
			var retained, reason string
			var retainedCreated, failed float64
			if err := outbox.DB.QueryRowContext(ctx, "SELECT payload,reason,created,failed FROM agent_deadletter WHERE id=?", damaged.EventID).Scan(&retained, &reason, &retainedCreated, &failed); err != nil {
				t.Fatal(err)
			}
			if retained != test.raw || reason != "stored_payload_invalid" || retainedCreated != created || failed <= 0 {
				t.Fatalf("dead-letter provenance lost: payload=%q reason=%q created=%v failed=%v", retained, reason, retainedCreated, failed)
			}
			pending, err := outbox.Pending(ctx)
			if err != nil || pending != 1 {
				t.Fatalf("quarantine occupancy: pending=%d err=%v", pending, err)
			}
			again, err := outbox.Batch(ctx)
			if err != nil || len(again) != 1 || again[0].EventID != healthy.EventID {
				t.Fatalf("healthy action not replayable: batch=%+v err=%v", again, err)
			}
		})
	}
}

func TestAgentOutboxKeepsSourceWhenDeadLetterIDHasDifferentPayload(t *testing.T) {
	ctx := context.Background()
	outbox, err := OpenAgentOutbox(ctx, filepath.Join(t.TempDir(), "agent-outbox.db"), 10)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = outbox.Close() })
	action := testAgentAction()
	if err := outbox.Put(ctx, action); err != nil {
		t.Fatal(err)
	}
	const damaged = "{invalid-source"
	const retained = "{older-dead-letter"
	if _, err := outbox.DB.ExecContext(ctx, "UPDATE agent_outbox SET payload=? WHERE id=?", damaged, action.EventID); err != nil {
		t.Fatal(err)
	}
	if _, err := outbox.DB.ExecContext(ctx,
		"INSERT INTO agent_deadletter(id,payload,reason,created,failed) VALUES(?,?,?,?,?)",
		action.EventID, retained, "control_422", 10, 11); err != nil {
		t.Fatal(err)
	}
	if _, err := outbox.Batch(ctx); err == nil {
		t.Fatal("conflicting dead-letter payload was silently accepted")
	}
	var queued, existing, reason string
	if err := outbox.DB.QueryRowContext(ctx, "SELECT payload FROM agent_outbox WHERE id=?", action.EventID).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if err := outbox.DB.QueryRowContext(ctx, "SELECT payload,reason FROM agent_deadletter WHERE id=?", action.EventID).Scan(&existing, &reason); err != nil {
		t.Fatal(err)
	}
	if queued != damaged || existing != retained || reason != "control_422" {
		t.Fatalf("conflict changed evidence: queued=%q dead_letter=%q reason=%q", queued, existing, reason)
	}
}
