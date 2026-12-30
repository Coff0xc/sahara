package bizsim

import (
	"slices"
	"testing"
)

func TestFreightPartialReceiptThenReturn(t *testing.T) {
	for _, resource := range []string{"logistics-fleet-dispatch", "coldchain-handover"} {
		f := freightFixture{t: t}
		r := f.move(Record{Resource: resource}, "create", 16)
		r = f.move(r, "allocate", 0, "vehicle", "V1")
		r = f.move(r, "depart", 0)
		r = f.move(r, "handover", 0)
		r = f.move(r, "sign", 5)
		f.restore()
		if r.Fields["free_v1"] != "0" || r.Fields["signed"] != "5" || r.Fields["loaded"] != "11" || f.submit(r, "sign", 12).Status != 400 {
			t.Fatal("premature release or excess receipt")
		}
		reason := "temperature"
		if resource == "logistics-fleet-dispatch" {
			if f.submit(r, "exception", 0, "reason", "temperature").Status != 400 {
				t.Fatal("non-refrigerated load accepted a temperature hold")
			}
			reason = "damage"
		}
		r = f.move(r, "exception", 0, "reason", reason)
		if f.submit(r, "resolve", 0, "decision", "resume").Code != "return_required" {
			t.Fatal("damaged remainder resumed")
		}
		r = f.move(r, "resolve", 0, "decision", "return")
		if r.Fields["returned"] != "11" || r.Fields["loaded"] != "0" || r.Fields["signed"] != "5" || r.Fields["free_v1"] != "20" {
			t.Fatal("lost or double-counted cargo")
		}
	}
}

func TestFreightStockAndSlotContention(t *testing.T) {
	f := freightFixture{t: t}
	newPlan := func(sku string) Record {
		return f.move(Record{Resource: "supply-replenishment"}, "create", 7, "zone", "周转区", "sku", sku)
	}
	a, b, c := newPlan("B-14"), newPlan("B-14"), newPlan("A-12")
	a = f.move(a, "allocate", 0, "stock_count", "10")
	f.move(c, "allocate", 0, "stock_count", "10")
	if f.submit(b, "allocate", 0, "stock_count", "10").Code != "capacity_exceeded" {
		t.Fatal("same stock promised twice")
	}
	f.move(a, "stock", 4)
	f.restore()
	b = f.move(b, "allocate", 0, "stock_count", "10")
	if b.Fields["lock_qty"] != "3" || b.Fields["free_stock"] != "0" {
		t.Fatal("failed to release issued stock")
	}
	slot := Record{Resource: "ports-berths"}
	x := f.move(slot, "create", 4)
	y := f.move(slot, "create", 3)
	x = f.move(x, "assign", 0, "lane", "散货泊位", "start", "8")
	y = f.move(y, "assign", 0, "lane", "散货泊位", "start", "12")
	x = f.move(x, "checkin", 0)
	x = f.move(x, "exception", 0, "stop", "交接等待")
	if f.submit(y, "rework", 0, "lane", "散货泊位", "start", "11").Status != 409 {
		t.Fatal("interrupted berth reused")
	}
	f.restore()
	f.move(x, "cancel", 0)
	y = f.move(y, "rework", 0, "lane", "散货泊位", "start", "11")
	if y.Fields["prev_start"] != "12" || y.Fields["finish"] != "14" {
		t.Fatal("failed reschedule mutated original interval")
	}
}

