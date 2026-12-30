package world

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func createLedgerFixture(t *testing.T) (*Ledger, string, map[string]string) {
	t.Helper()
	roles := []LedgerRole{LedgerBuyer, LedgerFinance, LedgerWarehouse, LedgerScheduler, LedgerAdmin, LedgerAuditor}
	spec := LedgerSpec{Version: LedgerVersion, WorldID: "world-synthetic", Site: "paperco", Clock: 1800000000, BudgetCents: 2000,
		Items: []LedgerItemSpec{{ID: "item-paper", OnHandUnits: 10, UnitCents: 100}}}
	tokens := map[string]string{}
	for i, role := range roles {
		id := "actor-" + string(role)
		spec.Actors = append(spec.Actors, LedgerActorSpec{ID: id, Role: role})
		tokens[id] = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 32))
	}
	// A second buyer demonstrates ownership checks independently of the role.
	spec.Actors = append(spec.Actors, LedgerActorSpec{ID: "actor-buyer-other", Role: LedgerBuyer})
	tokens["actor-buyer-other"] = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))
	dir, err := privatefile.MkdirTemp(t.TempDir(), "world-")
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := CreateLedger(t.Context(), dir, spec, tokens)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ledger.Close() })
	return ledger, dir, tokens
}

func credential(tokens map[string]string, name string) LedgerCredential {
	id := "actor-" + name
	return LedgerCredential{Actor: id, Token: tokens[id]}
}

