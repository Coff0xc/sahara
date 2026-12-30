package bizsim

import (
	"reflect"
	"slices"
	"strconv"
	"testing"
)

// Take a valid path to completion through the workspace, including the
// server's advertised actions. Do not count cancellation as completion.
func TestServiceRecipesComplete(t *testing.T) {
	groups := []string{"business", "internet", "retail", "media", "payments", "finance", "web3", "healthcare", "education", "gov", "hospitality", "agriculture", "construction", "research"}
	n := 0
	for id, info := range resourceInfo {
		if !slices.Contains(groups, info.Group) {
			continue
		}
		switch Canonical(id) {
		case roomInventory, civicDesk, hotelDesk:
			if _, ok := Profile(id); ok {
				t.Fatal("legacy overwritten", id)
			}
			continue
		}
		n++
		t.Run(id, func(t *testing.T) {
			p, ok := Profile(id)
			if !ok || p.Resource != id || len(p.Reserved) == 0 {
				t.Fatal("missing independent workflow")
			}
			s := serviceRun{t: t, scene: serviceScene(), tick: 5}
			var r Record
			for iteration := 0; iteration < 10; iteration++ {
				var step Step
				for _, candidate := range p.Steps {
					if !candidate.matches(r.State, r.Fields) || slices.Contains([]string{"cancel", "rework", "extend", "exception"}, candidate.Action) {
						continue
					}
					step = candidate
					break
				}
				if step.Action == "" {
					if len(r.NextActions) != 0 || r.Revision < 3 || r.State == "cancelled" {
						t.Fatalf("unfinished: %+v", r)
					}
					s.tick += 6
					restored := s.find(id, r.ID)
					if restored.State != r.State || restored.Revision != r.Revision || restored.Quantity != r.Quantity {
						t.Fatal("lost terminal state")
					}
					history := s.apply(Command{Resource: id, Action: "history"}).History
					if len(history) != r.Revision || !reflect.DeepEqual(history[len(history)-1].Record, r) {
						t.Fatal("inconsistent history")
					}
					return
				}
				if r.ID != "" && !slices.Contains(r.NextActions, step.Action) {
					t.Fatal("missing action", step.Action)
				}
				c := Command{Resource: id, Action: step.Action, ID: r.ID, Revision: r.Revision, Fields: map[string]string{}}
				if step.Action == "create" {
					c.Quantity = step.Max
				}
				if step.Partial {
					c.Quantity = r.Quantity
				}
				for _, field := range step.Fields {
					value := strconv.Itoa(field.Min)
					if len(field.Options) > 0 {
						value = field.Options[0]
					}
					c.Fields[field.Key] = value
				}
				r = s.write(c, step.To)
				if step.Partial && (slices.Contains(p.Reserved, r.State) || r.Fields["remaining"] != "0" || r.Fields["available"] != r.Fields["capacity"]) {
					t.Fatalf("capacity held after handoff: %+v", r)
				}
				for key := range r.Fields {
					if p.Labels[key] == "" {
						t.Errorf("missing label for %q", key)
					}
				}
			}
			t.Fatal("unbounded path")
		})
	}
	if n != 95 {
		t.Fatalf("got %d service profiles", n)
	}
}

func svcCommand(r Record, action string, fields ...string) Command {
	c := serviceAction(r, action)
	c.Fields = map[string]string{}
	for i := 0; i < len(fields); i += 2 {
		c.Fields[fields[i]] = fields[i+1]
	}
	return c
}

