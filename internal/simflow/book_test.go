package simflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	list    = Command{Action: "list"}
	history = Command{Action: "history"}
	draft   = Command{Action: "create", Item: "SKU-1001", Quantity: 2, RequestID: "request-1"}
)

func TestReservations(t *testing.T) {
	b := New()
	apply := func(c Command, want string) Result {
		t.Helper()
		r := b.Apply("A", c)
		if r.Code != want || (want == "ok" && r.Status != 200) || (want != "ok" && r.Status != 409) {
			t.Fatalf("%s: got %+v, want %s", c.Action, r, want)
		}
		return r
	}
	balance := func(available, reserved int) {
		t.Helper()
		i := apply(list, "ok").Items[0]
		if i.Available != available || i.Reserved != reserved {
			t.Fatalf("stock=%+v, want available %d reserved %d", i, available, reserved)
		}
	}
	if r := apply(list, "ok"); !slices.Contains(r.NextActions, "create") || len(r.Orders) != 0 {
		t.Fatalf("initial list: %+v", r)
	}
	a := apply(draft, "ok").Order
	if a.State != "draft" || a.Revision != 1 || !slices.Equal(a.NextActions, []string{"update", "confirm", "cancel"}) {
		t.Fatalf("draft: %+v", a)
	}
	balance(22, 2)
	other := apply(Command{Action: "create", Item: draft.Item, Quantity: 20}, "ok").Order
	balance(2, 22)
	tooMany := Command{Action: "update", ID: a.ID, Quantity: 5, Revision: 1, RequestID: "too-many"}
	apply(tooMany, "insufficient_stock")
	balance(2, 22)
	apply(Command{Action: "update", ID: a.ID, Quantity: 4, Revision: 1}, "ok")
	balance(0, 24)
	apply(Command{Action: "confirm", ID: a.ID, Revision: 1}, "revision_conflict")
	apply(Command{Action: "update", ID: a.ID, Quantity: 3, Revision: 2}, "ok")
	balance(1, 23)
	if r := apply(Command{Action: "cancel", ID: other.ID}, "ok"); r.Order.State != "cancelled" {
		t.Fatal(r)
	}
	balance(21, 3)
	if !apply(tooMany, "insufficient_stock").Replayed {
		t.Fatal("failed receipt was lost")
	}
	confirm := Command{Action: "confirm", ID: a.ID, Revision: 3, RequestID: "finish"}
	if r := apply(confirm, "ok"); r.Order.State != "confirmed" || r.Order.Revision != 4 {
		t.Fatal(r)
	}
	if !apply(confirm, "ok").Replayed {
		t.Fatal("confirmation was repeated")
	}
	apply(Command{Action: "cancel", ID: a.ID}, "state_conflict")
	apply(Command{Action: "confirm", ID: other.ID}, "state_conflict")
	apply(Command{Action: "cancel", ID: a.ID, RequestID: confirm.RequestID}, "request_conflict")
	balance(21, 0)
	h := apply(history, "ok").History
	if len(h) != 6 || h[0].Order.Quantity != 2 || h[2].Order.Quantity != 4 || h[5].Sequence != 6 || h[5].Order.State != "confirmed" {
		t.Fatal(h)
	}
}

