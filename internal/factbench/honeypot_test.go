package factbench

import (
	"testing"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/workflow"
)

func TestFactHoneypotEvidence(t *testing.T) {
	for _, denied := range []bool{false, true} {
		c := honeypotCase(1, denied)
		e := c.Events
		if len(e) != 4 || e[0].Proof != e[1].Proof || e[2].Origin != "case_rule" || e[0].Signal == c.Truth ||
			e[2].Signal != c.Truth || e[3].Signal != c.Truth || e[3].Proof == e[2].Proof {
			t.Fatal("unexpected receipt or case signal", c)
		}
	}
	events := []workflow.Event{
		{ID: "a", Session: "from", Protocol: "http", Received: 1, Sequence: 1, Action: job.Open, Signals: []string{job.SSHOffered}},
		{ID: "b", Session: "to", Protocol: "ssh", Received: 2, Sequence: 1, Action: job.Open, Signals: []string{job.SSHJoined}},
		{ID: "c", Session: "to", Protocol: "ssh", Received: 3, Sequence: 2, Action: job.Submit, Signals: []string{job.Denied}},
	}
	edges := []workflow.Edge{{OriginEvent: "a", OriginSession: "from", DestinationEvent: "b", DestinationSession: "to", Association: "verified_reference"}}
	if _, vote := handoffFinding(events, edges, 403, "unchanged"); vote != "anomaly" {
		t.Fatal(vote)
	}
	if _, vote := handoffFinding(events, edges, 403, ""); vote != "" {
		t.Fatal("incomplete decision cast a vote", vote)
	}
	if _, vote := handoffFinding(events, nil, 403, "unchanged"); vote != "" {
		t.Fatal("missing edge cast a vote", vote)
	}
	events[2].Action, events[2].Signals = job.Preview, []string{job.Matched}
	if _, vote := handoffFinding(events, edges, 200, ""); vote != "" {
		t.Fatal("unconfirmed preview cast a vote", vote)
	}
	edges[0].OriginEvent = "absent"
	if _, vote := handoffFinding(events, edges, 200, "preview"); vote != "" {
		t.Fatal("nonexistent issuance cast a vote", vote)
	}
	edges[0].OriginEvent = "a"
	events[2].Received = 1.5
	if _, vote := handoffFinding(events, edges, 200, "preview"); vote != "" {
		t.Fatal("preview before redemption cast a vote", vote)
	}
	events[2].Received = 3
	events[2].Action, events[2].Signals = job.Submit, []string{job.Denied}
	edges[0].Association = "destination_missing"
	if _, vote := handoffFinding(events, edges, 403, "unchanged"); vote != "" {
		t.Fatal("unverified edge cast a vote", vote)
	}
}