func TestLedgerDurableWorkflowAndRebuild(t *testing.T) {
	ledger, dir, tokens := createLedgerFixture(t)
	ctx := t.Context()
	auditor := credential(tokens, "auditor")
	state := func() LedgerState {
		t.Helper()
		s, err := ledger.Snapshot(ctx, auditor)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	apply := func(actor string, c LedgerCommand) LedgerEvent {
		t.Helper()
		c.ExpectedWorldRevision = state().Revision
		r, err := ledger.Apply(ctx, credential(tokens, actor), c)
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		if r.Sequence != c.ExpectedWorldRevision+1 || r.SHA256 == "" {
			t.Fatal(r)
		}
		return r
	}
	reject := func(actor string, command LedgerCommand, want error) {
		t.Helper()
		before := state()
		command.ExpectedWorldRevision = before.Revision
		if _, err := ledger.Apply(ctx, credential(tokens, actor), command); !errors.Is(err, want) {
			t.Fatalf("expected %v: %s: %v", want, command.ID, err)
		}
		if !reflect.DeepEqual(before, state()) {
			t.Fatalf("failed command altered state: %s", command.ID)
		}
	}
	draft := func(id string, units, due int64) LedgerEvent {
		return apply("buyer", LedgerCommand{ID: "cmd-draft-" + id, Action: LedgerDraft, OrderID: "order-" + id, ItemID: "item-paper", Units: units, Deadline: due})
	}
	step := func(actor, id string, action LedgerAction, rev int64) LedgerEvent {
		return apply(actor, LedgerCommand{ID: "cmd-" + string(action) + "-" + id, Action: action, OrderID: "order-" + id, ExpectedOrderRevision: rev})
	}
	due := state().Clock + 3600
	first := draft("a", 4, due)
	reject("buyer-other", LedgerCommand{ID: "cmd-owner-denied", Action: LedgerSubmit, OrderID: "order-a", ExpectedOrderRevision: 1}, ErrLedgerPermission)
	step("buyer", "a", LedgerSubmit, 1)
	reject("buyer", LedgerCommand{ID: "cmd-role-denied", Action: LedgerApprove, OrderID: "order-a", ExpectedOrderRevision: 2}, ErrLedgerPermission)
	step("finance", "a", LedgerApprove, 2)
	step("warehouse", "a", LedgerAllocate, 3)
	if s := state(); s.Budget.ReservedCents != 400 || s.Items[0].ReservedUnits != 4 || s.Items[0].OnHandUnits != 10 {
		t.Fatalf("allocation must reserve rather than consume: %+v", s)
	}
	step("warehouse", "a", LedgerReceive, 4)
	if s := state(); s.Budget.SpentCents != 400 || s.Budget.ReservedCents != 0 || s.Items[0].ReservedUnits != 0 || s.Items[0].OnHandUnits != 6 || s.Orders[0].Status != OrderReceived {
		t.Fatalf("receive mismatch: %+v", s)
	}
	// Replay the exact original command after a later world revision.
	if r, err := ledger.Apply(ctx, credential(tokens, "buyer"), first.Command); err != nil || !reflect.DeepEqual(r, first) || state().Revision != 5 {
		t.Fatalf("invalid replay: %+v %v", r, err)
	}
	reject("buyer", LedgerCommand{ID: first.Command.ID, Action: LedgerDraft, OrderID: "order-a", ItemID: "item-paper", Units: 1, Deadline: due}, ErrLedgerConflict)
	if _, err := ledger.Apply(ctx, LedgerCredential{Actor: "actor-buyer", Token: tokens["actor-finance"]}, first.Command); !errors.Is(err, ErrLedgerPermission) {
		t.Fatal("foreign actor token accepted", err)
	}
	// Stock/finance are distinct constraints. A submitted order can reserve
	// funds even when warehouse allocation is unavailable, then cancel cleanly.
	draft("b", 7, due)
	step("buyer", "b", LedgerSubmit, 1)
	step("finance", "b", LedgerApprove, 2)
	reject("warehouse", LedgerCommand{ID: "cmd-stock-denied", Action: LedgerAllocate, OrderID: "order-b", ExpectedOrderRevision: 3}, ErrLedgerRule)
	step("finance", "b", LedgerCancel, 3)
	draft("c", 2, due)
	step("buyer", "c", LedgerSubmit, 1)
	step("finance", "c", LedgerReject, 2)
	draft("d", 3, due)
	step("buyer", "d", LedgerSubmit, 1)
	step("finance", "d", LedgerApprove, 2)
	step("warehouse", "d", LedgerAllocate, 3)
	draft("e", 100, due)
	step("buyer", "e", LedgerSubmit, 1)
	reject("finance", LedgerCommand{ID: "cmd-budget-denied", Action: LedgerApprove, OrderID: "order-e", ExpectedOrderRevision: 2}, ErrLedgerRule)
	if s := state(); s.Budget.ReservedCents != 300 || s.Budget.SpentCents != 400 || s.Items[0].ReservedUnits != 3 {
		t.Fatalf("prior cancel/reject or failed command leaked resources: %+v", s)
	}
	advance := apply("scheduler", LedgerCommand{ID: "cmd-business-day-end", Action: LedgerAdvance, AdvanceTo: due})
	if !slices.Equal(advance.ChangedOrders, []string{"order-d", "order-e"}) {
		t.Fatal("expiry not deterministic", advance)
	}
	if s := state(); s.Orders[1].Status != OrderCancelled || s.Orders[2].Status != OrderRejected || s.Orders[3].Status != OrderExpired || s.Orders[4].Status != OrderExpired ||
		s.Budget.SpentCents != 400 || s.Budget.ReservedCents != 0 || s.Items[0].ReservedUnits != 0 || s.Items[0].OnHandUnits != 6 {
		t.Fatalf("expiry release mismatch: %+v", s)
	}
	apply("administrator", LedgerCommand{ID: "cmd-revoke-buyer", Action: LedgerRevoke, TargetActor: "actor-buyer"})
	if _, err := ledger.Apply(ctx, credential(tokens, "buyer"), first.Command); !errors.Is(err, ErrLedgerPermission) {
		t.Fatal("revoked actor replay accepted", err)
	}
	if _, err := ledger.Snapshot(ctx, credential(tokens, "buyer")); !errors.Is(err, ErrLedgerPermission) {
		t.Fatal("revoked actor snapshot accepted", err)
	}
	if _, err := ledger.History(ctx, credential(tokens, "finance"), 0, 5); !errors.Is(err, ErrLedgerPermission) {
		t.Fatal("unauthorized history read", err)
	}
	before := state()
	verified, err := ledger.Verify(ctx, auditor)
	if err != nil || verified.Revision != before.Revision || verified.Events != before.Revision || verified.StateSHA256 != ledgerDigest(before) {
		t.Fatalf("history reconstruction: %+v %v", verified, err)
	}
	page, err := ledger.History(ctx, auditor, 0, 3)
	if err != nil || len(page) != 3 || page[0].SHA256 != first.SHA256 || page[2].Sequence != 3 {
		t.Fatalf("bad history page: %+v %v", page, err)
	}
	if err := ledger.Close(); err != nil {
		t.Fatal(err)
	}
	ledger, err = OpenLedger(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	if after := state(); !reflect.DeepEqual(before, after) {
		t.Fatalf("state lost after restart: %+v", after)
	}
	rebuilt, err := ledger.Verify(ctx, auditor)
	if err != nil || rebuilt != verified {
		t.Fatalf("restart verification: %+v %v", rebuilt, err)
	}
	// A damaged early event may leave the last materialized state intact,
	// but independent replay must detect the discrepancy.
	if _, err := ledger.db.ExecContext(ctx, "UPDATE ledger_events SET event='{}' WHERE seq=2"); err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.Verify(ctx, auditor); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("corrupted history accepted", err)
	}
}

func TestLedgerConcurrentTransactions(t *testing.T) {
	ledger, dir, tokens := createLedgerFixture(t)
	var spec LedgerSpec
	var raw []byte
	if err := ledger.db.QueryRowContext(t.Context(), "SELECT spec FROM ledger_world WHERE id=1").Scan(&raw); err != nil || json.Unmarshal(raw, &spec) != nil {
		t.Fatal("unable to read valid existing genesis", err)
	}
	if _, err := CreateLedger(t.Context(), dir, spec, tokens); !errors.Is(err, ErrLedgerConflict) {
		t.Fatal("existing valid world reinitialization did not conflict", err)
	}
	other, err := OpenLedger(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i, instance := range []*Ledger{ledger, other} {
		wg.Add(1)
		go func(i int, db *Ledger) {
			defer wg.Done()
			id := []string{"first", "second"}[i]
			_, err := db.Apply(context.Background(), credential(tokens, "buyer"), LedgerCommand{ID: "cmd-" + id, Action: LedgerDraft, OrderID: "order-" + id, ItemID: "item-paper", Units: 4, Deadline: 1800003600})
			results <- err
		}(i, instance)
	}
	wg.Wait()
	close(results)
	var accepted, conflicted int
	for err := range results {
		switch {
		case err == nil:
			accepted++
		case errors.Is(err, ErrLedgerConflict):
			conflicted++
		default:
			t.Fatal(err)
		}
	}
	if accepted != 1 || conflicted != 1 {
		t.Fatal(accepted, conflicted)
	}
	state, err := other.Snapshot(t.Context(), credential(tokens, "auditor"))
	if err != nil || len(state.Orders) != 1 || state.Revision != 1 {
		t.Fatalf("inconsistent cross-connection state: %+v %v", state, err)
	}
	if _, err := other.Verify(t.Context(), credential(tokens, "auditor")); err != nil {
		t.Fatal(err)
	}
	// Concurrent deliveries of one exact command are one business effect,
	// even if the second connection sees a now-stale expected version.
	retry := LedgerCommand{ID: "cmd-repeat", Action: LedgerDraft, ExpectedWorldRevision: 1, OrderID: "order-repeat", ItemID: "item-paper", Units: 3, Deadline: 1800003600}
	type receipt struct {
		value LedgerEvent
		err   error
	}
	receipts := make(chan receipt, 2)
	for _, instance := range []*Ledger{ledger, other} {
		wg.Add(1)
		go func(db *Ledger) {
			defer wg.Done()
			event, err := db.Apply(context.Background(), credential(tokens, "buyer"), retry)
			receipts <- receipt{event, err}
		}(instance)
	}
	wg.Wait()
	first, second := <-receipts, <-receipts
	if first.err != nil || second.err != nil || first.value.SHA256 == "" || !reflect.DeepEqual(first.value, second.value) {
		t.Fatal("concurrent retry did not return a shared receipt", first, second)
	}
	if report, err := ledger.Verify(t.Context(), credential(tokens, "auditor")); err != nil || report.Events != 2 {
		t.Fatal("concurrent retry created extra events", report, err)
	}
	if _, err := OpenLedger(t.Context(), filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing database opened")
	}
}

func TestLedgerPreviewUsesAuthorityWithoutMutation(t *testing.T) {
	ledger, _, tokens := createLedgerFixture(t)
	ctx := t.Context()
	buyer, auditor := credential(tokens, "buyer"), credential(tokens, "auditor")
	before, err := ledger.Snapshot(ctx, auditor)
	if err != nil {
		t.Fatal(err)
	}
	command := LedgerCommand{ID: "cmd-preview-draft", Action: LedgerDraft, OrderID: "order-preview", ItemID: "item-paper", Units: 4, Deadline: before.Clock + 3600}
	preview, err := ledger.Preview(ctx, buyer, command)
	if err != nil || preview.BeforeSHA256 != ledgerDigest(before) || preview.NextState.Revision != 1 ||
		len(preview.NextState.Orders) != 1 || preview.NextState.Orders[0].Status != OrderDraft || preview.NextState.Orders[0].PriceCents != 400 ||
		preview.AfterSHA256 != ledgerDigest(preview.NextState) {
		t.Fatalf("incorrect preview: %+v %v", preview, err)
	}
	if _, err := ledger.Preview(ctx, credential(tokens, "finance"), command); !errors.Is(err, ErrLedgerPermission) {
		t.Fatal("preview did not enforce role", err)
	}
	if checked, err := ledger.Verify(ctx, auditor); err != nil || checked.Events != 0 || checked.StateSHA256 != preview.BeforeSHA256 {
		t.Fatal("preview changed actual state or history", checked, err)
	}
	actual, err := ledger.Apply(ctx, buyer, command)
	if err != nil || actual.AfterSHA256 != preview.AfterSHA256 {
		t.Fatal("actual application differs from valid preview", actual, err)
	}
	if _, err := ledger.Preview(ctx, buyer, command); !errors.Is(err, ErrLedgerConflict) {
		t.Fatal("preview reused committed command", err)
	}
	command.ID, command.OrderID = "cmd-new-preview", "order-new-preview"
	if _, err := ledger.Preview(ctx, buyer, command); !errors.Is(err, ErrLedgerConflict) {
		t.Fatal("preview accepted stale world version", err)
	}
	if checked, err := ledger.Verify(ctx, auditor); err != nil || checked.Events != 1 || checked.StateSHA256 != actual.AfterSHA256 {
		t.Fatal("rejected preview changed actual state", checked, err)
	}
}

func TestLedgerRejectsSchemaDrift(t *testing.T) {
	ledger, dir, tokens := createLedgerFixture(t)
	ctx := t.Context()
	auditor := credential(tokens, "auditor")
	initial, err := ledger.Verify(ctx, auditor)
	if err != nil {
		t.Fatal(err)
	}
	var trusted int
	if err := ledger.db.QueryRowContext(ctx, "PRAGMA trusted_schema").Scan(&trusted); err != nil || trusted != 0 {
		t.Fatal("trusted_schema was not disabled", trusted, err)
	}
	for _, change := range [][2]string{
		{"CREATE TABLE unexpected (id INTEGER)", "DROP TABLE unexpected"},
		{"CREATE INDEX extra_seq ON ledger_events(seq)", "DROP INDEX extra_seq"},
		{"CREATE TRIGGER extra_event BEFORE INSERT ON ledger_events BEGIN SELECT 1; END", "DROP TRIGGER extra_event"},
		{"PRAGMA user_version=2", "PRAGMA user_version=1"},
	} {
		if _, err := ledger.db.ExecContext(ctx, change[0]); err != nil {
			t.Fatal(err)
		}
		if _, err := ledger.Snapshot(ctx, auditor); !errors.Is(err, ErrLedgerIntegrity) {
			t.Fatalf("open connection accepted layout change %q: %v", change[0], err)
		}
		if other, err := OpenLedger(ctx, dir); !errors.Is(err, ErrLedgerIntegrity) {
			if other != nil {
				other.Close()
			}
			t.Fatalf("reopen accepted layout change %q: %v", change[0], err)
		}
		if _, err := ledger.db.ExecContext(ctx, change[1]); err != nil {
			t.Fatal(err)
		}
		if report, err := ledger.Verify(ctx, auditor); err != nil || report != initial {
			t.Fatal("original state failed verification after restoring layout", report, err)
		}
	}
	if _, err := ledger.db.ExecContext(ctx, "UPDATE ledger_world SET current_sha=? WHERE id=1", initial.GenesisSHA256); err != nil {
		t.Fatal(err)
	}
	if other, err := OpenLedger(ctx, dir); !errors.Is(err, ErrLedgerIntegrity) {
		if other != nil {
			other.Close()
		}
		t.Fatal("schema-valid but inconsistent state accepted on reopen", err)
	}
	if _, err := ledger.db.ExecContext(ctx, "UPDATE ledger_world SET current_sha=? WHERE id=1", initial.StateSHA256); err != nil {
		t.Fatal(err)
	}
	if report, err := ledger.Verify(ctx, auditor); err != nil || report != initial {
		t.Fatal("state verification failed after restoring original digest", report, err)
	}
	if _, err := ledger.db.ExecContext(ctx, "ALTER TABLE ledger_events ADD COLUMN unexpected INTEGER"); err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.Verify(ctx, auditor); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("modified table DDL accepted", err)
	}
}

func TestLedgerSingleConcurrentInitialization(t *testing.T) {
	ledger, _, tokens := createLedgerFixture(t)
	var raw []byte
	var spec LedgerSpec
	if err := ledger.db.QueryRowContext(t.Context(), "SELECT spec FROM ledger_world WHERE id=1").Scan(&raw); err != nil || json.Unmarshal(raw, &spec) != nil {
		t.Fatal("read genesis", err)
	}
	dir, err := privatefile.MkdirTemp(t.TempDir(), "concurrent-ledger-")
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			created, err := CreateLedger(context.Background(), dir, spec, tokens)
			if created != nil {
				_ = created.Close()
			}
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	var accepted, conflicts int
	for err := range results {
		switch {
		case err == nil:
			accepted++
		case errors.Is(err, ErrLedgerConflict):
			conflicts++
		default:
			t.Fatal(err)
		}
	}
	if accepted != 1 || conflicts != 1 {
		t.Fatal(accepted, conflicts)
	}
	created, err := OpenLedger(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer created.Close()
	if report, err := created.Verify(t.Context(), credential(tokens, "auditor")); err != nil || report.Revision != 0 || report.Events != 0 {
		t.Fatal("concurrent initialization corrupted initial state", report, err)
	}
}

func TestLedgerRejectsHistoricalCommandIndexAndSequenceDrift(t *testing.T) {
	ledger, dir, tokens := createLedgerFixture(t)
	ctx := t.Context()
	buyer, auditor := credential(tokens, "buyer"), credential(tokens, "auditor")
	first := LedgerCommand{ID: "cmd-orig", Action: LedgerDraft, OrderID: "order-orig", ItemID: "item-paper", Units: 2, Deadline: 1800003600}
	if _, err := ledger.Apply(ctx, buyer, first); err != nil {
		t.Fatal(err)
	}
	second := LedgerCommand{ID: "cmd-submit-orig", Action: LedgerSubmit, ExpectedWorldRevision: 1, OrderID: "order-orig", ExpectedOrderRevision: 1}
	if _, err := ledger.Apply(ctx, buyer, second); err != nil {
		t.Fatal(err)
	}
	// The first event is not the head. Its index entry is part of idempotent
	// write authority even if the event content and last state are untouched.
	if _, err := ledger.db.ExecContext(ctx, "UPDATE ledger_events SET command_id='cmd-index-drift' WHERE seq=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.Snapshot(ctx, auditor); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("historical command index drift accepted by snapshot", err)
	}
	if _, err := ledger.Apply(ctx, buyer, first); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("historical command index drift accepted by write", err)
	}
	if _, err := ledger.History(ctx, auditor, 0, 100); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("historical command index drift accepted by history", err)
	}
	if reopened, err := OpenLedger(ctx, dir); err == nil {
		reopened.Close()
		t.Fatal("historical command index drift accepted by reopen")
	} else if !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal(err)
	}
	if _, err := ledger.db.ExecContext(ctx, "UPDATE ledger_events SET command_id='cmd-orig' WHERE seq=1"); err != nil {
		t.Fatal(err)
	}
	if got, err := ledger.Verify(ctx, auditor); err != nil || got.Events != 2 {
		t.Fatal("restored history rejected", err)
	}
	if _, err := ledger.db.ExecContext(ctx, "UPDATE ledger_events SET seq=3 WHERE seq=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.Snapshot(ctx, auditor); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("sequence gap with unchanged count and head accepted", err)
	}
}

func TestLedgerRejectsInapplicableZeroFieldsAtWireBoundary(t *testing.T) {
	base := `{"id":"cmd-clock","action":"advance-clock","expected_world_revision":0,"advance_to_unix_seconds":1800000001}`
	if _, err := DecodeLedgerCommand([]byte(base)); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`,"order_id":""`, `,"expected_order_revision":0`, `,"units":0`} {
		if _, err := DecodeLedgerCommand([]byte(base[:len(base)-1] + field + "}")); !errors.Is(err, ErrLedgerRule) {
			t.Fatalf("unexpected field %s accepted", field)
		}
	}
}
