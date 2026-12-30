package bizsim

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"
)

// Drive the public workspace interface so projections, replay protection,
// journal validation and resource aliases participate in every transition.
type serviceRun struct {
	t     *testing.T
	w     Workspace
	scene Scene
	tick  int64
	seq   int
}

func (s *serviceRun) apply(c Command) Result {
	s.t.Helper()
	if c.RequestID == "" && c.Action != "list" && c.Action != "history" {
		s.seq++
		c.RequestID = fmt.Sprintf("service-%d", s.seq)
	}
	at := time.Unix(s.scene.StartUnix+s.tick*int64(s.scene.TickSeconds), 0)
	result := s.w.Apply(s.scene, at, c)
	if !s.w.Valid() {
		s.t.Fatalf("invalid journal after %s", c.Action)
	}
	return result
}

func (s *serviceRun) write(c Command, state string) Record {
	s.t.Helper()
	result := s.apply(c)
	if result.Status != 200 || result.Record == nil || result.Record.State != state || !result.Simulated {
		s.t.Fatalf("%s: want %s, got %+v", c.Action, state, result)
	}
	return *result.Record
}

func (s *serviceRun) list(resource string) []Record {
	s.t.Helper()
	r := s.apply(Command{Resource: resource, Action: "list"})
	if r.Status != 200 {
		s.t.Fatalf("list: %s", r.Code)
	}
	return r.Records
}

func (s *serviceRun) find(resource, id string) Record {
	s.t.Helper()
	for _, r := range s.list(resource) {
		if r.ID == id {
			return r
		}
	}
	s.t.Fatalf("missing %s on %s", id, resource)
	return Record{}
}

func serviceAction(r Record, action string) Command {
	return Command{Resource: r.Resource, Action: action, ID: r.ID, Revision: r.Revision}
}

func serviceScene() Scene {
	s := Scene{Version: 7, Seed: 17, StartUnix: 1800000000, TickSeconds: 30,
		Events: []SceneEvent{
			{Group: "hospitality", Kind: "surge", Tick: 1, Duration: 1, Percent: 60},
			{Group: "support", Kind: "slowdown", Tick: 2, Duration: 2, Percent: 60},
			{Group: "hospitality", Kind: "slowdown", Tick: 4, Duration: 2, Percent: 60},
		}}
	for _, group := range []string{"manufacturing", "logistics", "hospitality", "support", "commerce", "operations"} {
		s.Industries = append(s.Industries, Industry{Group: group, Demand: 40, Capacity: 60})
	}
	return s
}

func TestHospitalitySharedTurnover(t *testing.T) {
	s := serviceRun{t: t}
	book := Command{Resource: "hospitality-booking-summary", Action: "create", Quantity: 2, Fields: map[string]string{"room_type": "suite"}}
	a := s.write(book, "reserved")
	b := s.write(book, "reserved")
	if b.Fields["available"] != "0" || s.apply(book).Code != "capacity_exceeded" {
		t.Fatal("overbooking")
	}
	assign := serviceAction(a, "assign")
	assign.RequestID = "assign-a"
	a = s.write(assign, "assigned")
	assign.Resource = "hospitality-checkin-counts"
	if replay := s.apply(assign); !replay.Replayed || !reflect.DeepEqual(a, *replay.Record) {
		t.Fatal("alias replay")
	}
	b = s.write(serviceAction(b, "assign"), "assigned")
	if a.Fields["room"] == "" || a.Fields["room"] == b.Fields["room"] {
		t.Fatal("room assignment")
	}
	a = s.write(serviceAction(a, "checkin"), "occupied")
	a = s.write(serviceAction(a, "extend"), "occupied")
	listed := s.find("hospitality-occupancy-trends", a.ID)
	if listed.Fields["occupied"] != "1" || listed.Fields["assigned"] != "1" || listed.Fields["quote_cny"] != "2760" || listed.Fields["due_tick"] != "432" {
		t.Fatal(listed)
	}
	a = s.write(serviceAction(a, "checkout"), "dirty")
	if s.apply(book).Code != "capacity_exceeded" || s.find("hospitality-housekeeping", b.ID).Fields["dirty"] != "1" {
		t.Fatal("dirty room was released")
	}
	clean := serviceAction(a, "clean")
	clean.Resource = "hospitality-housekeeping"
	s.write(clean, "ready")
	c := s.write(book, "reserved")
	c = s.write(serviceAction(c, "assign"), "assigned")
	if c.Fields["room"] != a.Fields["room"] {
		t.Fatal("room not reusable")
	}
	s.write(serviceAction(c, "cancel"), "cancelled")
	if s.find(roomInventory, b.ID).Fields["available"] != "1" {
		t.Fatal("cancel did not release")
	}
	history := s.apply(Command{Resource: "hospitality-housekeeping", Action: "history"}).History
	if len(history) != 11 || history[0].Record.Fields["available"] != "1" {
		t.Fatal("history changed")
	}
}

