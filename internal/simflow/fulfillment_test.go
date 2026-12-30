package simflow

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
)

func flowCommand(action string, rev, qty int) Command {
	return Command{ID: "ORD-0001", Action: action, Quantity: qty, Revision: rev, RequestID: fmt.Sprintf("%s-%d-%d", action, rev, qty)}
}

func TestFulfillmentPartialReturn(t *testing.T) {
	b := New()
	steps := []struct {
		cmd                                                      Command
		state                                                    string
		writes                                                   []string
		eventQty, dispatched, received, returned, transit, cents int
	}{
		{Command{Action: "create", Item: "SKU-1001", Quantity: 8, RequestID: "initial"}, "draft", []string{"update", "confirm", "cancel"}, 8, 0, 0, 0, 0, 0},
		{flowCommand("confirm", 1, 0), "confirmed", []string{"dispatch"}, 8, 0, 0, 0, 0, 0},
		{flowCommand("dispatch", 2, 0), "dispatched", []string{"receive", "return"}, 8, 8, 0, 0, 8, 0},
		{flowCommand("receive", 3, 2), "partially_received", []string{"receive", "return"}, 2, 8, 2, 0, 6, 0},
		{flowCommand("receive", 4, 3), "partially_received", []string{"receive", "return"}, 3, 8, 5, 0, 3, 0},
		{flowCommand("return", 5, 0), "returned", []string{"settle"}, 3, 8, 5, 3, 0, 0},
		{flowCommand("settle", 6, 0), "settled", nil, 5, 8, 5, 3, 0, 6495},
	}
	denied := errors.New("rejected")
	var receipts []Result
	for i, step := range steps {
		before := b.Apply("A", list)
		_, err := b.ApplyChecked("A", step.cmd, func(r Result) error {
			if r.Status != 200 || r.Replayed {
				t.Fatal(r)
			}
			r.Order.Received = 99
			return denied
		})
		if err != denied || !reflect.DeepEqual(before, b.Apply("A", list)) || len(b.Apply("A", history).History) != i {
			t.Fatalf("rejected %s changed ledger: %v", step.cmd.Action, err)
		}
		r := b.Apply("A", step.cmd)
		if r.Status != 200 || r.Replayed || r.Order == nil || !slices.Equal(r.NextActions, append([]string{"list", "history"}, step.writes...)) {
			t.Fatal(step.cmd, r)
		}
		o := r.Order
		next := step.writes
		if next == nil {
			next = []string{"history"}
		}
		if o.State != step.state || o.Revision != i+1 || !slices.Equal(o.NextActions, next) ||
			o.Quantity != 8 || o.UnitPriceCents != 1299 || o.Dispatched != step.dispatched || o.Received != step.received ||
			o.InTransit != step.transit || o.Returned != step.returned || o.SettledCents != step.cents {
			t.Fatalf("%s: %+v", step.cmd.Action, o)
		}
		l := b.Apply("A", list)
		if len(l.Orders) != 1 || !reflect.DeepEqual(l.Orders[0], *o) || l.Items[0].Available != 16+step.returned || l.Items[0].UnitPriceCents != 1299 {
			t.Fatalf("bad list after %s: %+v", step.cmd.Action, l)
		}
		receipts = append(receipts, r)
	}
	h := b.Apply("A", history).History
	if len(h) != len(steps) {
		t.Fatal(h)
	}
	for i, step := range steps {
		e := h[i]
		if e.Sequence != i+1 || e.Action != step.cmd.Action || e.Quantity != step.eventQty || !reflect.DeepEqual(e.Order, *receipts[i].Order) {
			t.Fatalf("history %d: %+v", i, e)
		}
		receipts[i].Replayed = true
		if r := b.Apply("A", step.cmd); !reflect.DeepEqual(r, receipts[i]) {
			t.Fatalf("replay %d: %+v", i, r)
		}
	}
	if !reflect.DeepEqual(h, b.Apply("A", history).History) {
		t.Fatal("replays changed history")
	}
	// Only the returned units, not the settled ones, can be reserved again.
	if b.Apply("A", Command{Action: "create", Item: "SKU-1001", Quantity: 20}).Code != "insufficient_stock" ||
		b.Apply("A", Command{Action: "create", Item: "SKU-1001", Quantity: 19}).Status != 200 {
		t.Fatal("wrong reusable balance")
	}
}

