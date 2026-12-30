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
