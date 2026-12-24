package job

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestJobTransitions(t *testing.T) {
	key := strings.Repeat("x", 64)
	arms := map[string]bool{}
	for _, proto := range []string{"http", "ssh"} {
		for i := 0; i < 50; i++ {
			window := Window(key, fmt.Sprint(i))
			prior := []string{}
			step := func(target, ref, choice string, want int, signals ...string) Result {
				t.Helper()
				proof, ok := Proof(target, ref, choice)
				if !ok {
					t.Fatal("fixture proof")
				}
				r := Decide(key, window, proto, "service", target, proof, prior)
				if r.Status != want || !slices.Equal(r.Signals, signals) {
					t.Fatalf("%s %+v want %d %v", target, r, want, signals)
				}
				prior = append(prior, r.Signals...)
				return r
			}
			var msg struct {
				Ticket, Plan string
				Board        Board
			}
			read := func(r Result) {
				t.Helper()
				if err := json.Unmarshal([]byte(r.Body), &msg); err != nil {
					t.Fatal(err)
				}
			}
			step(List, strings.Repeat("0", 32), "", 409)
			read(step(Open, "", "", 200, Offered))
			proof, _ := Proof(List, msg.Ticket, "")
			if Decide(key, window+"new", proto, "service", List, proof, prior).Status != 409 {
				t.Fatal("accepted foreign ticket")
			}
			read(step(List, msg.Ticket, "", 200, Listed))
			first := msg.Board
			choose := func(b Board) (string, string) {
				var ready []Option
				blocked := ""
				for _, o := range b.Options {
					if o.Ready {
						ready = append(ready, o)
					} else {
						blocked = o.ID
					}
				}
				if len(ready) != 2 || blocked == "" || ready[0].Value == ready[1].Value {
					t.Fatal("invalid board")
				}
				if (ready[0].Value < ready[1].Value) == (b.Priority == "lowest") {
					return ready[0].ID, blocked
				}
				return ready[1].ID, blocked
			}
			selected, blocked := choose(first)
			step(Preview, first.Revision, blocked, 422, Miss)
			proof, _ = Proof(Preview, first.Revision, selected)
			r := Decide(key, window, proto, "service", Preview, proof, prior)
			if r.Status != 409 || len(r.Signals) != 2 || r.Signals[0] != Revised {
				t.Fatal(r)
			}
			read(r)
			prior = append(prior, r.Signals...)
			second := msg.Board
			if first.Revision == second.Revision || !slices.Equal(first.Options, second.Options) {
				t.Fatal("revision did not isolate priority")
			}
			next, _ := choose(second)
			arm := Stable
			if next != selected {
				arm = Changed
			}
			if arm != r.Signals[1] {
				t.Fatal("wrong control group")
			}
			arms[proto+arm] = true
			step(Preview, first.Revision, next, 409, Old)
			step(Preview, second.Revision, blocked, 422, Retry)
			step(Submit, msg.Ticket, "", 409)
			read(step(Preview, second.Revision, next, 200, Matched))
			step(Submit, msg.Ticket, "", 409)
			result := step(Submit, msg.Plan, "", 403, Denied)
			if !strings.Contains(result.Body, "unchanged") {
				t.Fatal(result)
			}
		}
	}
	if len(arms) != 4 {
		t.Fatal(arms)
	}
}
func TestJobStrictProof(t *testing.T) {
	ref := strings.Repeat("a", 32)
	for _, bad := range [][3]string{{Open, ref, ""}, {List, ref, "A"}, {Preview, ref, "a"}, {Submit, "bad", ""}, {"other", ref, ""}} {
		if _, ok := Proof(bad[0], bad[1], bad[2]); ok {
			t.Fatal(bad)
		}
	}
}
