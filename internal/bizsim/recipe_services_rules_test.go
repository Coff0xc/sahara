package bizsim

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestServiceStockHoldRestart(t *testing.T) {
	s := serviceRun{t: t}
	request := Command{Resource: "retail-stock-movement", Action: "create", Quantity: 40, Fields: map[string]string{"sku": "B-14", "zone": "常规区"}}
	a := s.write(request, "requested")
	b := s.write(request, "requested")
	a = s.write(serviceAction(a, "allocate"), "held")
	if s.apply(serviceAction(b, "allocate")).Code != "capacity_exceeded" {
		t.Fatal("same SKU/zone overbooking")
	}
	request.Fields["zone"] = "周转区"
	other := s.write(request, "requested")
	s.write(serviceAction(other, "allocate"), "held")
	part := serviceAction(a, "ship")
	part.Quantity = 20
	a = s.write(part, "held")
	s.write(serviceAction(b, "allocate"), "held")
	if s.apply(svcCommand(a, "exception", "short", "21")).Status != 400 {
		t.Fatal("shortage exceeded remainder")
	}
	a = s.write(svcCommand(a, "exception", "short", "3"), "discrepancy")
	if a.Fields["usable"] != "17" || slices.Contains(a.NextActions, "ship") {
		t.Fatal(a)
	}
	raw, err := json.Marshal(s.w)
	var reopened Workspace
	if err != nil || json.Unmarshal(raw, &reopened) != nil || !reopened.Valid() {
		t.Fatal("invalid journal")
	}
	s.w = reopened
	a = s.find(a.Resource, a.ID)
	if s.apply(svcCommand(a, "resolve", "recount", "17")).Status != 400 {
		t.Fatal("accepted shortage")
	}
	a = s.write(svcCommand(a, "resolve", "recount", "20"), "held")
	part = serviceAction(a, "ship")
	part.Quantity = 20
	part.RequestID = "resume"
	a = s.write(part, "shipped")
	if r := s.apply(part); !r.Replayed || r.Record.Fields["processed"] != "40" || r.Record.Fields["remaining"] != "0" {
		t.Fatal(r)
	}
	s.write(serviceAction(a, "sign"), "received")
}

func TestServiceSlotExchange(t *testing.T) {
	s := serviceRun{t: t}
	create := Command{Resource: "gov-civic-appointments", Action: "create", Quantity: 8}
	book := func(slot string) Record {
		r := s.write(create, "requested")
		return s.write(svcCommand(r, "allocate", "slot", slot), "booked")
	}
	a, b := book("第一场"), book("第二场")
	move := svcCommand(a, "assign", "slot", "第二场")
	if s.apply(move).Code != "capacity_exceeded" || s.find(a.Resource, a.ID).Fields["slot"] != "第一场" {
		t.Fatal("non-atomic change")
	}
	b = s.write(serviceAction(b, "exception"), "missed")
	if s.apply(serviceAction(b, "checkout")).Status != 409 {
		t.Fatal("missed booking completed")
	}
	a = s.write(move, "booked")
	if a.Fields["former_slot"] != "第一场" || slices.Contains(a.NextActions, "assign") {
		t.Fatal("one change only")
	}
	b = s.write(serviceAction(b, "reopen"), "requested")
	s.write(svcCommand(b, "allocate", "slot", "第一场"), "booked")
	create.Resource, create.Quantity = "hospitality-restaurant-seating", 1
	for range 3 {
		book("第一场")
	}
	r := s.write(create, "requested")
	if s.apply(svcCommand(r, "allocate", "slot", "第一场")).Code != "capacity_exceeded" {
		t.Fatal("separate parties shared a table")
	}
}

