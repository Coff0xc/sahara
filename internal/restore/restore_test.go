package restore

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestTicketRulesAndSessionIsolation(t *testing.T) {
	positions := map[int]bool{}
	ids := map[string]bool{}
	for i := range 256 {
		key := fmt.Sprint(i)
		ticket, expected, plan := New(key, "window", "test")
		raw, _ := json.Marshal(ticket)
		if len(ticket.Points) != 5 || strings.Contains(string(raw), plan) || ids[plan] {
			t.Fatal("invalid inventory or plan disclosure")
		}
		ids[plan] = true
		best := -1
		for index, point := range ticket.Points {
			if ids[point.ID] {
				t.Fatal("reused snapshot ID")
			}
			ids[point.ID] = true
			if point.Environment == "staging" && point.Verified && point.Checkpoint <= ticket.Target && (best < 0 || point.Checkpoint > ticket.Points[best].Checkpoint) {
				best = index
			}
		}
		if best < 0 {
			t.Fatal("no eligible snapshot")
		}
		positions[best] = true
		p := ticket.Points[best]
		if expected != PreviewInput(p.ID, ticket.Target-p.Checkpoint) {
			t.Fatal("verifier and inventory disagree")
		}
		_, again, same := New(key, "window", "test")
		_, next, other := New(key, "next", "test")
		if again != expected || same != plan || next == expected || other == plan {
			t.Fatal("window binding")
		}
	}
	if len(positions) != 5 {
		t.Fatal("answer position does not vary")
	}
}