func TestFreightRerouteAndShortage(t *testing.T) {
	f := freightFixture{t: t}
	r := f.move(Record{Resource: "rail-unload"}, "create", 80)
	r = f.move(r, "allocate", 0, "batch_limit", "20")
	r = f.move(r, "handover", 20)
	r = f.move(r, "exception", 0)
	f.restore()
	if f.submit(r, "handover", 1).Status != 409 || f.submit(r, "assign", 0, "replacement", "备用甲组", "batch_limit", "1").Status != 400 {
		t.Fatal("infeasible departure")
	}
	r = f.move(r, "assign", 0, "replacement", "备用甲组", "batch_limit", "15")
	if r.Fields["processed"] != "20" || r.Fields["left_trips"] != "4" {
		t.Fatal("lost previous transfer")
	}
	for range 4 {
		r = f.move(r, "handover", 15)
	}
	r = f.move(r, "sign", 0)
	if r.Fields["trips"] != "5" || r.Fields["processed"] != "80" {
		t.Fatal("wrong total")
	}
	d := f.move(Record{Resource: "maritime-delivery"}, "create", 8)
	d = f.move(d, "allocate", 0, "batch_limit", "8")
	d = f.move(d, "handover", 8)
	d = f.move(d, "exception", 0, "shortage", "5")
	d = f.move(d, "followup", 2)
	if f.submit(d, "followup", 4).Status != 400 || f.submit(d, "resolve", 0).Status != 409 {
		t.Fatal("overreceipt or unresolved shortage")
	}
	d = f.move(d, "escalate", 0, "claim", "3")
	if d.Fields["accepted"] != "5" || d.Fields["claim"] != "3" {
		t.Fatal("shortage not conserved")
	}
}

func TestFreightMeterAndReports(t *testing.T) {
	f := freightFixture{t: t}
	r := f.move(Record{Resource: "water-meters"}, "create", 80)
	r = f.move(r, "handover", 0, "old_open", "200", "old_close", "248", "new_open", "3", "new_close", "30")
	if r.Fields["observed"] != "75" || r.Fields["variance"] != "-5" {
		t.Fatal("replacement counters joined incorrectly")
	}
	r = f.move(r, "exception", 0)
	if f.submit(r, "reinspect", 0, "branch_a", "46", "branch_b", "30").Status != 400 {
		t.Fatal("submeters exceed total")
	}
	r = f.move(r, "reinspect", 0, "branch_a", "40", "branch_b", "30")
	f.restore()
	f.move(r, "sign", 0, "checked_gap", "5")
	g := f.move(Record{Resource: "grid-meter-gaps"}, "create", 12)
	g = f.move(g, "inspect", 0, "missing", "5")
	g = f.move(g, "rework", 0)
	g = f.move(g, "followup", 3)
	if f.submit(g, "reinspect", 0, "verified", "5").Status != 409 || f.submit(g, "followup", 3).Status != 400 {
		t.Fatal("missing reports counted twice")
	}
	f.restore()
	g = f.move(g, "followup", 2)
	if !slices.Equal(g.NextActions, []string{"reinspect"}) {
		t.Fatal("invalid options after full recovery")
	}
	g = f.move(g, "reinspect", 0, "verified", "5")
	if g.Fields["initial_pass"] != "7" || g.Fields["recovered"] != "5" {
		t.Fatal("lost initial coverage")
	}
}

func TestFreightBalancesAndExceptions(t *testing.T) {
	f := freightFixture{t: t}
	y := f.move(Record{Resource: "ports-yard"}, "create", 60)
	y = f.move(y, "inspect", 0, "part", "45")
	y = f.move(y, "allocate", 10)
	if y.Fields["free_qty"] != "5" || f.submit(y, "checkin", 11).Status != 400 {
		t.Fatal("overbooked yard")
	}
	y = f.move(y, "checkin", 9)
	if y.Fields["free_qty"] != "6" || y.Fields["measured_pct"] != "90" {
		t.Fatal("unused reservation retained")
	}
	f.move(y, "sign", 0, "confirmed", "6")
	w := f.move(Record{Resource: "water-balance"}, "create", 100)
	w = f.move(w, "inspect", 0, "part", "20")
	w = f.move(w, "exception", 0)
	w = f.move(w, "allocate", 11, "category", "冲洗用水")
	if f.submit(w, "allocate", 10, "category", "厂内自用").Status != 400 || f.submit(w, "resolve", 0).Status != 409 {
		t.Fatal("misattributed difference")
	}
	w = f.move(w, "allocate", 9, "category", "厂内自用")
	w = f.move(w, "resolve", 0)
	f.move(w, "sign", 0, "confirmed", "80")
	r := f.move(Record{Resource: "ports-dwell"}, "create", 120)
	r = f.move(r, "inspect", 0, "minutes", "201")
	r = f.move(r, "exception", 0, "delay", "排队积压")
	r = f.move(r, "reinspect", 0, "grace", "20", "per_hour", "30")
	if r.Fields["charge"] != "60" {
		t.Fatal("billable hours rounded incorrectly")
	}
	f.move(r, "sign", 0, "fee", "60")
}