func TestServiceReinspection(t *testing.T) {
	s := serviceRun{t: t}
	start := func(id string) Record {
		a := s.write(Command{Resource: id, Action: "create", Quantity: 6}, "pending")
		return s.write(svcCommand(a, "inspect", "issues", "3"), "checked")
	}
	a := start("payments-reconciliation")
	a = s.write(svcCommand(a, "followup", "received", "1"), "collecting")
	if s.apply(serviceAction(a, "resolve")).Status != 409 || s.apply(svcCommand(a, "followup", "received", "3")).Status != 400 {
		t.Fatal("incomplete receipts")
	}
	a = s.write(svcCommand(a, "followup", "received", "2"), "collecting")
	a = s.write(serviceAction(a, "resolve"), "corrected")
	if a.Fields["issues"] != "3" || a.Fields["processed"] != "0" || a.Fields["remaining"] != "6" {
		t.Fatal("consumed archive quantity")
	}
	b, c := start("construction-quality-checklist"), start("construction-quality-checklist")
	b = s.write(svcCommand(b, "assign", "crew", "甲组"), "revisit")
	if s.apply(svcCommand(c, "assign", "crew", "甲组")).Code != "capacity_exceeded" {
		t.Fatal("crew overlap")
	}
	b = s.write(svcCommand(b, "reinspect", "passed", "3"), "revisit")
	s.write(serviceAction(b, "resolve"), "corrected")
	s.write(svcCommand(c, "assign", "crew", "甲组"), "revisit")
	r := start("research-publication-review")
	r = s.write(serviceAction(r, "rework"), "revision")
	r = s.write(svcCommand(r, "reinspect", "outstanding", "1"), "verified")
	if slices.Contains(r.NextActions, "resolve") {
		t.Fatal("revision still outstanding")
	}
	r = s.write(serviceAction(r, "rework"), "revision")
	if s.apply(svcCommand(r, "reinspect", "outstanding", "2")).Status != 400 {
		t.Fatal("grew original subset")
	}
	r = s.write(svcCommand(r, "reinspect", "outstanding", "0"), "verified")
	s.write(serviceAction(r, "resolve"), "corrected")
}

func TestServiceSettlementPortions(t *testing.T) {
	s := serviceRun{t: t}
	r := s.write(Command{Resource: "payments-settlement", Action: "create", Quantity: 10}, "pending")
	r = s.write(svcCommand(r, "inspect", "left_total", "10", "right_total", "16"), "checked")
	r = s.write(svcCommand(r, "rework", "portion", "-2"), "checked")
	if r.Fields["delta"] != "-4" || r.Fields["adjusted"] != "14" {
		t.Fatal(r)
	}
	for _, amount := range []string{"0", "1", "-5"} {
		if s.apply(svcCommand(r, "rework", "portion", amount)).Code != "invalid_fields" {
			t.Fatal(amount)
		}
	}
	r = s.write(svcCommand(r, "rework", "portion", "-4"), "checked")
	if r.Fields["delta"] != "0" || r.Fields["adjusted"] != "10" || r.Fields["right_total"] != "16" {
		t.Fatal(r)
	}
	s.write(serviceAction(r, "sign"), "closed")
}

func TestServiceMeasurementCompatibility(t *testing.T) {
	s := serviceRun{t: t}
	r := s.write(Command{Resource: "media-stream-quality", Action: "create", Quantity: 8}, "pending")
	r = s.write(svcCommand(r, "inspect", "p50", "100", "p95", "3100", "p99", "4100"), "measured")
	if slices.Contains(r.NextActions, "sign") {
		t.Fatal("breach bypassed review")
	}
	// Historical samples retain their archived action contract, even if
	// they would need a repeat measurement under the current rules.
	old := r.clone()
	old.FlowVersion = 0
	delete(old.Fields, "initial_p95")
	delete(old.Fields, "target_ms")
	view := recipeView(Context{Resource: r.Resource, Records: []Record{old}})
	if !slices.Equal(view[0].NextActions, []string{"sign"}) {
		t.Fatal(view)
	}
	r = s.write(svcCommand(r, "exception", "stalls", "4"), "investigating")
	if s.apply(svcCommand(r, "reinspect", "p50", "5", "p95", "3", "p99", "10")).Status != 400 {
		t.Fatal("bad repeat percentiles")
	}
	r = s.write(svcCommand(r, "reinspect", "p50", "5", "p95", "8", "p99", "10"), "measured")
	if r.Fields["initial_p95"] != "3100" || r.Fields["spread"] != "5" {
		t.Fatal(r)
	}
	s.write(serviceAction(r, "sign"), "reported")
}

