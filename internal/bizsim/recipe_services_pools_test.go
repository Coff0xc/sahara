package bizsim

import (
	"slices"
	"testing"
)

func TestServicePoolAgriculture(t *testing.T) {
	s := serviceRun{t: t}
	plot := func(id string) Record {
		r := s.write(Command{Resource: id, Action: "create", Quantity: 10}, "planned")
		return s.write(svcCommand(r, "allocate", "plot", "东区"), "allocated")
	}
	crop := plot("agriculture-crop-plans")
	if s.apply(svcCommand(crop, "assign", "planted_ha", "11")).Status != 400 {
		t.Fatal("planted outside plot")
	}
	crop = s.write(svcCommand(crop, "assign", "planted_ha", "7"), "allocated")
	crop = s.write(svcCommand(crop, "inspect", "yield_kg", "4500"), "estimated")
	if crop.Fields["estimate_kg"] != "31500" || crop.Fields["fallow_ha"] != "3" {
		t.Fatal(crop)
	}
	estimate := s.write(svcCommand(plot("agriculture-harvest-estimate"), "inspect", "yield_kg", "5500"), "estimated")
	for _, ha := range []string{"5", "2"} {
		estimate = s.write(svcCommand(estimate, "reinspect", "sample_ha", ha, "sample_yield", "4500"), "estimated")
	}
	if estimate.Fields["estimate_kg"] != "53000" || estimate.Fields["forecast_delta"] != "-2000" {
		t.Fatal(estimate)
	}
	s.write(serviceAction(estimate, "sign"), "confirmed")
}

func TestServicePoolPlacements(t *testing.T) {
	s := serviceRun{t: t}
	batch := func(id string) Record {
		r := s.write(Command{Resource: id, Action: "create", Quantity: 8, Fields: map[string]string{"team": "设计"}}, "requested")
		return s.write(serviceAction(r, "inspect"), "verified")
	}
	fill := func(r Record, n int, state string) Record {
		c := serviceAction(r, "checkin")
		c.Quantity = n
		return s.write(c, state)
	}
	a := s.write(serviceAction(batch("hr"), "allocate"), "open")
	a = s.write(serviceAction(fill(a, 3, "open"), "checkout"), "closed")
	if a.Fields["vacancies_returned"] != "5" || a.Fields["processed"] != "3" {
		t.Fatal(a)
	}
	const id = "education-internship-placements"
	b := s.write(svcCommand(batch(id), "assign", "mentor", "甲组"), "verified")
	b = s.write(serviceAction(b, "allocate"), "open")
	b = fill(b, 3, "open")
	mentor := svcCommand(batch(id), "assign", "mentor", "甲组")
	if s.apply(mentor).Code != "capacity_exceeded" {
		t.Fatal("concurrent supervision")
	}
	fill(b, 5, "filled")
	s.write(mentor, "verified")
}

func TestServicePoolTransfers(t *testing.T) {
	s := serviceRun{t: t}
	bed := func(id, area string, qty int) Record {
		r := s.write(Command{Resource: id, Action: "create", Quantity: qty}, "requested")
		r = s.write(svcCommand(r, "allocate", "area", area), "reserved")
		return s.write(serviceAction(r, "checkin"), "occupied")
	}
	const dorm = "education-residence-capacity"
	a, b := bed(dorm, "东区", 15), bed(dorm, "西区", 20)
	transfer := svcCommand(a, "assign", "area", "西区")
	if s.apply(transfer).Code != "capacity_exceeded" {
		t.Fatal("overbooked residence")
	}
	clean := func(r Record, n int) Record {
		r = s.write(serviceAction(r, "checkout"), "dirty")
		c := serviceAction(r, "clean")
		c.Quantity = n
		return s.write(c, "dirty")
	}
	clean(b, 5)
	s.write(transfer, "occupied")
	beds := clean(bed("healthcare-bed-availability", "东区", 8), 5)
	if s.apply(svcCommand(beds, "exception", "blocked", "4")).Status != 400 {
		t.Fatal("isolated released beds")
	}
	beds = s.write(svcCommand(beds, "exception", "blocked", "2"), "isolated")
	if s.apply(svcCommand(beds, "resolve", "restored", "1")).Status != 400 {
		t.Fatal("ignored isolated bed")
	}
	beds = s.write(svcCommand(beds, "resolve", "restored", "2"), "dirty")
	if beds.Fields["processed"] != "5" {
		t.Fatal("lost previous cleaning")
	}
	route := func(id string) Record {
		r := s.write(Command{Resource: id, Action: "create", Quantity: 8}, "planned")
		return s.write(svcCommand(r, "assign", "route", "东线"), "assigned")
	}
	bus := s.write(svcCommand(route("hospitality-shuttle-routes"), "handover", "route", "西线"), "assigned")
	bus = s.write(serviceAction(bus, "depart"), "sent")
	if bus.Fields["previous_route"] != "东线" || slices.Contains(bus.NextActions, "handover") {
		t.Fatal(bus)
	}
	r := s.write(serviceAction(route("healthcare-referral-network"), "depart"), "sent")
	part := serviceAction(r, "sign")
	part.Quantity = 4
	r = s.write(part, "sent")
	r = s.write(svcCommand(r, "exception", "missing", "3"), "tracing")
	r = s.write(svcCommand(r, "followup", "receipts", "2"), "tracing")
	if s.apply(svcCommand(r, "resolve", "receipts", "2")).Status != 400 {
		t.Fatal("duplicated receipt")
	}
	r = s.write(svcCommand(r, "resolve", "receipts", "1"), "sent")
	part = serviceAction(r, "sign")
	part.Quantity = 4
	s.write(part, "received")
}

func TestServicePoolExclusiveUse(t *testing.T) {
	s := serviceRun{t: t}
	batch := func(id, key, value, state string) Record {
		r := s.write(Command{Resource: id, Action: "create", Quantity: 8}, "planned")
		return s.write(svcCommand(r, "allocate", key, value), state)
	}
	line := func() Record { return batch("mes", "line", "L02", "scheduled") }
	a, b := line(), line()
	a = s.write(serviceAction(a, "depart"), "running")
	if s.apply(serviceAction(b, "depart")).Status != 409 {
		t.Fatal("two running batches")
	}
	part := serviceAction(a, "handover")
	part.Quantity = 8
	s.write(part, "finished")
	s.write(serviceAction(b, "depart"), "running")
	equip := func(group string) Record { return batch("healthcare-equipment-cycles", "pool", group, "allocated") }
	x, y, z := equip("甲组"), equip("甲组"), equip("乙组")
	x = s.write(serviceAction(x, "exception"), "paused")
	use := serviceAction(y, "checkout")
	use.Quantity = 8
	if s.apply(use).Status != 409 {
		t.Fatal("used paused group")
	}
	other := serviceAction(z, "checkout")
	other.Quantity = 8
	s.write(other, "recorded")
	s.write(serviceAction(x, "resolve"), "allocated")
	s.write(use, "recorded")
}
