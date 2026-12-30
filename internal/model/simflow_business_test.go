package model

import (
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

func TestSimFlowBusinessEvidence(t *testing.T) {
	o := validObservation()
	o.Target, o.Method, o.Evidence = "simflow", "POST", "sealed"
	o.SimFlow = NewBusinessResult("inspect", bizsim.Result{
		Status: 200, Code: "ok", Resource: "factory-quality-inspections", Record: &bizsim.Record{ID: "private"},
	})
	if o.Validate() != nil || o.SimFlow.Summary() != "simflow http inspect ok 200 replayed false business manufacturing" {
		t.Fatal("bad industry projection")
	}
	for _, mutate := range []func(*SimFlow){
		func(s *SimFlow) { s.Action = "private" },
		func(s *SimFlow) { s.Group = "private" },
		func(s *SimFlow) { s.Code = "private" },
		func(s *SimFlow) { s.Entry = "ssh" },
		func(s *SimFlow) { s.ReceiptState = "received" },
		func(s *SimFlow) { s.Status = 409 },
		func(s *SimFlow) { s.Action, s.Replayed = "list", true },
	} {
		event := *o.SimFlow
		mutate(&event)
		if event.Summary() != "simflow invalid" {
			t.Fatal("invalid industry evidence accepted")
		}
	}
	o.SimFlow = NewBusinessResult("private", bizsim.Result{Status: 409, Code: "private", Replayed: true})
	if o.Validate() != nil || strings.Contains(o.SimFlow.Summary(), "private") {
		t.Fatal("unbounded business label")
	}
	o.SimFlow = NewBusinessResult("history", bizsim.Result{Status: 200, Code: "ok"})
	if o.Validate() == nil {
		t.Fatal("business history submitted as POST")
	}
	o.Method = "GET"
	if o.Validate() != nil {
		t.Fatal("history event rejected")
	}
	o.SimFlow.Entry = "mcp"
	if o.Validate() == nil {
		t.Fatal("MCP history via GET")
	}
	o.Method = "POST"
	if o.Validate() != nil {
		t.Fatal("MCP history rejected")
	}
}