func TestSessionAndTenantIsolation(t *testing.T) {
	b := New()
	const scope = "tenant-7/session-private"
	created := b.Apply(scope, draft)
	for _, other := range []string{"tenant-7/another", "tenant-8/session-private"} {
		l := b.Apply(other, list)
		if len(l.Orders) != 0 || l.Items[0].Available != 24 || len(b.Apply(other, history).History) != 0 {
			t.Fatal("state leaked")
		}
		if r := b.Apply(other, Command{Action: "cancel", ID: created.Order.ID}); r.Status != 404 || r.Code != "order_not_found" {
			t.Fatal(r)
		}
		if r := b.Apply(other, draft); r.Replayed || r.Status != 200 {
			t.Fatal(r)
		}
	}
	c := Command{Action: "create", Item: "MNT-1001", Quantity: 4}
	m := b.Apply(scope, c)
	if m.Status != 200 || b.Apply(scope, c).Code != "insufficient_stock" {
		t.Fatal(m)
	}
	if r := b.Apply(scope, Command{Action: "cancel", ID: m.Order.ID}); r.Status != 200 || b.Apply(scope, c).Status != 200 {
		t.Fatal(r)
	}
	for _, r := range []Result{created, b.Apply(scope, list), b.Apply(scope, history)} {
		data, err := json.Marshal(r)
		if err != nil || strings.Contains(string(data), scope) || strings.Contains(string(data), draft.RequestID) {
			t.Fatalf("unexpected wire output: %s, %v", data, err)
		}
	}
}

func TestCheckedCommitAndDetachedResults(t *testing.T) {
	b := New()
	denied := errors.New("event rejected")
	r, err := b.ApplyChecked("A", draft, func(r Result) error {
		if r.Order == nil || r.Replayed {
			t.Fatal(r)
		}
		if b.Apply("B", draft).Status != 200 {
			t.Fatal("independent scope blocked")
		}
		return denied
	})
	if err != denied || r.Order != nil || len(b.Apply("A", history).History) != 0 || b.Apply("A", list).Items[0].Available != 24 {
		t.Fatal("failed evidence write changed ledger")
	}
	mutate := func(r Result) error {
		r.Order.Quantity = 91
		r.Order.NextActions[0] = "bad"
		r.NextActions[0] = "bad"
		return nil
	}
	r, err = b.ApplyChecked("A", draft, mutate)
	if err != nil || r.Replayed || r.Order.Quantity != 2 {
		t.Fatal(r, err)
	}
	_ = mutate(r)
	l := b.Apply("A", list)
	l.Items[0].Available = 999
	l.Orders[0].Quantity = 999
	h := b.Apply("A", history)
	h.History[0].Order.Quantity = 999
	r = b.Apply("A", draft)
	if !r.Replayed || r.Order.Quantity != 2 || r.Order.NextActions[0] != "update" || r.NextActions[0] != "list" ||
		b.Apply("A", list).Items[0].Available != 22 || b.Apply("A", history).History[0].Order.Quantity != 2 {
		t.Fatal("caller mutated a stored result", r)
	}
	for _, c := range []Command{draft, list, history, {Action: "other"}, {Action: "confirm", ID: r.Order.ID}} {
		calls := 0
		_, err = b.ApplyChecked("A", c, func(Result) error { calls++; return denied })
		if calls != 1 || err != denied {
			t.Fatalf("callback %s: %d %v", c.Action, calls, err)
		}
	}
	if b.Apply("A", list).Orders[0].State != "draft" {
		t.Fatal("failed confirmation was committed")
	}
}

func TestBoundedInputs(t *testing.T) {
	b := New()
	for _, scope := range []string{"", " ", strings.Repeat("x", 513)} {
		if r := b.Apply(scope, draft); r.Status != 400 || r.Code != "invalid_scope" {
			t.Fatal(r)
		}
	}
	for _, c := range []Command{
		{}, {Action: "create ", Item: draft.Item, Quantity: 1}, {Action: "create", Item: "unknown", Quantity: 1},
		{Action: "create", Item: draft.Item, Quantity: 100}, {Action: "create", Item: draft.Item, Quantity: 0},
		{Action: "create", Item: draft.Item, Quantity: 1, Revision: 1}, {Action: "update", ID: "ORD-0001", Quantity: -1},
		{Action: "list", Item: draft.Item}, {Action: "history", RequestID: "x"},
		{Action: "cancel", ID: "ORD-0001", Revision: -1}, {Action: "confirm", ID: "ORD-0001", Quantity: 1},
		{Action: "confirm", ID: "ORD-0001\n"}, {Action: "cancel", ID: "abc/1234"},
		{Action: "confirm", ID: "ORD-0001", RequestID: "ref 123"},
		{Action: "confirm", ID: "ORD-0001", RequestID: strings.Repeat("r", 65)},
	} {
		if r := b.Apply("A", c); r.Status != 400 || r.Code != "invalid_command" {
			t.Fatal(c, r)
		}
	}
	if len(b.sessions) != 0 {
		t.Fatal("invalid inputs allocated state")
	}
}

