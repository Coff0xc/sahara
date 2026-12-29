package factbench

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/risk"
	"github.com/Coff0xc/sahara/internal/workflow"
)

// Replay normalized server observations through the same handoff, risk and
// shadow-finding rules as an investigation. Missing evidence produces no vote.
func handoffFinding(events []workflow.Event, edges []workflow.Edge, status int, outcome string) (casework.Finding, string) {
	tasks := workflow.Build(events, edges, nil)
	if len(tasks) != 1 || tasks[0].ID == "" || len(tasks[0].Gaps) != 0 ||
		tasks[0].Stages[workflow.Handoff] != "observed" {
		return casework.Finding{}, ""
	}
	task := tasks[0]
	// These fixtures consist of an issuance, its redemption and one decision.
	// A link between sessions alone cannot establish the observed order.
	if len(task.Events) != 3 || len(task.Edges) != 1 {
		return casework.Finding{}, ""
	}
	from, to, last := task.Events[0], task.Events[1], task.Events[2]
	edge := task.Edges[0]
	if edge.Association != "verified_reference" || edge.RevokedAt != nil ||
		edge.OriginEvent != from.ID || edge.OriginSession != from.Session || !slices.Contains(from.Stages, workflow.Issuance) ||
		edge.DestinationEvent != to.ID || edge.DestinationSession != to.Session || !slices.Contains(to.Stages, workflow.Redemption) ||
		from.Received >= to.Received || to.Received >= last.Received || to.Session != last.Session || to.Sequence+1 != last.Sequence {
		return casework.Finding{}, ""
	}
	var facts []casework.Fact
	for _, e := range task.Events {
		f := casework.ProjectEvent(e.ID, e.Session, e.Protocol, e.Sequence, int64(e.Received*1000), e.Action, e.Signals)
		if e.ID == last.ID {
			f.Decision = risk.Assess(e.ID, status, outcome, e.Signals).Reason
		}
		facts = append(facts, f)
	}
	verified := []casework.Edge{{Origin: from.ID, Destination: to.ID}}
	for _, f := range casework.Evaluate(facts, verified, nil) {
		if f.Rule != "verified-handoff-write-denied" {
			continue
		}
		if last.Action == job.Submit && status == 403 && outcome == "unchanged" && f.Result == "matched" && slices.Contains(f.Support, last.ID) {
			return f, "anomaly"
		}
		if last.Action == job.Preview && status == 200 && outcome == "preview" &&
			f.Result == "not_matched" && slices.Contains(f.Counter, last.ID) && facts[len(facts)-1].Decision == "read_only_action" {
			return f, "normal"
		}
	}
	return casework.Finding{}, ""
}

// The entry hint is a fallible alert. Its redelivery is the same observation.
// The case rule uses center events. A distinct synthetic application journal
// supplies the final receipt, never a second vote for the case rule itself.
func honeypotCase(id int, denied bool) Case {
	c := Case{ID: id, Scenario: "handoff_read", Truth: "normal"}
	action, signal, status, outcome := job.Preview, job.Matched, 200, "preview"
	hint, receipt := "anomaly", "preview_recorded"
	if denied {
		c.Scenario, c.Truth = "handoff_denied", "anomaly"
		action, signal, status, outcome = job.Submit, job.Denied, 403, "unchanged"
		hint, receipt = "normal", "denial_recorded"
	}
	add := func(observed, received int, channel, origin, claim string, evidence any) {
		raw, _ := json.Marshal([]any{id, origin, observed, claim, evidence})
		c.Events = append(c.Events, Event{ID: len(c.Events) + 1, ObservedMS: observed, ReceivedMS: received,
			Channel: channel, Origin: origin, Signal: claim, Proof: fmt.Sprintf("%x", sha256.Sum256(raw))})
	}
	add(100, 110, "http", "entry_hint", hint, "entry")
	add(100, 190, "ssh", "entry_hint", hint, "entry")
	events := []workflow.Event{
		{ID: "issued", Session: "web", Protocol: "http", Sequence: 1, Received: 0.1, Action: job.Open, Signals: []string{job.Offered, job.SSHOffered}},
		{ID: "joined", Session: "terminal", Protocol: "ssh", Sequence: 1, Received: 0.2, Action: job.Open, Signals: []string{job.SSHJoined}},
		{ID: "decision", Session: "terminal", Protocol: "ssh", Sequence: 2, Received: 0.3, Action: action, Signals: []string{signal}},
	}
	edges := []workflow.Edge{{OriginEvent: "issued", OriginSession: "web", DestinationEvent: "joined", DestinationSession: "terminal", Destination: "ssh", Association: "verified_reference"}}
	if finding, vote := handoffFinding(events, edges, status, outcome); vote != "" {
		add(300, 340, "ssh", "case_rule", vote, []any{workflow.Version, risk.Version, events, edges, status, outcome, finding})
	}
	switch receipt {
	case "preview_recorded":
		add(320, 510, "mcp", "receipt", "normal", receipt)
	case "denial_recorded":
		add(320, 510, "mcp", "receipt", "anomaly", receipt)
	}
	return c
}