func TestServiceRecipesAppointments(t *testing.T) {
	s := serviceRun{t: t}
	req := Command{Resource: "gov-civic-appointments", Action: "create", Quantity: 8}
	a := s.write(req, "requested")
	b := s.write(req, "requested")
	c := s.write(req, "requested")
	a = s.write(svcCommand(a, "allocate", "slot", "第一场"), "booked")
	a = s.write(serviceAction(a, "checkin"), "arrived")
	blocked := svcCommand(b, "allocate", "slot", "第一场")
	blocked.RequestID = "blocked"
	if s.apply(blocked).Code != "capacity_exceeded" {
		t.Fatal("overbooked window")
	}
	c = s.write(svcCommand(c, "allocate", "slot", "第二场"), "booked")
	s.write(serviceAction(c, "cancel"), "cancelled")
	s.write(serviceAction(a, "checkout"), "completed")
	if result := s.apply(blocked); !result.Replayed || result.Code != "capacity_exceeded" {
		t.Fatal("missing rejection receipt")
	}
	s.write(svcCommand(b, "allocate", "slot", "第一场"), "booked")
	r := s.write(Command{Resource: "gov-permit-register", Action: "create", Quantity: 2}, "submitted")
	r = s.write(svcCommand(r, "inspect", "docs", "待补"), "reviewed")
	if s.apply(serviceAction(r, "sign")).Status != 409 {
		t.Fatal("premature signoff")
	}
	r = s.write(serviceAction(r, "rework"), "supplemented")
	r = s.write(serviceAction(r, "reinspect"), "complete")
	r = s.write(serviceAction(r, "sign"), "registered")
	if r.Fields["initial_docs"] != "待补" || r.Fields["docs"] != "齐全" {
		t.Fatal("lost document status")
	}
}

func TestServiceRecipesRetail(t *testing.T) {
	s := serviceRun{t: t}
	r := s.write(Command{Resource: "retail-stock-movement", Action: "create", Quantity: 9, Fields: map[string]string{"sku": "C-16", "zone": "周转区"}}, "requested")
	r = s.write(serviceAction(r, "allocate"), "held")
	part := serviceAction(r, "ship")
	part.Quantity = 6
	r = s.write(part, "held")
	if r.Fields["remaining"] != "3" || s.apply(serviceAction(r, "sign")).Status != 409 {
		t.Fatal("partial release")
	}
	part = serviceAction(r, "ship")
	part.Quantity = 4
	if s.apply(part).Status != 400 {
		t.Fatal("over shipment")
	}
	part.Quantity = 3
	r = s.write(part, "shipped")
	r = s.write(serviceAction(r, "sign"), "received")
	if r.Fields["sku"] != "C-16" || r.Fields["zone"] != "周转区" || r.Fields["processed"] != "9" {
		t.Fatal(r)
	}
	d := s.write(Command{Resource: "retail-returns-desk", Action: "create", Quantity: 4}, "requested")
	d = s.write(svcCommand(d, "inspect", "condition", "包装破损"), "checked")
	if s.apply(serviceAction(d, "stock")).Status != 409 {
		t.Fatal("restocked damaged returns")
	}
	s.write(serviceAction(d, "exception"), "isolated")
}

func TestServiceRecipesReconciliation(t *testing.T) {
	s := serviceRun{t: t}
	r := s.write(Command{Resource: "payments-settlement", Action: "create", Quantity: 10}, "pending")
	r = s.write(svcCommand(r, "inspect", "left_total", "10", "right_total", "13"), "checked")
	if r.Fields["delta"] != "-3" || s.apply(serviceAction(r, "sign")).Status != 409 || s.apply(svcCommand(r, "resolve", "adjustment", "3")).Status != 400 {
		t.Fatal("unbalanced batch")
	}
	r = s.write(svcCommand(r, "resolve", "adjustment", "-3"), "balanced")
	if r.Fields["adjusted"] != "10" || r.Fields["right_total"] != "13" {
		t.Fatal("lost original total")
	}
	s.write(serviceAction(r, "sign"), "closed")
	r = s.write(Command{Resource: "payments-routing", Action: "create", Quantity: 6}, "pending")
	if s.apply(svcCommand(r, "allocate", "partitions", "4")).Status != 400 {
		t.Fatal("uneven distribution")
	}
	r = s.write(svcCommand(r, "allocate", "partitions", "2"), "partitioned")
	if r.Fields["rows_per_partition"] != "3" {
		t.Fatal(r)
	}
	r = s.write(Command{Resource: "construction-quality-checklist", Action: "create", Quantity: 5}, "pending")
	if s.apply(svcCommand(r, "inspect", "issues", "6")).Code != "invalid_fields" {
		t.Fatal("more issues than inspected items")
	}
	r = s.write(svcCommand(r, "inspect", "issues", "2"), "checked")
	if r.Fields["matched"] != "3" || slices.Contains(r.NextActions, "sign") {
		t.Fatal(r)
	}
	r = s.write(svcCommand(r, "resolve", "correction", "更正"), "corrected")
	part := serviceAction(r, "sign")
	part.Quantity = 5
	s.write(part, "closed")
}

