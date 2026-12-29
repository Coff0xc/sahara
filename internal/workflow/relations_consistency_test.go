package workflow

import (
	"reflect"
	"slices"
	"testing"

	"github.com/Coff0xc/sahara/internal/job"
)

// R01. A business object is not a task root. In particular a second reader
// of this exact revision is not a participant in the first reader's handoff.
func TestSharedOrderIndependentTasks(t *testing.T) {
	order := job.DefaultPurchase().Order(42, 1, "approved")
	fact := &BusinessFact{Revision: 1, View: job.BusinessView{
		Edition: 42, Status: "approved", Record: &job.BusinessRecord{Purchase: order},
	}}
	events := []Event{
		{ID: "web", Session: "a", Protocol: "http", Action: job.Open, Signals: []string{job.Offered, job.SSHOffered}, Business: fact},
		{ID: "term", Session: "b", Protocol: "ssh", Action: job.Open, Signals: []string{job.SSHJoined, job.MCPOffered}, Business: fact},
		{ID: "receipt", Session: "c", Protocol: "mcp", Action: job.Receipt, Signals: []string{job.MCPJoined}, Business: fact},
		{ID: "separate", Session: "d", Protocol: "http", Action: job.Open, Signals: []string{job.Offered}, Business: fact},
	}
	edges := []Edge{
		{OriginEvent: "web", OriginSession: "a", DestinationEvent: "term", DestinationSession: "b", Destination: "ssh", Association: "verified_reference"},
		{OriginEvent: "term", OriginSession: "b", DestinationEvent: "receipt", DestinationSession: "c", Destination: "mcp", Association: "verified_reference"},
	}
	for range 2 {
		for _, tasks := range [][]Task{Build(events, edges, nil), BuildForTimeline(events, edges, nil)} {
			if len(tasks) != 2 || Summarize(tasks).Entries["http"] != 2 {
				t.Fatalf("expected two roots: %+v", tasks)
			}
			for _, task := range tasks {
				switch task.ID {
				case "a":
					if !slices.Equal(task.Sessions, []string{"a", "b", "c"}) || len(task.Edges) != 2 || task.Stages[Handoff] != "observed" || task.Stages[Receipt] != "observed" {
						t.Fatalf("incomplete chain: %+v", task)
					}
				case "d":
					if len(task.Sessions) != 1 || len(task.Edges) != 0 || task.Stages[Receipt] == "observed" {
						t.Fatalf("unlinked reader merged: %+v", task)
					}
				default:
					t.Fatalf("unexpected root %q", task.ID)
				}
				for _, e := range task.Events {
					if o := e.Business.View.Record.Purchase; o.Number != "PO-000042" || o.Reserved != 3120 {
						t.Fatalf("changed business fact %+v", o)
					}
				}
			}
		}
		slices.Reverse(events)
		slices.Reverse(edges)
	}
}

// R03. Other records in the issuing session can survive removal of the
// actual issuance. A session match cannot replace missing event evidence.
func TestHandoffEvidenceLateArrivalAndWithdrawal(t *testing.T) {
	start := Event{ID: "start", Session: "a", Protocol: "http", Action: job.Open, Signals: []string{job.Offered}, Received: 1}
	receive := Event{ID: "receive", Session: "b", Protocol: "ssh", Action: job.Open, Signals: []string{job.SSHJoined}, Received: 2}
	issue := Event{ID: "issue", Session: "a", Protocol: "http", Action: job.Preview, Signals: []string{job.SSHOffered}, Received: 3}
	edges := []Edge{{OriginSession: "a", OriginEvent: "issue", DestinationSession: "b", DestinationEvent: "receive", Destination: "ssh", Association: "verified_reference"}}
	initial := []Event{start, receive}
	complete := []Event{start, receive, issue}
	checkIncomplete := func(events []Event) {
		t.Helper()
		for _, tasks := range [][]Task{Build(events, edges, nil), BuildForTimeline(events, edges, nil)} {
			if len(tasks) != 2 || Summarize(tasks).UnknownFragments != 1 {
				t.Fatalf("missing endpoint accepted: %+v", tasks)
			}
			for _, task := range tasks {
				if task.Stages[Handoff] == "observed" || (task.ID == "" && !slices.Contains(task.Gaps, "origin_unavailable")) {
					t.Fatalf("missing evidence not surfaced: %+v", task)
				}
			}
		}
	}
	checkIncomplete(initial)
	confirmed := Build(complete, edges, nil)
	if len(confirmed) != 1 || confirmed[0].ID != "a" || confirmed[0].Stages[Handoff] != "observed" {
		t.Fatalf("late evidence not recognized: %+v", confirmed)
	}
	checkIncomplete(initial)
	other := issue
	other.Session = "b"
	checkIncomplete([]Event{start, receive, other})
	incomplete := receive
	incomplete.ID = "other"
	checkIncomplete([]Event{start, incomplete, issue})
	if edges[0].Association != "verified_reference" || !reflect.DeepEqual(confirmed, Build(complete, edges, nil)) {
		t.Fatal("later review mutated historical evidence")
	}
}
