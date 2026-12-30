package worldruntime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/world"
)

func TestShipmentApplicationLoopback(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	dir, err := privatefile.MkdirTemp(t.TempDir(), "shipping-")
	if err != nil {
		t.Fatal(err)
	}
	spec := world.ShipmentSpec{Version: 1, WorldID: "world-paper", Clock: 1800000000, Stock: []world.ShipmentStockSpec{
		{Site: "north", ItemID: "item-paper", OnHand: 20, UnitCents: 300}, {Site: "south", ItemID: "item-paper", UnitCents: 300},
	}}
	tokens := map[string]string{}
	for i, role := range []world.LedgerRole{world.LedgerAdmin, world.LedgerAuditor, world.LedgerBuyer, world.LedgerWarehouse, world.ShipmentReceiver, world.LedgerFinance, world.LedgerScheduler} {
		id := "actor-" + string(role)
		spec.Actors = append(spec.Actors, world.LedgerActorSpec{ID: id, Role: role})
		tokens[id] = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 32))
	}
	ledger, err := world.CreateShipment(ctx, dir, spec, tokens)
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.Close(); err != nil {
		t.Fatal(err)
	}
	app, err := OpenShipmentApplication(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	auditor := world.LedgerCredential{Actor: "actor-auditor", Token: tokens["actor-auditor"]}
	before, err := app.VerifyAuditor(ctx, auditor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.VerifyAuditor(ctx, world.LedgerCredential{Actor: "actor-administrator", Token: tokens["actor-administrator"]}); !errors.Is(err, world.ErrLedgerPermission) {
		t.Fatal("non-auditor accepted", err)
	}
	if srv, err := app.Listen("0.0.0.0:0"); err == nil {
		srv.Close()
		t.Fatal("listener escaped loopback")
	}
	server, err := app.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx) }()
	defer func() { cancel(); server.Close(); <-done }()
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	row := Instance{ResourceID: world.ShipmentResourceID, ID: "shipment", WorldID: spec.WorldID, GenesisSHA256: before.GenesisSHA256}
	prev := before
	for i, step := range []struct {
		actor   string
		command world.ShipmentCommand
	}{
		{"actor-buyer", world.ShipmentCommand{Action: "request", ItemID: "item-paper", FromSite: "north", ToSite: "south", Units: 4, Deadline: spec.Clock + 60}},
		{"actor-warehouse", world.ShipmentCommand{Action: "reserve"}},
		{"actor-warehouse", world.ShipmentCommand{Action: "dispatch", ShipmentID: "shipment-a"}},
		{"actor-receiver", world.ShipmentCommand{Action: "receive", ShipmentID: "shipment-a", Units: 4}},
		{"actor-finance", world.ShipmentCommand{Action: "settle"}},
	} {
		c := step.command
		c.OrderID, c.ID, c.ExpectedWorldRevision, c.ExpectedOrderRevision = "order-a", "cmd-"+c.Action, int64(i), int64(i)
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(ctx, "POST", "http://"+server.Address()+"/v1/apply", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-World-Actor", step.actor)
		req.Header.Set("Authorization", "Bearer "+tokens[step.actor])
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var result world.ShipmentEvent
		err = json.NewDecoder(response.Body).Decode(&result)
		response.Body.Close()
		if err != nil || response.StatusCode != 200 || result.Sequence != int64(i+1) {
			t.Fatal("unexpected receipt", c.Action, response.StatusCode, err)
		}
		proof, err := probeApplication(ctx, client, row, server.Address(), auditor, prev)
		if err != nil || proof.HeadSHA256 != result.SHA256 || proof.StateSHA256 != result.AfterSHA256 {
			t.Fatal("runtime observation mismatch", err)
		}
		if err := app.VerifyPrefix(ctx, auditor, prev); err != nil {
			t.Fatal(err)
		}
		prev = proof
	}
}