func TestServiceRecipesMetrics(t *testing.T) {
	s := serviceRun{t: t}
	r := s.write(Command{Resource: "media-stream-quality", Action: "create", Quantity: 10}, "pending")
	if s.apply(svcCommand(r, "inspect", "p50", "20", "p95", "10", "p99", "30")).Status != 400 {
		t.Fatal("invalid quantiles")
	}
	create := Command{Resource: "web3-block-index", Action: "create", Quantity: 5}
	a := s.write(create, "pending")
	b := s.write(create, "pending")
	a = s.write(svcCommand(a, "allocate", "first_block", "12"), "located")
	if s.apply(svcCommand(b, "allocate", "first_block", "16")).Code != "state_conflict" {
		t.Fatal("overlapping index range")
	}
	s.write(svcCommand(b, "allocate", "first_block", "17"), "located")
	part := serviceAction(a, "inspect")
	part.Quantity = 3
	a = s.write(part, "located")
	if a.Fields["cursor"] != "14" || a.Fields["last_block"] != "16" {
		t.Fatal(a)
	}
}
func TestServiceRecipesReleaseUnusedSchedule(t *testing.T) {
	for _, id := range []string{"internet-ad-inventory", "media-ad-breaks"} {
		t.Run(id, func(t *testing.T) {
			s := serviceRun{t: t}
			create := Command{Resource: id, Action: "create", Quantity: 10}
			allocate := func() Record {
				r := s.write(create, "planned")
				return s.write(svcCommand(r, "allocate", "period", "日间"), "booked")
			}
			untouched := s.write(serviceAction(allocate(), "cancel"), "released")
			if untouched.Fields["released_qty"] != "10" || untouched.Fields["available"] != untouched.Fields["capacity"] {
				t.Fatal(untouched)
			}
			a, b := allocate(), allocate()
			part := serviceAction(a, "handover")
			part.Quantity = 4
			a = s.write(part, "booked")
			if a.Fields["available"] != "344" {
				t.Fatal("expected 6 and 10 outstanding", a)
			}
			release := serviceAction(a, "cancel")
			release.RequestID = "release"
			a = s.write(release, "released")
			if a.Fields["processed"] != "4" || a.Fields["remaining"] != "6" || a.Fields["released_qty"] != "6" || len(a.NextActions) != 0 {
				t.Fatal(a)
			}
			if result := s.apply(release); !result.Replayed || !reflect.DeepEqual(*result.Record, a) {
				t.Fatal("unstable release receipt")
			}
			if s.find(id, b.ID).Fields["available"] != "350" || s.find(id, a.ID).Fields["processed"] != "4" {
				t.Fatal("lost other reservation or prior delivery")
			}
			if s.apply(serviceAction(a, "cancel")).Status != 409 {
				t.Fatal("double release")
			}
			history := s.apply(Command{Resource: id, Action: "history"}).History
			if len(history) != 9 || history[7].Action != "handover" || history[7].Record.Fields["processed"] != "4" || history[8].Record.State != "released" {
				t.Fatal("lost delivery history")
			}
		})
	}
}