func TestHospitalityConstraints(t *testing.T) {
	s := serviceRun{t: t}
	for _, c := range []Command{
		{Resource: roomInventory, Action: "create", Quantity: 8},
		{Resource: roomInventory, Action: "create", Quantity: 1, Fields: map[string]string{"room_type": "other"}},
		{Resource: roomInventory, Action: "create", Quantity: 1, Fields: map[string]string{"room": "SIM-1"}},
	} {
		if s.apply(c).Status != 400 {
			t.Fatal(c)
		}
	}
	a := s.write(Command{Resource: roomInventory, Action: "create", Quantity: 7}, "reserved")
	if s.apply(serviceAction(a, "checkin")).Code != "state_conflict" {
		t.Fatal("skipped assignment")
	}
	old := serviceAction(a, "assign")
	a = s.write(old, "assigned")
	if s.apply(old).Code != "revision_conflict" {
		t.Fatal("stale update")
	}
	a = s.write(serviceAction(a, "checkin"), "occupied")
	for range 7 {
		a = s.write(serviceAction(a, "extend"), "occupied")
	}
	if a.Quantity != 14 || slices.Contains(a.NextActions, "extend") || s.apply(serviceAction(a, "extend")).Status != 409 {
		t.Fatal("extension limit")
	}
}

func TestHospitalityArrivalContinuity(t *testing.T) {
	s := serviceRun{t: t, scene: serviceScene()}
	initial := s.list(roomInventory)
	s.tick = 1
	rows := s.list(roomInventory)
	if len(initial) != 1 || len(rows) != 3 || rows[1].Fields["arrival_event"] != "surge" || initial[0].Fields["waiting"] != "1" || rows[0].Fields["waiting"] != "3" {
		t.Fatal(rows)
	}
	// Only the live count changed. The original arrival still has the
	// same identity, quote, event and revision one tick later.
	initial[0].Fields["waiting"] = "3"
	if !reflect.DeepEqual(initial[0], rows[0]) {
		t.Fatal(rows)
	}
	stay := s.write(serviceAction(rows[1], "assign"), "assigned")
	stay = s.write(serviceAction(stay, "checkin"), "occupied")
	blob, err := json.Marshal(s.w)
	var restored Workspace
	if err != nil || json.Unmarshal(blob, &restored) != nil || !restored.Valid() {
		t.Fatal("journal restore")
	}
	s.w = restored
	s.tick = 5
	if s.find(roomInventory, stay.ID).Fields["room"] != stay.Fields["room"] {
		t.Fatal("lost assigned seed")
	}
	for _, r := range s.list(roomInventory) {
		if r.ID == initial[0].ID {
			t.Fatal("expired untouched arrival retained")
		}
	}
	s.tick = 1 + int64(stay.Quantity)*144
	if s.find(roomInventory, stay.ID).Fields["stay_status"] != "checkout_due" {
		t.Fatal("stay clock")
	}
	s.tick = 0
	if s.find(roomInventory, stay.ID).Fields["stay_status"] != "checkout_due" {
		t.Fatal("clock rollback")
	}
}
