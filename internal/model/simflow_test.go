package model

import (
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/simflow"
)

func TestSimFlowObservation(t *testing.T) {
	o := validObservation()
	o.Target, o.Evidence = "simflow", "sealed"
	for _, action := range []string{"list", "history"} {
		o.SimFlow = NewSimFlow("http", action, "session_limit", 429, false)
		if err := o.Validate(); err != nil {
			t.Fatalf("%s capacity: %v", action, err)
		}
	}
	o.Method = "POST"
	s := NewSimFlowResult("mcp", "create", simflow.New().Apply("scope", simflow.Command{
		Action: "create", Item: "SKU-1001", Quantity: 4, RequestID: "private-request",
	}))
	o.SimFlow = s
	if err := o.Validate(); err != nil || s.Kind != "stock" || strings.Contains(s.Summary(), "SKU") || strings.Contains(s.Summary(), "private") {
		t.Fatal("unexpected projection", err)
	}
	for i, change := range []func(*Observation){
		func(o *Observation) { o.Target = "status" },
		func(o *Observation) { o.SimFlow = nil },
		func(o *Observation) { o.Respond = true },
		func(o *Observation) { o.Passive = true },
		func(o *Observation) { o.Evidence = "" },
		func(o *Observation) { o.Method = "GET" },
		func(o *Observation) { o.WorkflowEntry = "entry" },
		func(o *Observation) { o.SimFlow.Action = "private" },
		func(o *Observation) { o.SimFlow.Kind = "private" },
		func(o *Observation) { o.SimFlow.Code = "private" },
		func(o *Observation) { o.SimFlow.Entry = "ssh" },
		func(o *Observation) { o.SimFlow.Status = 409 },
		func(o *Observation) { o.SimFlow = NewSimFlow("mcp", "list", "ok", 200, true) },
		func(o *Observation) { o.SimFlow = NewSimFlow("mcp", "create", "request_conflict", 409, true) },
		func(o *Observation) { o.SimFlow = NewSimFlow("mcp", "create", "revision_conflict", 409, false) },
	} {
		bad, copyFlow := o, *s
		bad.SimFlow = &copyFlow
		change(&bad)
		if bad.Validate() == nil {
			t.Errorf("accepted invalid observation %d", i)
		}
	}
}

func TestSimFlowWorkspaceResults(t *testing.T) {
	o := validObservation()
	o.Method, o.Target, o.Evidence = "POST", "simflow", "sealed"
	for _, tc := range []struct {
		action, code string
		status       int
	}{
		{"workspace_create", "workspace_created", 200},
		{"workspace_open", "workspace_opened", 200},
		{"workspace_leave", "workspace_left", 200},
		{"workspace_open", "invalid_command", 400},
		{"workspace_create", "workspace_disabled", 403},
		{"workspace_open", "workspace_unavailable", 404},
		{"workspace_create", "workspace_attached", 409},
		{"workspace_open", "workspace_attached", 409},
		{"workspace_leave", "workspace_detached", 409},
		{"workspace_create", "workspace_limit", 429},
		{"receive", "workspace_unavailable", 404},
		{"list", "workspace_unavailable", 404},
		{"invalid", "workspace_unavailable", 404},
	} {
		o.SimFlow = NewSimFlow("http", tc.action, tc.code, tc.status, false)
		if err := o.Validate(); err != nil {
			t.Errorf("%s %s: %v", tc.action, tc.code, err)
		}
		o.SimFlow.Replayed = true
		if o.Validate() == nil {
			t.Errorf("replayed workspace result %s", tc.code)
		}
	}
	for _, s := range []*SimFlow{
		NewSimFlow("http", "workspace_create", "ok", 200, false),
		NewSimFlow("http", "workspace_open", "workspace_created", 200, false),
		NewSimFlow("http", "workspace_open", "workspace_limit", 429, false),
		NewSimFlow("http", "workspace_leave", "workspace_attached", 409, false),
		NewSimFlow("http", "workspace_create", "workspace_unavailable", 404, false),
		NewSimFlow("http", "workspace_leave", "session_limit", 429, false),
		NewSimFlow("http", "workspace_open", "request_conflict", 409, false),
		NewSimFlow("http", "create", "workspace_disabled", 403, false),
		NewSimFlow("http", "dispatch", "insufficient_transit", 409, false),
		NewSimFlow("http", "receive", "insufficient_stock", 409, false),
		NewSimFlow("http", "receive", "ok", 200, false),
	} {
		o.SimFlow = s
		if o.Validate() == nil || s.Summary() != "simflow invalid" {
			t.Errorf("accepted inconsistent projection %+v", s)
		}
	}
	o.Method = "GET"
	o.SimFlow = NewSimFlow("http", "workspace_open", "workspace_opened", 200, false)
	if o.Validate() == nil {
		t.Fatal("workspace action via GET")
	}
	o.SimFlow = NewSimFlow("http", "history", "workspace_unavailable", 404, false)
	if err := o.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestSimFlowFulfillmentProjection(t *testing.T) {
	if got := NewSimFlow("http", "confirm", "ok", 200, false).Summary(); got != "simflow http confirm ok 200 replayed false" {
		t.Fatal("legacy evidence summary changed")
	}
	for _, tc := range []struct{ action, item, state, kind string }{
		{"dispatch", "SKU-1001", "dispatched", "stock"},
		{"receive", "SKU-1001", "partially_received", "stock"},
		{"receive", "SKU-1001", "received", "stock"},
		{"return", "SKU-1001", "returned", "stock"},
		{"settle", "SKU-1001", "settled", "stock"},
		{"start", "MNT-1001", "in_progress", "maintenance"},
		{"complete", "MNT-1001", "completed", "maintenance"},
	} {
		r := simflow.Result{Code: "ok", Status: 200, Replayed: true,
			Order: &simflow.Order{ID: "ORD-0001", Item: tc.item, State: tc.state}}
		s := NewSimFlowResult("mcp", tc.action, r)
		want := "simflow mcp " + tc.action + " ok 200 replayed true " + tc.kind
		if tc.action == "receive" {
			want += " " + tc.state
		}
		if s.Summary() != want {
			t.Fatal("unexpected projection", tc.action)
		}
		bad := *s
		bad.ReceiptState = "private"
		if bad.validResult() {
			t.Fatal("unbounded receipt state")
		}
		bad = *s
		bad.Kind = map[string]string{"stock": "maintenance", "maintenance": "stock"}[s.Kind]
		if bad.validResult() {
			t.Fatal("inconsistent kind", tc.action)
		}
	}
}
