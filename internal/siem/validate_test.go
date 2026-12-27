package siem

import (
	"testing"

	"github.com/Coff0xc/sahara/internal/risk"
	"github.com/Coff0xc/sahara/internal/workflow"
)

func TestExternalAllowlistAcceptsTypedProducer(t *testing.T) {
	task := &workflow.Task{ID: "legacy-task", Entry: "ssh", Gaps: []string{"origin_unavailable", "retention_gap:details"}}
	step := &workflow.Event{Protocol: "mcp", Action: "root", Stages: []string{workflow.Use, workflow.Denial}}
	records := []Record{
		{ID: "legacy", Session: "legacy-session", Sequence: 1, Created: 1234, Action: "unknown_action", Protocol: "private"},
		{ID: "legacy", Kind: "ssh_closed", Protocol: "ssh", Closure: "idle_timeout", Action: "connection_closed", Sequence: 2, Created: 1235},
		{ID: "legacy", Sequence: 3, Created: 1236, Decision: &risk.Decision{Version: risk.Version, Level: "high", Reason: "validated_write_denied", Outcome: "rejected_unchanged"}},
	}
	for _, rec := range records {
		for _, event := range []Event{FromRecord(rec, nil, nil), FromRecord(rec, step, task)} {
			if !ValidExternal(event) {
				t.Fatalf("rejected producer event %d", rec.Sequence)
			}
		}
	}
	event := FromRecord(records[2], step, task)
	event.Sahara.Risk.Reason = "free-text"
	if ValidExternal(event) {
		t.Fatal("accepted free text as permission risk reason")
	}
}
