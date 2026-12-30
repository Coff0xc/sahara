package bizsim

import (
	"reflect"
	"slices"
	"testing"
)

func TestSupportDispatchAndFollowup(t *testing.T) {
	s := serviceRun{t: t}
	create := Command{Resource: civicDesk, Action: "create", Quantity: 1}
	normal := s.write(create, "queued")
	urgent := create
	urgent.Fields = map[string]string{"priority": "urgent"}
	a := s.write(urgent, "queued")
	if a.Fields["queue_position"] != "1" || s.find(civicDesk, normal.ID).Fields["queue_position"] != "2" {
		t.Fatal("priority queue")
	}
	if s.apply(serviceAction(a, "resolve")).Code != "state_conflict" {
		t.Fatal("skipped dispatch")
	}
	a = s.write(serviceAction(a, "assign"), "assigned")
	first := a.Fields["agent"]
	b := s.write(serviceAction(normal, "assign"), "assigned")
	c := s.write(create, "queued")
	c = s.write(serviceAction(c, "assign"), "assigned")
	if first == "" || first == b.Fields["agent"] || first == c.Fields["agent"] || b.Fields["agent"] == c.Fields["agent"] {
		t.Fatal("double assignment")
	}
	d := s.write(create, "queued")
	if d.Fields["free_agents"] != "0" || len(d.NextActions) != 0 || s.apply(serviceAction(d, "assign")).Status != 409 {
		t.Fatal("full desk")
	}
	a = s.write(serviceAction(a, "escalate"), "escalated")
	if a.Fields["team"] != "specialist" || slices.Contains(s.find(civicDesk, b.ID).NextActions, "escalate") || s.apply(serviceAction(b, "escalate")).Status != 409 {
		t.Fatal("specialist capacity")
	}
	d = s.write(serviceAction(d, "assign"), "assigned")
	if d.Fields["agent"] != first {
		t.Fatal("escalation did not release intake seat")
	}
	a = s.write(serviceAction(a, "resolve"), "resolved")
	s.write(serviceAction(b, "escalate"), "escalated")
	a = s.write(serviceAction(a, "reopen"), "queued")
	if a.Fields["agent"] != "" || a.Fields["priority"] != "urgent" || a.Fields["queue_position"] != "1" {
		t.Fatal(a)
	}
	a = s.write(serviceAction(a, "assign"), "assigned")
	a = s.write(serviceAction(a, "resolve"), "resolved")
	if s.apply(serviceAction(a, "reopen")).Status != 409 {
		t.Fatal("second reopening")
	}
	a = s.write(serviceAction(a, "followup"), "closed")
	if len(a.NextActions) != 0 || s.apply(serviceAction(a, "assign")).Status != 409 {
		t.Fatal("closed case")
	}
	if len(s.list(hotelDesk)) != 0 {
		t.Fatal("cross-desk leakage")
	}
	create.Resource = hotelDesk
	ticket := s.write(create, "queued")
	if ticket.Fields["free_agents"] != "3" {
		t.Fatal("shared intake seats across desks")
	}
}

func TestSupportInputValidation(t *testing.T) {
	s := serviceRun{t: t}
	for _, fields := range []map[string]string{{"priority": "free_text"}, {"agent": "SIM-A2"}, {"priority": "urgent", "team": "intake"}} {
		if s.apply(Command{Resource: hotelDesk, Action: "create", Quantity: 1, Fields: fields}).Status != 400 {
			t.Fatal(fields)
		}
	}
	if s.apply(Command{Resource: civicDesk, Action: "create", Quantity: 2}).Code != "invalid_quantity" {
		t.Fatal("bulk ticket")
	}
	r := s.write(Command{Resource: hotelDesk, Action: "create", Quantity: 1}, "queued")
	invalid := serviceAction(r, "assign")
	invalid.Fields = map[string]string{"agent": "SIM-A1"}
	if s.apply(invalid).Status != 400 || !reflect.DeepEqual(r, s.find(hotelDesk, r.ID)) {
		t.Fatal("client selected an agent")
	}
}

func TestSupportServiceClock(t *testing.T) {
	s := serviceRun{t: t, scene: serviceScene()}
	create := Command{Resource: civicDesk, Action: "create", Quantity: 1, Fields: map[string]string{"priority": "urgent"}}
	a := s.write(create, "queued")
	a = s.write(serviceAction(a, "assign"), "assigned")
	s.tick = 2
	b := s.write(create, "queued")
	if b.Fields["free_agents"] != "0" || s.find(civicDesk, a.ID).Fields["sla"] != "on_time" {
		t.Fatal("slowdown or deadline")
	}
	s.tick = 3
	if s.find(civicDesk, a.ID).Fields["sla"] != "overdue" {
		t.Fatal("expected overdue")
	}
	s.tick = 4
	b = s.write(serviceAction(b, "assign"), "assigned")
	b = s.write(serviceAction(b, "resolve"), "resolved")
	s.tick = 14
	if s.find(civicDesk, b.ID).Fields["sla"] != "on_time" {
		t.Fatal("resolved SLA drift")
	}
	s.scene.Version++
	s.tick = 0
	if s.find(civicDesk, a.ID).Fields["sla"] != "paused" || s.find(civicDesk, b.ID).Fields["sla"] != "on_time" {
		t.Fatal("compared unrelated clocks")
	}
	a = s.write(serviceAction(a, "resolve"), "resolved")
	s.scene.Version--
	if s.find(civicDesk, a.ID).Fields["sla"] != "paused" {
		t.Fatal("cross-scene resolution")
	}
}

func TestSupportAndHospitalitySceneLimits(t *testing.T) {
	s := serviceRun{t: t, scene: serviceScene(), tick: 250000000}
	s.scene.Version = 2147483647
	s.scene.TickSeconds = 10
	s.scene.StartUnix = 1577836800
	for _, resource := range []string{civicDesk, hotelDesk, roomInventory} {
		current := s.list(resource)
		if len(current) == 0 || len(current) > 16 || !reflect.DeepEqual(current, s.list(resource)) {
			t.Fatal("unstable arrivals")
		}
		r := s.write(serviceAction(current[0], "assign"), "assigned")
		if resource == roomInventory {
			r = s.write(serviceAction(r, "checkin"), "occupied")
			s.scene = Scene{}
			if s.find(resource, r.ID).Fields["stay_status"] != "paused" {
				t.Fatal("disabled scene")
			}
			r = s.write(serviceAction(r, "checkout"), "dirty")
			s.write(serviceAction(r, "clean"), "ready")
		} else {
			r = s.write(serviceAction(r, "escalate"), "escalated")
			r = s.write(serviceAction(r, "resolve"), "resolved")
			s.write(serviceAction(r, "followup"), "closed")
		}
	}
}
