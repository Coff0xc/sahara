package world

import (
	"bytes"
	"encoding/base64"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func TestShipmentInterSiteAccounting(t *testing.T) {
	ctx := t.Context()
	root, err := privatefile.MkdirTemp(t.TempDir(), "ship-")
	if err != nil {
		t.Fatal(err)
	}
	spec := ShipmentSpec{Version: 1, WorldID: "world-paper", Clock: 1800000000, Stock: []ShipmentStockSpec{{"east", "item-paper", 10, 125}, {"west", "item-paper", 0, 125}}}
	tokens := map[string]string{}
	for i, role := range []LedgerRole{LedgerAdmin, LedgerAuditor, LedgerBuyer, LedgerWarehouse, ShipmentReceiver, LedgerFinance, LedgerScheduler, LedgerBuyer} {
		id := "actor-" + string(role)
		if i == 7 {
			id += "-two"
		}
		spec.Actors = append(spec.Actors, LedgerActorSpec{id, role})
		tokens[id] = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 32))
	}
	if _, err := DecodeShipmentSpec(ledgerJSON(spec)); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "state")
	ledger, err := CreateShipment(ctx, dir, spec, tokens)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	audit := credential(tokens, "auditor")
	current := func() ShipmentState {
		t.Helper()
		state, err := ledger.Snapshot(ctx, audit)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	step := func(role string, c ShipmentCommand, want error) ShipmentEvent {
		t.Helper()
		before := current()
		c.ExpectedWorldRevision = before.Revision
		wire, err := DecodeShipmentCommand(ledgerJSON(c))
		if err != nil || wire != c {
			t.Fatal("wire", err, c)
		}
		cred := credential(tokens, role)
		preview, err := ledger.Preview(ctx, cred, c)
		if !errors.Is(err, want) || !reflect.DeepEqual(current(), before) {
			t.Fatal("preview", err, c)
		}
		if role == "buyer" && want == nil && (len(preview.NextState.Stock) != 0 || len(preview.NextState.Actors) != 1) {
			t.Fatal("unfiltered preview")
		}
		event, err := ledger.Apply(ctx, cred, c)
		if !errors.Is(err, want) {
			t.Fatal(c, err)
		}
		if want != nil {
			if !reflect.DeepEqual(current(), before) {
				t.Fatal("failure changed state")
			}
		} else if event.AfterSHA256 != preview.AfterSHA256 || event.AfterSHA256 != ledgerDigest(current()) || event.Sequence != before.Revision+1 {
			t.Fatal("projection mismatch", event)
		}
		return event
	}
	request := func(id string, units int64) ShipmentCommand {
		return ShipmentCommand{ID: "cmd-" + id, Action: "request", OrderID: "order-" + id, FromSite: "east", ToSite: "west", ItemID: "item-paper", Units: units, Deadline: spec.Clock + 60}
	}
	first := step("buyer", request("a", 7), nil)
	reserve := ShipmentCommand{ID: "cmd-reserve", OrderID: "order-a", Action: "reserve", ExpectedOrderRevision: 1}
	step("buyer", reserve, ErrLedgerPermission)
	step("warehouse", reserve, nil)
	step("buyer-two", request("b", 4), nil)
	other := ShipmentCommand{ID: "cmd-reserve-b", OrderID: "order-b", Action: "reserve", ExpectedOrderRevision: 1}
	step("warehouse", other, ErrLedgerRule)
	step("buyer-two", ShipmentCommand{ID: "cmd-cancel", OrderID: "order-a", Action: "cancel", ExpectedOrderRevision: 2}, ErrLedgerPermission)
	buyer, err := ledger.Snapshot(ctx, credential(tokens, "buyer"))
	if err != nil || len(buyer.Orders) != 1 || len(buyer.Stock) != 0 || len(buyer.Actors) != 1 {
		t.Fatal("unfiltered buyer", err)
	}
	step("warehouse", ShipmentCommand{ID: "cmd-dispatch", OrderID: "order-a", Action: "dispatch", ShipmentID: "shipment-a", ExpectedOrderRevision: 2}, nil)
	step("buyer", request("c", 3), nil)
	step("warehouse", ShipmentCommand{ID: "cmd-reserve-c", OrderID: "order-c", Action: "reserve", ExpectedOrderRevision: 1}, nil)
	expired := step("scheduler", ShipmentCommand{ID: "cmd-time", Action: "advance-clock", AdvanceTo: spec.Clock + 60}, nil)
	if !reflect.DeepEqual(expired.ChangedObjects, []string{"order-b", "order-c"}) || current().Stock[0].Reserved != 0 || current().Stock[0].InTransit != 7 {
		t.Fatal("clock discarded transit or retained reservations")
	}
	receipt := ShipmentCommand{ID: "cmd-receive", OrderID: "order-a", Action: "receive", ShipmentID: "shipment-a", Units: 3, ExpectedOrderRevision: 3}
	partial := step("receiver", receipt, nil)
	receipt.ID = "cmd-over"
	step("receiver", receipt, ErrLedgerConflict)
	receipt.ExpectedOrderRevision, receipt.Units = 4, 5
	step("receiver", receipt, ErrLedgerRule)
	settle := ShipmentCommand{ID: "cmd-settle", Action: "settle", OrderID: "order-a", ExpectedOrderRevision: 4}
	step("finance", settle, ErrLedgerRule)
	step("warehouse", ShipmentCommand{ID: "cmd-return", OrderID: "order-a", Action: "return", ShipmentID: "shipment-a", ExpectedOrderRevision: 4}, nil)
	settle.ExpectedOrderRevision = 5
	step("finance", settle, nil)
	end := current()
	if end.Stock[0].OnHand != 7 || end.Stock[0].InTransit != 0 || end.Stock[1].OnHand != 3 || end.Orders[0].ReturnedUnits != 4 || end.Orders[0].InvoiceCents != 375 {
		t.Fatal(end)
	}
	if retry, err := ledger.Apply(ctx, credential(tokens, "buyer"), first.Command); err != nil || retry.SHA256 != first.SHA256 || !reflect.DeepEqual(current(), end) {
		t.Fatal("retry", err)
	}
	verified, err := ledger.Verify(ctx, audit)
	if err != nil || verified.StateSHA256 != ledgerDigest(end) {
		t.Fatal("verify", err)
	}
	artifact := filepath.Join(root, "transfer.db")
	admin := credential(tokens, "administrator")
	backup, err := BackupShipmentWorld(ctx, dir, artifact, admin)
	if err != nil || backup.Verification != verified {
		t.Fatal("backup", err)
	}
	target := filepath.Join(root, "new")
	if _, err := RestoreShipmentWorld(ctx, target, artifact, backup.ArtifactSHA256, admin); err != nil {
		t.Fatal("restore", err)
	}
	restored, err := OpenShipment(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	replay, err := restored.Replay(ctx, audit, partial.Sequence)
	if err != nil || replay.Verification.StateSHA256 != partial.AfterSHA256 || replay.State.Stock[0].InTransit != 4 || replay.State.Stock[1].OnHand != 3 {
		t.Fatal("replay", err)
	}
	if _, err := restored.Replay(ctx, credential(tokens, "buyer"), 1); !errors.Is(err, ErrLedgerPermission) {
		t.Fatal("buyer replay", err)
	}
}

func TestShipmentRejectNonCanonicalCommands(t *testing.T) {
	for _, raw := range []string{
		`{"id":"cmd-x","action":"cancel","order_id":"order-x","expected_order_revision":1}`,
		`{"id":"cmd-x","action":"advance-clock","expected_world_revision":0,"advance_to_unix_seconds":2,"units":0}`,
		`{"id":"cmd-x","action":"advance-clock","expected_world_revision":0,"advance_to_unix_seconds":2,"advance_to_unix_seconds":3}`,
		`{"id":"cmd-x","action":"advance-clock","expected_world_revision":null,"advance_to_unix_seconds":2}`,
		`{"id":"cmd-x","action":"advance-clock","Expected_World_Revision":0,"advance_to_unix_seconds":2}`,
	} {
		if _, err := DecodeShipmentCommand([]byte(raw)); err == nil {
			t.Fatal("accepted", raw)
		}
	}
}
