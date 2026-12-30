package model

import (
	"testing"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

func TestSimFlowIntakeEvidence(t *testing.T) {
	const resource = "hospitality-linen-inventory"
	row := bizsim.Record{Resource: resource, ID: "SIM-example-2-3", FlowVersion: 1, Revision: 2, Quantity: 5, State: "returned",
		Fields: map[string]string{"review_status": "通过", "review_revision": "2", "scene_version": "2", "verified_qty": "5"}}
	r := bizsim.Result{Resource: resource, Status: 200, Code: "ok", Simulated: true, Record: &row}
	event := NewBusinessResult("inspect", r)
	if event.Summary() != "simflow http intake_review ok 200 replayed false business hospitality" {
		t.Fatal("review result omitted or extra fields exposed")
	}
	event.Entry = "mcp"
	if event.Summary() == "simflow invalid" {
		t.Fatal("MCP review rejected")
	}
	for _, label := range []string{"intake_review", "intake_hold", "intake_remedy"} {
		if NewBusinessResult(label, r).Action != "transition" {
			t.Fatal("client-selected evidence label")
		}
		for _, change := range []func(*SimFlow){
			func(e *SimFlow) { e.Group = "" },
			func(e *SimFlow) { e.Replayed = true },
			func(e *SimFlow) { e.Code, e.Status = "rule_conflict", 409 },
		} {
			copy := *event
			copy.Action = label
			change(&copy)
			if copy.Summary() != "simflow invalid" {
				t.Fatal("invalid review accepted")
			}
		}
	}
	for _, change := range []func(*bizsim.Result){
		func(r *bizsim.Result) { r.Replayed = true },
		func(r *bizsim.Result) { r.Simulated = false },
		func(r *bizsim.Result) { r.Record.Revision++ },
		func(r *bizsim.Result) { r.Record.ID = "BIZ-0001" },
		func(r *bizsim.Result) { r.Record.State = "intake_hold" },
		func(r *bizsim.Result) { r.Record.Quantity++ },
		func(r *bizsim.Result) { r.Record.Fields["scene_version"] = "0" },
		func(r *bizsim.Result) { r.Record.Fields["review_status"] = "隔离" },
	} {
		other := r.Clone()
		change(&other)
		if NewBusinessResult("inspect", other).Action != "inspect" {
			t.Fatal("ordinary action counted as intake review")
		}
	}
}