func TestServiceRoomAndDeskReassignment(t *testing.T) {
	s := serviceRun{t: t}
	a := s.write(Command{Resource: roomInventory, Action: "create", Quantity: 2}, "reserved")
	a = s.write(serviceAction(a, "assign"), "assigned")
	room := a.Fields["room"]
	a = s.write(serviceAction(a, "rework"), "assigned")
	if a.Fields["room"] == room || a.Fields["previous_room"] != room || slices.Contains(a.NextActions, "rework") {
		t.Fatal(a)
	}
	b := s.write(Command{Resource: roomInventory, Action: "create", Quantity: 1}, "reserved")
	b = s.write(serviceAction(b, "assign"), "assigned")
	if b.Fields["room"] != room {
		t.Fatal("old room held")
	}
	assign := func(id string) Record {
		r := s.write(Command{Resource: id, Action: "create", Quantity: 1}, "queued")
		return s.write(serviceAction(r, "assign"), "assigned")
	}
	c := assign(civicDesk)
	moved := s.write(serviceAction(c, "handover"), "assigned")
	if c.Fields["agent"] == moved.Fields["agent"] || moved.Fields["due_tick"] != c.Fields["due_tick"] || slices.Contains(moved.NextActions, "handover") {
		t.Fatal(moved)
	}
	d, e := assign(hotelDesk), assign(hotelDesk)
	d = s.write(serviceAction(d, "depart"), "onsite")
	if d.Fields["free_agents"] != "2" || s.apply(serviceAction(e, "depart")).Status != 409 {
		t.Fatal("onsite capacity")
	}
	s.write(serviceAction(d, "resolve"), "resolved")
	s.write(serviceAction(e, "depart"), "onsite")
}

func TestServiceIndependentCorrections(t *testing.T) {
	s := serviceRun{t: t}
	start := func(id string) Record {
		a := s.write(Command{Resource: id, Action: "create", Quantity: 6}, "pending")
		return s.write(svcCommand(a, "inspect", "issues", "3"), "checked")
	}
	retail := s.write(serviceAction(start("retail-sales-summary"), "escalate"), "recount")
	retail = s.write(svcCommand(retail, "reinspect", "duplicate", "1", "omitted", "2"), "recount")
	if retail.Fields["corrected_total"] != "7" || s.apply(svcCommand(retail, "resolve", "counter", "5", "pickup", "1")).Code != "invalid_fields" {
		t.Fatal(retail)
	}
	s.write(svcCommand(retail, "resolve", "counter", "5", "pickup", "2"), "corrected")
	ledger := s.write(serviceAction(start("finance-reconciliation"), "escalate"), "matching")
	if s.apply(svcCommand(ledger, "reinspect", "ledger_rows", "2", "statement_rows", "1")).Status != 400 {
		t.Fatal("unequal row counts")
	}
	ledger = s.write(svcCommand(ledger, "reinspect", "ledger_rows", "2", "statement_rows", "2"), "matching")
	if slices.Contains(ledger.NextActions, "resolve") {
		t.Fatal("one row left")
	}
	ledger = s.write(svcCommand(ledger, "reinspect", "ledger_rows", "1", "statement_rows", "1"), "matching")
	s.write(serviceAction(ledger, "resolve"), "corrected")
	school := s.write(svcCommand(start("education-assignment-summary"), "followup", "received", "2"), "collecting")
	school = s.write(svcCommand(school, "rework", "returned", "1"), "collecting")
	if school.Fields["missing"] != "2" {
		t.Fatal(school)
	}
	msg := s.write(svcCommand(start("internet-notification-batch"), "followup", "received", "1"), "collecting")
	msg = s.write(svcCommand(msg, "reopen", "retried", "2"), "retrying")
	if s.apply(svcCommand(msg, "reinspect", "confirmed", "3")).Status != 400 {
		t.Fatal("too many confirmations")
	}
	msg = s.write(svcCommand(msg, "reinspect", "confirmed", "2"), "collecting")
	s.write(serviceAction(msg, "resolve"), "corrected")
}