func TestFulfillmentClosure(t *testing.T) {
	for _, final := range []string{"receive", "return"} {
		t.Run(final, func(t *testing.T) {
			b := New()
			apply := func(c Command, code string) Result {
				t.Helper()
				r := b.Apply("A", c)
				if r.Code != code || (code != "ok" && r.Status != 409) {
					t.Fatal(c, r)
				}
				return r
			}
			apply(Command{Action: "create", Item: "SKU-1002", Quantity: 3}, "ok")
			apply(flowCommand("dispatch", 1, 0), "state_conflict")
			apply(flowCommand("confirm", 1, 0), "ok")
			apply(flowCommand("start", 2, 0), "state_conflict")
			apply(flowCommand("dispatch", 2, 0), "ok")
			apply(flowCommand("settle", 3, 0), "state_conflict")
			over := flowCommand("receive", 3, 4)
			apply(over, "insufficient_transit")
			changed := over
			changed.Quantity = 1
			apply(changed, "request_conflict")
			qty := 0
			if final == "receive" {
				qty = 3
			}
			apply(flowCommand(final, 3, qty), "ok")
			apply(flowCommand("receive", 4, 1), "state_conflict")
			apply(flowCommand("return", 4, 0), "state_conflict")
			r := apply(flowCommand("settle", 4, 0), "ok")
			if r.Order.SettledCents != qty*2450 || r.Order.Received != qty || r.Order.Returned != 3-qty || r.Order.InTransit != 0 {
				t.Fatal(r.Order)
			}
			apply(flowCommand("settle", 5, 0), "state_conflict")
			if !apply(over, "insufficient_transit").Replayed || apply(list, "ok").Items[1].Available != 16-qty || len(apply(history, "ok").History) != 5 {
				t.Fatal("conflicts changed shipment")
			}
		})
	}
}

func TestFulfillmentMaintenance(t *testing.T) {
	b := New()
	reserve := Command{Action: "create", Item: "MNT-1001", Quantity: 4}
	for i, step := range []struct {
		cmd                         Command
		state                       string
		next                        []string
		available, reserved, active int
	}{
		{reserve, "draft", []string{"update", "confirm", "cancel"}, 0, 4, 0},
		{flowCommand("confirm", 1, 0), "confirmed", []string{"start"}, 0, 0, 0},
		{flowCommand("start", 2, 0), "in_progress", []string{"complete"}, 0, 0, 4},
		{flowCommand("complete", 3, 0), "completed", []string{"history"}, 4, 0, 0},
	} {
		r := b.Apply("M", step.cmd)
		if r.Status != 200 || r.Order.State != step.state || !slices.Equal(r.Order.NextActions, step.next) || r.Order.UnitPriceCents != 0 {
			t.Fatal(r)
		}
		if i >= 2 && !b.Apply("M", step.cmd).Replayed {
			t.Fatal("maintenance replay")
		}
		slot := b.Apply("M", list).Items[3]
		if slot.Available != step.available || slot.Reserved != step.reserved || slot.InProgress != step.active {
			t.Fatal(slot)
		}
		if i == 1 && b.Apply("M", flowCommand("dispatch", 2, 0)).Code != "state_conflict" {
			t.Fatal("dispatched service slots")
		}
		if i < 3 && b.Apply("M", reserve).Code != "insufficient_stock" {
			t.Fatal("early release")
		}
	}
	if b.Apply("M", flowCommand("complete", 4, 0)).Code != "state_conflict" || len(b.Apply("M", history).History) != 4 || b.Apply("M", reserve).Status != 200 {
		t.Fatal("slot reuse")
	}
}

func TestFulfillmentRequiredFields(t *testing.T) {
	for _, action := range []string{"dispatch", "receive", "return", "settle", "start", "complete"} {
		qty := 0
		if action == "receive" {
			qty = 1
		}
		c := flowCommand(action, 2, qty)
		if !c.valid() {
			t.Fatal(c)
		}
		invalid := []Command{c, c, c, c, c}
		invalid[0].RequestID = ""
		invalid[1].Revision = 0
		invalid[2].Quantity = 1 - qty
		invalid[3].Item = "SKU-1001"
		invalid[4].ID = ""
		for _, input := range invalid {
			if input.valid() {
				t.Fatal("unexpected valid input", input)
			}
		}
	}
}

func TestFulfillmentConcurrentReceive(t *testing.T) {
	b := New()
	for _, c := range []Command{draft, flowCommand("confirm", 1, 0), flowCommand("dispatch", 2, 0)} {
		if r := b.Apply("A", c); r.Status != 200 {
			t.Fatal(r)
		}
	}
	// First race independent writes at a single revision. Then race retries
	// of one identical command at the next revision.
	for rev := 3; rev <= 4; rev++ {
		const n = 32
		start := make(chan struct{})
		out := make(chan Result, n)
		for i := range n {
			c := flowCommand("receive", rev, 1)
			if rev == 3 {
				c.RequestID = fmt.Sprintf("batch-%d", i)
			}
			go func() { <-start; out <- b.Apply("A", c) }()
		}
		close(start)
		writes := 0
		for range n {
			r := <-out
			switch {
			case r.Status == 200 && !r.Replayed:
				writes++
			case rev == 3 && r.Code == "revision_conflict" && !r.Replayed:
			case rev == 4 && r.Status == 200 && r.Replayed:
			default:
				t.Fatal(r)
			}
		}
		if writes != 1 || len(b.Apply("A", history).History) != rev+1 || b.Apply("A", list).Orders[0].Received != rev-2 {
			t.Fatal("receipt race", rev, writes)
		}
	}
}
