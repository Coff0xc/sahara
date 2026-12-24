package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestTraceDoesNotInheritFirstSessionKey(t *testing.T) {
	ctx := context.Background()
	eng := newWorkflowEngine(t, "observe", false, 100)
	obs := workflowObservation("http")
	workflowInteract(t, eng, &obs, "root")
	anonymous := obs.EventID.String()
	add := func(label string) string {
		obs.CorrelationKey = strings.Repeat(label, 32)
		obs.KeyScheme = model.KeySchemeDerived
		obs.CredentialID, obs.PlacementID = "cred-"+label, "place-"+label
		obs.Signals = []model.Signal{model.SignalPlantedCredential}
		workflowInteract(t, eng, &obs, "config")
		return obs.EventID.String()
	}
	a, b1 := add("a"), add("b")
	obs.SessionKey = strings.Repeat("3", 64)
	b2 := add("b")
	if _, err := eng.Interact(ctx, obs, obs.PeerRef); err != nil {
		t.Fatal(err)
	}
	for root, want := range map[string][]string{a: {a}, b1: {b1, b2}, b2: {b1, b2}, anonymous: {anonymous}} {
		chain, err := eng.Store.TraceByEvent(ctx, root)
		if err != nil || len(chain.Events) != len(want) || chain.Complete != (root != anonymous) {
			t.Fatalf("incorrect scope: %+v %v", chain, err)
		}
		for _, e := range chain.Events {
			if !slices.Contains(want, e.EventID) || e.EventID != anonymous && e.Relation != "presented" {
				t.Fatalf("unexpected evidence %v", e)
			}
		}
	}
	if _, err := eng.Store.TraceCredential(ctx, a, "cred-b"); !errors.Is(err, store.ErrBindingMissing) {
		t.Fatal("selector crossed credential boundary", err)
	}
	if _, err := eng.Store.DB.Exec("DELETE FROM events WHERE id=?", b1); err != nil {
		t.Fatal(err)
	}
	after, err := eng.Store.TraceByEvent(ctx, b2)
	if err != nil || after.Complete || len(after.Events) != 1 || !slices.Contains(after.Gaps, "retention_gap") {
		t.Fatal("pruned credential marked complete", err)
	}
	if _, err = eng.Store.DB.Exec("DELETE FROM events WHERE id=?", b2); err != nil {
		t.Fatal(err)
	}
	var gaps int
	if err = eng.Store.DB.QueryRow("SELECT COUNT(*) FROM credential_gaps").Scan(&gaps); err != nil || gaps != 0 {
		t.Fatal("retention left orphaned identity", err)
	}
}