func TestServiceStorageBoundaries(t *testing.T) {
	s := serviceRun{t: t}
	stock := func(id string) Record {
		a := s.write(Command{Resource: id, Action: "create", Quantity: 40}, "pending")
		return s.write(svcCommand(a, "stock", "bin", "一仓"), "stored")
	}
	grain := stock("agriculture-grain-storage")
	grain = s.write(svcCommand(grain, "allocate", "earmark", "24"), "stored")
	ship := serviceAction(grain, "ship")
	ship.Quantity = 17
	if s.apply(ship).Status != 400 {
		t.Fatal("withdrew reserved grain")
	}
	ship.Quantity = 16
	grain = s.write(ship, "stored")
	if !slices.Equal(grain.NextActions, []string{"resolve"}) {
		t.Fatal(grain)
	}
	grain = s.write(svcCommand(grain, "resolve", "unhold", "24"), "stored")
	grain = s.write(svcCommand(grain, "handover", "bin", "二仓"), "stored")
	if grain.Fields["free_tons"] != "24" || grain.Fields["processed"] != "16" {
		t.Fatal(grain)
	}
	seed := stock("agriculture-seed-inventory")
	seed = s.write(svcCommand(seed, "exception", "weighed", "780"), "counting")
	if seed.Fields["kg_delta"] != "20" || s.apply(svcCommand(seed, "resolve", "kg_change", "-20")).Status != 400 {
		t.Fatal(seed)
	}
	s.write(svcCommand(seed, "resolve", "kg_change", "20"), "stored")
	for _, id := range []string{"gov-records-archive", "internet-search-index"} {
		a := s.write(Command{Resource: id, Action: "create", Quantity: 4}, "received")
		a = s.write(svcCommand(a, "inspect", "series", "甲"), "indexed")
		part := serviceAction(a, "stock")
		part.Quantity = 2
		a = s.write(part, "indexed")
		if slices.Contains(a.NextActions, "rework") {
			t.Fatal("reclassified a filed prefix")
		}
		if id == "gov-records-archive" {
			a = s.write(svcCommand(a, "exception", "incomplete", "1"), "incomplete")
			if s.apply(svcCommand(a, "resolve", "restored", "2")).Status != 400 {
				t.Fatal("excess supplement")
			}
			a = s.write(svcCommand(a, "resolve", "restored", "1"), "indexed")
		} else {
			a = s.write(serviceAction(a, "exception"), "gap")
			if s.apply(svcCommand(a, "reopen", "resume_at", "2")).Status != 400 {
				t.Fatal("re-indexed document")
			}
			a = s.write(svcCommand(a, "reopen", "resume_at", "3"), "indexed")
		}
		part = serviceAction(a, "stock")
		part.Quantity = 2
		s.write(part, "archived")
	}
}

func TestServiceCouponAndMembership(t *testing.T) {
	s := serviceRun{t: t, scene: serviceScene()}
	create := func(id string) Record {
		r := s.write(Command{Resource: id, Action: "create", Quantity: 10, Fields: map[string]string{"round": "首批"}}, "planned")
		return s.write(serviceAction(r, "allocate"), "issued")
	}
	claim := func(r Record, qty int, state string) Record {
		c := serviceAction(r, "sign")
		c.Quantity = qty
		return s.write(c, state)
	}
	coupon := claim(create("retail-coupon-campaign"), 6, "issued")
	if s.apply(svcCommand(coupon, "inspect", "redeem", "7")).Status != 400 {
		t.Fatal("redeemed unissued coupons")
	}
	coupon = s.write(svcCommand(coupon, "inspect", "redeem", "5"), "issued")
	if s.apply(svcCommand(coupon, "resolve", "void_qty", "6")).Status != 400 {
		t.Fatal("excess reversal")
	}
	coupon = s.write(svcCommand(coupon, "resolve", "void_qty", "2"), "issued")
	coupon = s.write(serviceAction(coupon, "checkout"), "expired")
	if coupon.Fields["withdrawn"] != "4" || coupon.Fields["forfeited"] != "3" || coupon.Fields["net_used"] != "3" {
		t.Fatal(coupon)
	}
	credit := claim(create("retail-loyalty-program"), 10, "claimed")
	credit = s.write(svcCommand(credit, "inspect", "exchange", "8"), "claimed")
	credit = s.write(svcCommand(credit, "resolve", "refund_qty", "3"), "claimed")
	if credit.Fields["spendable"] != "5" || credit.Fields["net_used"] != "5" {
		t.Fatal(credit)
	}
	s.tick = SceneCycle
	if !slices.Equal(s.find(credit.Resource, credit.ID).NextActions, []string{"checkout"}) {
		t.Fatal("expired balance still active")
	}
	if s.apply(svcCommand(credit, "inspect", "exchange", "1")).Status != 409 {
		t.Fatal("redeemed after expiry")
	}
	credit = s.write(serviceAction(credit, "checkout"), "expired")
	if credit.Fields["forfeited"] != "5" {
		t.Fatal(credit)
	}
	a, b := create("web3-nft-collections"), create("web3-nft-collections")
	if a.Fields["serial_last"] != "10" || b.Fields["serial_first"] != "11" {
		t.Fatal("shared serial")
	}
}

