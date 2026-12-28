package workflow

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/job"
)

func TestReviewFixtureTaskDenominators(t *testing.T) {
	raw, err := os.ReadFile("../../eval/protocol-chain/review/observations.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Full struct {
			Runs [][]json.RawMessage `json:"runs"`
		} `json:"full_sampling"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	var events []Event
	var edges []Edge
	for i, row := range fixture.Full.Runs {
		var entry string
		var hops []string
		if err := json.Unmarshal(row[0], &entry); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(row[3], &hops); err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("task-%d", i)
		events = append(events, Event{ID: id + "-open", Session: id, Protocol: entry, Action: job.Open, Signals: []string{job.Offered}},
			Event{ID: id + "-retry", Session: id, Protocol: entry, Action: job.Open, Signals: []string{job.Offered}})
		previous := id
		for _, protocol := range hops {
			next := id + "-" + protocol
			edge := Edge{OriginSession: previous, DestinationSession: next, Destination: protocol, Association: "verified_reference"}
			edges = append(edges, edge)
			signal := job.SSHJoined
			action := job.Open
			if protocol == "mcp" {
				signal, action = job.MCPJoined, job.Receipt
			}
			events = append(events, Event{ID: next, Session: next, Protocol: protocol, Action: action, Signals: []string{signal}})
			previous = next
		}
	}
	tasks := Build(events, edges, nil)
	summary := Summarize(tasks)
	if summary.Entries["http"] != 4 || summary.Entries["ssh"] != 4 || summary.UnknownFragments != 0 {
		t.Fatalf("unexpected review denominators: %+v", summary)
	}
	for _, task := range tasks {
		expected := 1
		if task.Entry == "http" {
			expected = 2
		}
		if len(task.Edges) != expected || task.Stages[Display] != "unknown" || task.Stages[Stop] != "unknown" {
			t.Fatalf("unexpected task: %+v", task)
		}
	}
}

func TestMissingOriginIsNotADirectEntry(t *testing.T) {
	events := []Event{
		{ID: "joined", Session: "ssh", Protocol: "ssh", Action: job.Open, Signals: []string{job.SSHJoined, job.Offered}},
		{ID: "old", Session: "old", Protocol: "http", Action: job.Open, Signals: []string{job.Offered}},
		{ID: "closed", Session: "ssh", Protocol: "ssh", EvidenceSource: "ssh_lifecycle", Failure: "timeout"},
	}
	tasks := Build(events, nil, map[string]bool{"ssh": true})
	summary := Summarize(tasks)
	if summary.Entries["ssh"] != 0 || summary.Entries["http"] != 1 || summary.UnknownFragments != 1 {
		t.Fatal(summary)
	}
	for _, task := range tasks {
		if task.ID == "" && (task.Stages[Timeout] != "observed" || !strings.Contains(strings.Join(task.Gaps, ","), "origin_unavailable") ||
			task.Stages[Stop] != "unknown") {
			t.Fatal(task)
		}
	}
}

func TestUnresolvedParentsKeepEventsAndNeverConfirmHandoff(t *testing.T) {
	events := []Event{{ID: "one", Session: "a", Protocol: "http", Action: job.Open}, {ID: "two", Session: "b", Protocol: "ssh", Action: job.Open}, {ID: "three", Session: "c", Protocol: "ssh", Action: job.Open, Signals: []string{job.SSHJoined}}}
	edge := func(from, to string) Edge {
		return Edge{Association: "verified_reference", OriginSession: from, DestinationSession: to}
	}
	for name, edges := range map[string][]Edge{
		"missing":           {edge("removed", "c")},
		"conflict":          {edge("a", "c"), edge("b", "c")},
		"conflict reversed": {edge("b", "c"), edge("a", "c")},
		"cycle":             {edge("b", "c"), edge("c", "b")},
	} {
		t.Run(name, func(t *testing.T) {
			tasks := Build(events, edges, nil)
			if len(tasks) != 3 || tasks[2].ID != "" {
				t.Fatal(tasks)
			}
			for _, task := range tasks {
				if len(task.Events) != 1 || task.Stages[Handoff] != "unknown" {
					t.Fatal(task)
				}
				for _, e := range task.Edges {
					if e.Association == "verified_reference" {
						t.Fatal(e)
					}
				}
			}
			if edges[0].Association != "verified_reference" {
				t.Fatal("mutated original evidence")
			}
		})
	}
}

func TestDisplayedAndUnsampledRemainSeparateFromStop(t *testing.T) {
	tasks := Build([]Event{
		{ID: "published-link", Session: "displayed", Protocol: "http", Action: "entry_display", EvidenceSource: "probe_entry"},
		{ID: "sample-miss", Session: "unsampled", Protocol: "http", Action: "entry_attempt", EvidenceSource: "probe_entry", Failure: "not_sampled"},
	}, nil, nil)
	summary := Summarize(tasks)
	if summary.Entries["http"] != 2 || summary.ObservedStages["http"][Display] != 1 ||
		summary.ObservedStages["http"][Attempt] != 1 || summary.ObservedStages["http"][Admission] != 0 {
		t.Fatal(summary)
	}
	for _, task := range tasks {
		if task.Stages[Stop] != "unknown" {
			t.Fatal(task)
		}
	}
}
