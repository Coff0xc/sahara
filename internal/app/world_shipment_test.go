package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/study"
	"github.com/Coff0xc/sahara/internal/world"
	"github.com/Coff0xc/sahara/internal/worldruntime"
)

func shipmentCLI(t *testing.T, args ...string) []byte {
	t.Helper()
	var output bytes.Buffer
	if err := Run(t.Context(), append([]string{"world"}, args...), &output, io.Discard); err != nil {
		t.Fatalf("world %v failed: %v", args[:2], err)
	}
	if bytes.Contains(output.Bytes(), []byte(`"token"`)) {
		t.Fatal("unexpected credential output")
	}
	return output.Bytes()
}

func TestWorldShipmentExampleAndReplayCLI(t *testing.T) {
	base := filepath.Join(t.TempDir(), "warehouse")
	var created struct {
		ResourceID   string                                 `json:"resource_id"`
		StateDir     string                                 `json:"state_dir"`
		Verification world.LedgerVerification               `json:"verification"`
		Steps        []struct{ Credential, Command string } `json:"apply_in_order"`
	}
	if err := json.Unmarshal(shipmentCLI(t, "shipment", "example", "--dir", base), &created); err != nil || created.ResourceID != study.ShipmentResourceID || created.StateDir != filepath.Join(base, "state") || created.Verification.Revision != 0 || len(created.Steps) != 5 {
		t.Fatal("invalid shipment example", err)
	}
	if err := Run(t.Context(), []string{"world", "shipment", "example", "--dir", base}, io.Discard, io.Discard); err == nil {
		t.Fatal("example replaced an existing instance")
	}
	args := func(op, cred string, extra ...string) []string {
		return append([]string{"shipment", op, "--state-dir", created.StateDir, "--credential", filepath.Join(base, cred)}, extra...)
	}
	var reserved world.ShipmentEvent
	for i, step := range created.Steps {
		command := filepath.Join(base, step.Command)
		var preview world.ShipmentPreview
		if err := json.Unmarshal(shipmentCLI(t, args("preview", step.Credential, "--command", command)...), &preview); err != nil || preview.NextState.Revision != int64(i+1) {
			t.Fatal("preview differs from next shipment revision", err)
		}
		apply := args("apply", step.Credential, "--command", command)
		raw := shipmentCLI(t, apply...)
		if !bytes.Equal(raw, shipmentCLI(t, apply...)) {
			t.Fatal("shipment retry returned a different receipt")
		}
		var snapshot world.ShipmentState
		if err := json.Unmarshal(shipmentCLI(t, args("snapshot", "auditor.json")...), &snapshot); err != nil || snapshot.Revision != int64(i+1) || len(snapshot.Orders) != 1 || len(snapshot.Stock) != 2 {
			t.Fatal("unexpected shipment snapshot", err)
		}
		if snapshot.Orders[0].Status != []string{"requested", "reserved", "dispatched", "received", "settled"}[i] {
			t.Fatal("incorrect order status")
		}
		switch i {
		case 1:
			if json.Unmarshal(raw, &reserved) != nil || snapshot.Stock[0].Reserved != 6 || snapshot.Stock[0].OnHand != 8 {
				t.Fatal("reservation did not hold stock")
			}
		case 2:
			if snapshot.Stock[0].OnHand != 2 || snapshot.Stock[0].Reserved != 0 || snapshot.Stock[0].InTransit != 6 {
				t.Fatal("dispatch stock differs")
			}
		case 4:
			if snapshot.Stock[1].OnHand != 6 || snapshot.Stock[0].InTransit != 0 || snapshot.Orders[0].InvoiceCents != 750 {
				t.Fatal("receipt and invoice do not reconcile")
			}
		}
	}
	var replay world.LedgerReplay[world.ShipmentState]
	if err := json.Unmarshal(shipmentCLI(t, args("replay", "auditor.json", "--revision", "2")...), &replay); err != nil || replay.Verification.HeadSHA256 != reserved.SHA256 || replay.State.Revision != 2 || replay.State.Stock[0].Reserved != 6 || replay.ObservedAt == nil {
		t.Fatal("historical replay differs from reservation receipt", err)
	}
	for _, denied := range [][]string{args("replay", "buyer.json", "--revision", "2"), args("replay", "auditor.json", "--revision", "6"), args("replay", "auditor.json")} {
		var out bytes.Buffer
		if err := Run(t.Context(), append([]string{"world"}, denied...), &out, io.Discard); err == nil || out.Len() != 0 {
			t.Fatal("unexpected replay access")
		}
	}
	var events []world.ShipmentEvent
	if err := json.Unmarshal(shipmentCLI(t, args("history", "auditor.json", "--after", "2", "--limit", "3")...), &events); err != nil || len(events) != 3 || events[2].Sequence != 5 || events[0].PreviousSHA256 != reserved.SHA256 {
		t.Fatal("shipment replay changed history", err)
	}
}