func TestServiceMediaPlacement(t *testing.T) {
	s := serviceRun{t: t}
	allocate := func(id string, qty int) Record {
		a := s.write(Command{Resource: id, Action: "create", Quantity: qty}, "planned")
		return s.write(svcCommand(a, "allocate", "period", "日间"), "booked")
	}
	ad := allocate("internet-ad-inventory", 40)
	partial := serviceAction(ad, "handover")
	partial.Quantity = 10
	ad = s.write(partial, "booked")
	ad = s.write(svcCommand(ad, "assign", "period", "晚间"), "booked")
	if ad.Fields["prior_delivery"] != "10" || ad.Fields["remaining"] != "30" || slices.Contains(ad.NextActions, "assign") {
		t.Fatal(ad)
	}
	a := allocate("media-ad-breaks", 60)
	b := allocate("media-ad-breaks", 60)
	if b.Fields["start_second"] != "61" || s.apply(svcCommand(b, "assign", "start_second", "60")).Code != "capacity_exceeded" {
		t.Fatal("overlapping breaks")
	}
	b = s.write(svcCommand(b, "assign", "start_second", "91"), "booked")
	c := s.write(Command{Resource: b.Resource, Action: "create", Quantity: 40}, "planned")
	if s.apply(svcCommand(c, "allocate", "period", "日间")).Code != "capacity_exceeded" {
		t.Fatal("fragmented slot should not fit")
	}
	partial = serviceAction(a, "handover")
	partial.Quantity = 20
	a = s.write(partial, "booked")
	if slices.Contains(a.NextActions, "assign") {
		t.Fatal("moved partly played break")
	}
	s.write(serviceAction(a, "cancel"), "released")
	s.write(svcCommand(c, "allocate", "period", "日间"), "booked")
}

func TestServiceIntervalOrdering(t *testing.T) {
	s := serviceRun{t: t}
	allocate := func(start string) Record {
		r := s.write(Command{Resource: "web3-block-index", Action: "create", Quantity: 2}, "pending")
		r = s.write(svcCommand(r, "allocate", "first_block", start), "located")
		part := serviceAction(r, "inspect")
		part.Quantity = 2
		return s.write(part, "indexed")
	}
	a, b := allocate("9"), allocate("11")
	if s.apply(serviceAction(b, "sign")).Status != 409 {
		t.Fatal("committed before predecessor")
	}
	s.write(serviceAction(a, "sign"), "archived")
	s.write(serviceAction(b, "sign"), "archived")
}

func TestServiceIntervalRecovery(t *testing.T) {
	s := serviceRun{t: t}
	start := func(id string) Record {
		r := s.write(Command{Resource: id, Action: "create", Quantity: 4}, "pending")
		return s.write(svcCommand(r, "allocate", "first_block", "15"), "located")
	}
	head := start("web3-chain-head")
	next := s.write(Command{Resource: head.Resource, Action: "create", Quantity: 4}, "pending")
	if s.apply(svcCommand(next, "allocate", "first_block", "9")).Code != "state_conflict" {
		t.Fatal("accepted regressing head")
	}
	s.write(svcCommand(next, "allocate", "first_block", "19"), "located")
	part := serviceAction(start("web3-bridge-checkpoints"), "inspect")
	part.Quantity = 2
	batch := s.write(part, "located")
	batch = s.write(serviceAction(batch, "exception"), "interrupted")
	if batch.Fields["missing_block"] != "17" || s.apply(svcCommand(batch, "resolve", "resume_block", "18")).Status != 400 {
		t.Fatal("skipped checkpoint")
	}
	batch = s.write(svcCommand(batch, "resolve", "resume_block", "17"), "located")
	part = serviceAction(batch, "inspect")
	part.Quantity = 2
	if done := s.write(part, "indexed"); done.Fields["cursor"] != "18" {
		t.Fatal(done)
	}
}