func TestFreightRepackAndRecheck(t *testing.T) {
	f := freightFixture{t: t}
	m := f.move(Record{Resource: "logistics-manifest-review"}, "create", 25, "sku", "C-16", "zone", "周转区")
	m = f.move(m, "allocate", 0, "pack_size", "6")
	m = f.move(m, "rework", 0, "pack_size", "12")
	if m.Fields["containers"] != "3" || m.Fields["last_load"] != "1" || f.submit(m, "inspect", 0, "counted", "5").Status != 400 {
		t.Fatal("old container count survived repacking")
	}
	m = f.move(m, "inspect", 0, "counted", "3")
	f.move(m, "handover", 0, "line", "支线")
	r := f.move(Record{Resource: "supply-returns"}, "create", 8)
	r = f.move(r, "inspect", 0, "isolated", "3", "restock", "5")
	if f.submit(r, "reinspect", 0, "cleared", "4").Status != 400 {
		t.Fatal("released excess items")
	}
	r = f.move(r, "reinspect", 0, "cleared", "2")
	f.restore()
	r = f.move(r, "resolve", 0)
	if r.Fields["isolated"] != "1" || r.Fields["restock"] != "7" || f.submit(r, "handover", 0).Status != 400 {
		t.Fatal("lost isolation during review")
	}
	f.move(r, "handover", 0, "hold_route", "复检区")
}

func TestFreightRevisedTotals(t *testing.T) {
	f := freightFixture{t: t}
	w := f.move(Record{Resource: "ports-weighing"}, "create", 1000)
	w = f.move(w, "inspect", 0, "gross", "1250", "tare", "200")
	w = f.move(w, "reinspect", 0, "new_gross", "1200")
	if w.Fields["net"] != "1050" || w.Fields["corrected_net"] != "1000" || !slices.Equal(w.NextActions, []string{"sign"}) {
		t.Fatal("incorrect reweigh result")
	}
	f.move(w, "sign", 0)
	b := f.move(Record{Resource: "utilities-billing-statements"}, "create", 5, "rate", "30")
	b = f.move(b, "inspect", 0, "reported", "130")
	b = f.move(b, "exception", 0)
	b = f.move(b, "rework", 0, "other_qty", "1", "other_rate", "20")
	if f.submit(b, "sign", 0).Status != 409 {
		t.Fatal("accepted outstanding difference")
	}
	b = f.move(b, "reopen", 0)
	b = f.move(b, "rework", 0, "other_qty", "2", "other_rate", "20")
	if b.Fields["expected"] != "150" || b.Fields["revised_total"] != "130" {
		t.Fatal("base charge overwritten")
	}
	f.move(b, "sign", 0)
	c := f.move(Record{Resource: "coldchain-doors"}, "create", 10)
	c = f.move(c, "inspect", 0, "minutes", "30")
	c = f.move(c, "exception", 0, "delay", "作业延长")
	if f.submit(c, "reinspect", 0, "cycles", "3", "longest", "9").Status != 400 {
		t.Fatal("impossible door durations")
	}
	c = f.move(c, "reinspect", 0, "cycles", "3", "longest", "11")
	f.move(c, "sign", 0, "rest_check", "19")
}