func TestConcurrentReservationsAndReplay(t *testing.T) {
	b := New()
	const n = 64
	run := func(makeCommand func(int) Command) map[string]int {
		results := make(chan Result, n)
		start := make(chan struct{})
		for i := range n {
			go func() { <-start; results <- b.Apply("A", makeCommand(i)) }()
		}
		close(start)
		counts := map[string]int{}
		for range n {
			r := <-results
			if r.Replayed {
				counts["replay"]++
			} else {
				counts[r.Code]++
			}
		}
		return counts
	}
	if counts := run(func(int) Command { return draft }); counts["ok"] != 1 || counts["replay"] != n-1 {
		t.Fatal(counts)
	}
	counts := run(func(i int) Command {
		return Command{Action: "create", Item: draft.Item, Quantity: 1, RequestID: fmt.Sprintf("new-%d", i)}
	})
	if counts["ok"] != 22 || counts["insufficient_stock"] != n-22 {
		t.Fatal(counts)
	}
	counts = run(func(i int) Command {
		return Command{Action: []string{"confirm", "cancel"}[i%2], ID: "ORD-0001"}
	})
	if counts["ok"] != 1 || counts["state_conflict"] != n-1 {
		t.Fatal(counts)
	}
	l := b.Apply("A", list)
	if l.Items[0].Reserved != 22 || len(l.Orders) != 23 || len(b.Apply("A", history).History) != 24 {
		t.Fatal(l)
	}
}

func TestLimitsAndExpiry(t *testing.T) {
	b := New()
	now := time.Unix(1000, 0)
	b.now = func() time.Time { return now }
	for i := range maxSessions {
		if r := b.Apply(fmt.Sprint(i), draft); r.Status != 200 {
			t.Fatal(r)
		}
	}
	for _, c := range []Command{list, history, draft} {
		if r := b.Apply("overflow", c); r.Code != "session_limit" || r.Status != 429 {
			t.Fatal(r)
		}
	}
	now = now.Add(idleTTL - time.Second)
	if !b.Apply("0", draft).Replayed {
		t.Fatal("live receipt evicted")
	}
	now = now.Add(time.Second)
	if r := b.Apply("1", draft); r.Status != 200 || r.Replayed || len(b.sessions) != 2 {
		t.Fatal("expiry", r, len(b.sessions))
	}
	for i := 1; i < maxReceipts; i++ {
		c := Command{Action: "update", ID: "ORD-0001", Quantity: 1 + i%2, RequestID: fmt.Sprintf("u-%d", i)}
		if r := b.Apply("0", c); r.Status != 200 {
			t.Fatal(r)
		}
	}
	if r := b.Apply("0", Command{Action: "confirm", ID: "ORD-0001", RequestID: "final"}); r.Code != "receipt_limit" || !b.Apply("0", draft).Replayed {
		t.Fatal("receipt overflow", r)
	}
	h := b.Apply("0", history).History
	if len(h) != maxHistory || h[0].Sequence != maxReceipts-maxHistory+1 || h[len(h)-1].Sequence != maxReceipts {
		t.Fatal(h)
	}
	for range maxOrders {
		r := b.Apply("orders", Command{Action: "create", Item: draft.Item, Quantity: 1})
		if r.Status != 200 || b.Apply("orders", Command{Action: "cancel", ID: r.Order.ID}).Status != 200 {
			t.Fatal(r)
		}
	}
	if r := b.Apply("orders", draft); r.Code != "order_limit" || slices.Contains(b.Apply("orders", list).NextActions, "create") {
		t.Fatal(r)
	}
}