func TestWorldShipmentRuntimeCapacity(t *testing.T) {
	parent, err := privatefile.MkdirTemp(t.TempDir(), "shipment-runtime-")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(parent, "controller")
	shipmentCLI(t, "resource", "runtime", "init", "--root", root)
	registry, err := localRuntimeRegistry()
	if err != nil {
		t.Fatal(err)
	}
	plan := worldruntime.Plan{Version: 1, Generation: 1, CatalogSHA256: registry.CatalogSHA256, ExecutableSHA256: registry.ExecutableSHA256, ExpiresUnix: time.Now().Add(time.Minute).Unix(), MaxRunning: 1}
	for i, id := range []string{"east", "west"} {
		var created struct {
			Verification world.LedgerVerification `json:"verification"`
		}
		if err := json.Unmarshal(shipmentCLI(t, "shipment", "example", "--dir", filepath.Join(root, "worlds", id)), &created); err != nil {
			t.Fatal(err)
		}
		plan.Instances = append(plan.Instances, worldruntime.Instance{ID: id, ResourceID: study.ShipmentResourceID, WorldID: created.Verification.WorldID, GenesisSHA256: created.Verification.GenesisSHA256, Desired: "running", Priority: 10 + i})
	}
	stale := plan
	stale.CatalogSHA256 = strings.Repeat("0", 64)
	if _, err := registry.Review(t.Context(), root, stale, time.Now()); err == nil {
		t.Fatal("runtime accepted outdated catalog")
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, "plan.json")
	if err := privatefile.WriteExclusive(path, raw); err != nil {
		t.Fatal(err)
	}
	var prepared worldruntime.PreparedPlan
	if err := json.Unmarshal(shipmentCLI(t, "resource", "runtime", "preview", "--root", root, "--plan", path), &prepared); err != nil {
		t.Fatal(err)
	}
	apply := []string{"resource", "runtime", "apply", "--root", root, "--plan", path, "--sha256", prepared.SHA256}
	shipmentCLI(t, apply...)
	if !bytes.Contains(shipmentCLI(t, apply...), []byte(`"applied": false`)) {
		t.Fatal("duplicate plan was reapplied")
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, []string{"world", "resource", "runtime", "run", "--root", root}, io.Discard, io.Discard)
	}()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("controller did not stop")
		}
	}()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		var status worldruntime.RuntimeStatus
		if err := json.Unmarshal(shipmentCLI(t, "resource", "runtime", "status", "--root", root), &status); err != nil {
			t.Fatal(err)
		}
		if status.ControllerHeld && len(status.Instances) == 2 && status.Instances[0].Effective == "waiting_capacity" && status.Instances[1].Effective == "ready" {
			waiting, ready := status.Instances[0].LastObserved, status.Instances[1].LastObserved
			if waiting.Address != "" || ready.Verification == nil || ready.Verification.WorldID != plan.Instances[1].WorldID {
				t.Fatal("runtime proof or capacity mismatch")
			}
			address, err := netip.ParseAddrPort(ready.Address)
			if err != nil || !address.Addr().IsLoopback() {
				t.Fatal("shipment did not bind loopback")
			}
			return
		}
		time.Sleep(80 * time.Millisecond)
	}
	t.Fatal("shipment instances did not reach expected capacity states")
}
