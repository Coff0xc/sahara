package simflow

import (
	"errors"
	"fmt"
	"slices"
	"testing"
)

func TestReceiptBudgetAllOrders(t *testing.T) {
	b := New()
	for i := 1; i <= maxOrders; i++ {
		item := "SKU-1001"
		if i > 24 {
			item = "SKU-1002"
		}
		for rev, action := range []string{"create", "confirm", "dispatch", "receive", "settle"} {
			id := fmt.Sprintf("ORD-%04d", i)
			c := Command{Action: action, ID: id, Revision: rev, RequestID: id + "-" + action}
			if action == "create" {
				if !slices.Contains(b.Apply("A", list).NextActions, "create") {
					t.Fatal("create hidden", i)
				}
				c.ID, c.Item, c.Quantity = "", item, 1
			}
			if action == "receive" {
				c.Quantity = 1
			}
			r := b.Apply("A", c)
			if r.Status != 200 || r.Order.ID != id || r.Replayed {
				t.Fatal(i, action, r)
			}
		}
	}
	l := b.Apply("A", list)
	if l.ReceiptsRemaining != 0 || l.ReceiptsReserved != 0 || slices.Contains(l.NextActions, "create") || l.Items[0].Available != 0 || l.Items[1].Available != 8 {
		t.Fatal(l)
	}
	if r := b.Apply("A", flowCommand("settle", 5, 0)); r.Code != "receipt_limit" {
		t.Fatal(r)
	}
	first := Command{Action: "create", Item: "SKU-1001", Quantity: 1, RequestID: "ORD-0001-create"}
	if r := b.Apply("A", first); !r.Replayed || r.ReceiptsRemaining != maxReceipts-1 || r.Order.State != "draft" {
		t.Fatal(r)
	}
}

func TestReceiptBudgetDraft(t *testing.T) {
	b := New()
	b.Apply("A", draft)
	stale := flowCommand("cancel", 2, 0)
	for i := 1; i < maxReceipts; i++ {
		c := stale
		c.RequestID = fmt.Sprint(i)
		if r := b.Apply("A", c); r.Code != "revision_conflict" || r.ReceiptsRemaining != maxReceipts-i-1 {
			t.Fatal(i, r)
		}
	}
	for _, c := range []Command{stale, flowCommand("update", 1, 1), flowCommand("confirm", 1, 0), {Action: "create", Item: "SKU-1002", Quantity: 1, RequestID: "new"}} {
		if r := b.Apply("A", c); r.Code != "receipt_limit" || r.Status != 429 {
			t.Fatal(c, r)
		}
	}
	stale.RequestID = "1"
	if r := b.Apply("A", stale); r.Code != "revision_conflict" || !r.Replayed {
		t.Fatal(r)
	}
	stale.Revision = 1
	if r := b.Apply("A", stale); r.Code != "request_conflict" {
		t.Fatal(r)
	}
	l := b.Apply("A", list)
	if slices.Contains(l.NextActions, "create") || !slices.Equal(l.Orders[0].NextActions, []string{"cancel"}) {
		t.Fatal(l)
	}
	h := b.Apply("A", history)
	if !slices.Contains(h.History[0].Order.NextActions, "confirm") {
		t.Fatal("rewrote historic hints")
	}
	if r := b.Apply("A", flowCommand("cancel", 1, 0)); r.Status != 200 || len(b.Apply("A", history).History) != 2 || b.Apply("A", list).Items[0].Available != 24 {
		t.Fatal(r)
	}
}

func TestReceiptBudgetConcurrentOrders(t *testing.T) {
	for _, finish := range []string{"receive", "return"} {
		t.Run(finish, func(t *testing.T) {
			b := New()
			write := func(c Command, want string) Result {
				t.Helper()
				r := b.Apply("A", c)
				if r.Code != want || r.Replayed {
					t.Fatal(c, r)
				}
				return r
			}
			write(draft, "ok")
			write(flowCommand("confirm", 1, 0), "ok")
			dispatch := flowCommand("dispatch", 2, 0)
			write(dispatch, "ok")
			// One branch also protects another order's start and completion.
			maintenance := finish == "return"
			if maintenance {
				write(Command{Action: "create", Item: "MNT-1001", Quantity: 4, RequestID: "slots"}, "ok")
				write(Command{Action: "confirm", ID: "ORD-0002", Revision: 1, RequestID: "confirm-slots"}, "ok")
			}
			l := b.Apply("A", list)
			reserved := 1
			if maintenance {
				reserved++
			}
			if l.ReceiptsReserved != reserved {
				t.Fatal(l)
			}
			for i := 0; i < l.ReceiptsRemaining-reserved; i++ {
				c := flowCommand("receive", 3, 3)
				c.RequestID = fmt.Sprint(i)
				write(c, "insufficient_transit")
			}
			write(flowCommand("receive", 3, 3), "receipt_limit")
			write(flowCommand("receive", 3, 1), "receipt_limit")
			write(flowCommand("settle", 3, 0), "receipt_limit")
			write(Command{Action: "cancel", ID: "ORD-0099", RequestID: "missing"}, "receipt_limit")
			l = b.Apply("A", list)
			if l.ReceiptsReserved != reserved || l.ReceiptsRemaining != reserved || l.Orders[0].ReceiveMin != 2 || !slices.Equal(l.Orders[0].NextActions, []string{"receive", "return"}) {
				t.Fatal(l)
			}
			if r := b.Apply("A", dispatch); !r.Replayed || r.Order.ReceiveMin != 1 || r.ReceiptsRemaining != 125 {
				t.Fatal(r)
			}
			qty := 0
			if finish == "receive" {
				qty = 2
			}
			c := flowCommand(finish, 3, qty)
			denied := errors.New("rejected")
			if _, err := b.ApplyChecked("A", c, func(Result) error { return denied }); err != denied {
				t.Fatal(err)
			}
			write(c, "ok")
			write(flowCommand("settle", 4, 0), "ok")
			if maintenance {
				write(Command{Action: "start", ID: "ORD-0002", Revision: 2, RequestID: "start-slots"}, "ok")
				write(Command{Action: "complete", ID: "ORD-0002", Revision: 3, RequestID: "complete-slots"}, "ok")
			}
			l = b.Apply("A", list)
			if l.ReceiptsRemaining != 0 || l.ReceiptsReserved != 0 || l.Items[0].Available != 24-qty || l.Items[3].Available != 4 {
				t.Fatal(l)
			}
		})
	}
}
