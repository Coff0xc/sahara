package control

import (
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
)

func TestFleetEnrollmentReceiptsVerified(t *testing.T) {
	fixture, _, plan, _ := fleetConsoleFixture(t)
	now := time.Now().Truncate(time.Second)
	batch, err := fixture.server.Registry.PrepareFleet(store.WithActor(t.Context(), "operator:fixture-preparer", "administrator", "prepare-session"), plan, now)
	if err != nil {
		t.Fatal(err)
	}
	read := func(at time.Time) fleetEnrollmentReceipt {
		t.Helper()
		items, valid, err := fixture.server.fleetEnrollmentReceipts(t.Context(), at)
		if err != nil || !valid || len(items) != 1 || items[0].BatchID != batch.BatchID || len(items[0].NodeIDs) != len(plan.Nodes) {
			t.Fatalf("receipts: %+v verified=%t err=%v", items, valid, err)
		}
		return items[0]
	}
	if got := read(now); got.State != "awaiting_activation" || got.InstallationExpired || got.PreparedBy != "operator:fixture-preparer" {
		t.Fatal(got)
	}
	after := time.Unix(batch.Expires+1, 0)
	if got := read(after); got.State != "expired" || !got.InstallationExpired {
		t.Fatal(got)
	}
	if _, err := fixture.server.Registry.CheckFleet(store.WithActor(t.Context(), "operator:fixture-activator", "administrator", "activate-session"), batch, now, true); err != nil {
		t.Fatal(err)
	}
	if got := read(after); got.State != "activated" || got.ActivatedAt <= 0 || !got.InstallationExpired || got.ActivatedBy != "operator:fixture-activator" {
		t.Fatal(got)
	}
	if _, err := fixture.server.Store.DB.Exec("UPDATE audit SET detail='{}' WHERE action='fleet_prepared'"); err != nil {
		t.Fatal(err)
	}
	items, valid, err := fixture.server.fleetEnrollmentReceipts(t.Context(), now)
	if err != nil || valid || len(items) != 0 {
		t.Fatalf("invalid audit accepted: %+v verified=%t err=%v", items, valid, err)
	}
}
