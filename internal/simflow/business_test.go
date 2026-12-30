package simflow

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

const businessPrimary = "logistics-shipment-batches"
const businessAlias = "logistics-fleet-dispatch"

func businessScene() bizsim.Scene {
	scene := bizsim.Scene{Version: 7, Seed: 98, StartUnix: 1800000000, TickSeconds: 60,
		Events: []bizsim.SceneEvent{{Group: "logistics", Kind: "surge", Tick: 2, Duration: 1, Percent: 50}}}
	for _, group := range []string{"manufacturing", "logistics", "hospitality", "support", "commerce", "operations"} {
		scene.Industries = append(scene.Industries, bizsim.Industry{Group: group, Demand: 20, Capacity: 30})
	}
	return scene
}

func TestBusinessBookRollbackIsolationAndReplay(t *testing.T) {
	b := New()
	t0 := time.Unix(1800000000, 0)
	b.now = func() time.Time { return t0 }
	c := bizsim.Command{Resource: businessPrimary, Action: "create", Quantity: 8, RequestID: "order1"}
	list := bizsim.Command{Resource: businessAlias, Action: "list"}
	apply := func(scope string, cmd bizsim.Command) bizsim.Result {
		t.Helper()
		r, err := b.ApplyBusinessChecked(scope, bizsim.Scene{}, cmd, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	refused := errors.New("evidence refused")
	callbacks := 0
	r, err := b.ApplyBusinessChecked("a", bizsim.Scene{}, c, func(r bizsim.Result) error {
		callbacks++
		if r.Status != 200 || r.Record == nil || !r.Simulated {
			t.Fatalf("preview %+v", r)
		}
		return refused
	})
	if !errors.Is(err, refused) || callbacks != 1 || r.Status != 0 || len(apply("a", list).Records) != 0 {
		t.Fatal("failed callback published preview")
	}
	r, err = b.ApplyBusinessChecked("a", bizsim.Scene{}, c, func(r bizsim.Result) error {
		r.Record.Fields["route"] = "modified"
		r.Record.NextActions[0] = "sign"
		return nil
	})
	if err != nil || r.Record == nil || r.Record.NextActions[0] != "allocate" || r.Record.Fields["route"] == "modified" {
		t.Fatalf("callback leaked %+v %v", r, err)
	}
	r.Record.Fields["route"] = "modified"
	if len(apply("b", list).Records) != 0 {
		t.Fatal("cross-scope read")
	}
	alias := c
	alias.Resource = businessAlias
	replay := apply("a", alias)
	if !replay.Replayed || replay.Record.Fields["route"] == "modified" || replay.Resource != businessAlias || replay.Record.Resource != businessPrimary {
		t.Fatalf("alias replay %+v", replay)
	}
	alias.Quantity++
	if got := apply("a", alias); got.Code != "request_conflict" {
		t.Fatal(got)
	}
	update := bizsim.Command{Resource: businessAlias, Action: "allocate", Revision: 1, ID: r.Record.ID, RequestID: "allocate1", Fields: map[string]string{"vehicle": "V1"}}
	if got := apply("a", update); got.Status != 200 || got.Record.Revision != 2 {
		t.Fatal(got)
	}
	update.RequestID = "allocate2"
	if got := apply("a", update); got.Code != "revision_conflict" || !apply("a", update).Replayed {
		t.Fatal(got)
	}
	history := bizsim.Command{Resource: businessPrimary, Action: "history"}
	h := apply("a", history)
	if len(h.History) != 2 || h.History[1].Sequence != 2 || h.History[1].Record.State != "allocated" {
		t.Fatal(h)
	}
	h.History[1].Record.Fields["vehicle"] = "V3"
	if apply("a", list).Records[0].Fields["vehicle"] != "V1" {
		t.Fatal("mutable history")
	}
	t0 = t0.Add(idleTTL)
	if len(apply("a", list).Records) != 0 {
		t.Fatal("stale book scope")
	}
}

func TestBusinessLedgerClockContinuationAndCAS(t *testing.T) {
	path := ledgerPath(t)
	a, b := testLedger(t, path, ledgerRealm), testLedger(t, path, ledgerRealm)
	code := createWorkspace(t, a)
	scene := businessScene()
	at := func(tick int64) time.Time { return time.Unix(scene.StartUnix+tick*60, 0) }
	list := bizsim.Command{Resource: businessPrimary, Action: "list"}
	apply := func(l *Ledger, tick int64, c bizsim.Command) bizsim.Result {
		t.Helper()
		r, err := l.ApplyBusinessAtChecked(code, scene, at(tick), c, nil)
		if err != nil || r.Status != 200 {
			t.Fatalf("apply %s: %+v %v", c.Action, r, err)
		}
		return r
	}
	first := apply(a, 2, list)
	if first.Tick != 2 || len(first.Records) == 0 || !reflect.DeepEqual(first, apply(b, 0, list)) {
		t.Fatal("clock watermark lost on another connection")
	}
	row := first.Records[0]
	cmd := bizsim.Command{Resource: businessAlias, ID: row.ID, Revision: row.Revision, RequestID: "test-raw-id", Action: "allocate", Fields: map[string]string{"vehicle": "V3"}}
	refused := errors.New("refused")
	if _, err := a.ApplyBusinessAtChecked(code, scene, at(3), cmd, func(r bizsim.Result) error {
		if r.Status != 200 {
			t.Fatal(r)
		}
		return refused
	}); !errors.Is(err, refused) || !reflect.DeepEqual(first, apply(b, 1, list)) {
		t.Fatal("rolled-back tick or write leaked")
	}
	callbacks := 0
	r, err := a.ApplyBusinessAtChecked(code, scene, at(2), cmd, func(r bizsim.Result) error {
		callbacks++
		if r.Status != 200 {
			t.Fatal(r)
		}
		if got := ledgerApply(t, b, code, Command{Action: "create", Item: "MNT-1001", Quantity: 1, RequestID: "legacy"}); got.Status != 200 {
			t.Fatal(got)
		}
		return nil
	})
	if callbacks != 1 || !errors.Is(err, ErrLedgerConflict) || r.Status != 0 {
		t.Fatal("lost concurrent order")
	}
	allocated := apply(b, 2, cmd)
	if allocated.Replayed || allocated.Record.Revision != 2 {
		t.Fatal(allocated)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	b = testLedger(t, path, ledgerRealm)
	later := apply(b, 20, list)
	i := slices.IndexFunc(later.Records, func(v bizsim.Record) bool { return v.ID == row.ID })
	if i < 0 || later.Records[i].State != "allocated" {
		t.Fatal("consumed arrival aged out")
	}
	if replay := apply(a, 21, cmd); !replay.Replayed || replay.Tick != 2 || !reflect.DeepEqual(replay.Record, allocated.Record) {
		t.Fatal(replay)
	}
	depart := bizsim.Command{Resource: businessPrimary, ID: row.ID, Revision: 2, Action: "depart", RequestID: "departure"}
	if got := apply(b, 20, depart); got.Record.State != "in_transit" {
		t.Fatal(got)
	}
	if orders := ledgerApply(t, a, code, Command{Action: "list"}); len(orders.Orders) != 1 || orders.Orders[0].Item != "MNT-1001" {
		t.Fatal(orders)
	}
	s, _, err := a.load(code)
	if err != nil {
		t.Fatal(err)
	}
	data, err := encodeLedger(s)
	if err != nil || bytes.Contains(data, []byte(cmd.RequestID)) || bytes.Contains(data, []byte(code)) {
		t.Fatal("raw identifier persisted")
	}
	s.business.Receipts[1].Record.Revision++
	corrupted, _ := encodeLedger(s)
	if _, err := decodeLedger(corrupted); !errors.Is(err, ErrLedgerUnavailable) {
		t.Fatal("invalid chain accepted")
	}
	wrong := testLedger(t, path, "other-tenant")
	if _, err := wrong.ApplyBusinessChecked(code, scene, list, nil); !errors.Is(err, ErrLedgerInvalid) {
		t.Fatal("realm mismatch accepted")
	}
}

func TestBusinessCombinedSnapshotCapacity(t *testing.T) {
	s := &session{}
	for i := 1; i <= maxOrders; i++ {
		item := "SKU-1001"
		if i > 24 {
			item = "SKU-1002"
		}
		id := fmt.Sprintf("ORD-%04d", i)
		for _, c := range []Command{
			{Action: "create", Item: item, Quantity: 1},
			{Action: "confirm", ID: id, Revision: 1},
			{Action: "dispatch", ID: id, Revision: 2},
			{Action: "receive", ID: id, Revision: 3, Quantity: 1},
			{Action: "settle", ID: id, Revision: 4},
		} {
			c.RequestID = id + "-" + c.Action
			c = ledgerCommand(c)
			r := s.preview(c)
			if r.Status != 200 {
				t.Fatal(r)
			}
			s.commit(c, r)
		}
	}
	now := time.Unix(1800000000, 0)
	apply := func(c bizsim.Command) bizsim.Result { return s.business.Apply(bizsim.Scene{}, now, c) }
	create := bizsim.Command{Resource: "factory-production-output", Action: "create", RequestID: "create", Quantity: 200}
	if got := apply(create); got.Status != 200 {
		t.Fatal(got)
	}
	for i := 1; i < 96; i++ {
		c := bizsim.Command{Resource: create.Resource, Action: "ship", Quantity: 1, ID: "BIZ-0001", Revision: i, RequestID: fmt.Sprint(i)}
		if i == 1 {
			c.Action, c.Quantity, c.Fields = "inspect", 0, map[string]string{"defects": "0"}
		}
		if i == 2 {
			c.Action, c.Quantity = "stock", 0
		}
		if got := apply(c); got.Status != 200 {
			t.Fatal(got)
		}
	}
	other := create
	other.RequestID = "overflow"
	if got := apply(other); got.Code != "receipt_limit" || !apply(create).Replayed {
		t.Fatal(got)
	}
	data, err := encodeLedger(s)
	if err != nil || len(data) > 262144 {
		t.Fatalf("combined snapshot size %d: %v", len(data), err)
	}
	restored, err := decodeLedger(data)
	if err != nil || len(restored.receipts) != 160 || len(restored.business.Receipts) != 96 {
		t.Fatalf("restore: %v", err)
	}
	t.Logf("combined snapshot %d bytes", len(data))
}
