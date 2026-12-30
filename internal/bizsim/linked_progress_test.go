package bizsim

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
)

func (f *linkedFixture) progress(r Record, target string) LinkedProgress {
	f.t.Helper()
	result := f.apply(Command{Resource: r.Resource, Action: "list", VisibleTargets: []string{target}})
	if result.Status != 200 || len(result.Progress) != 1 {
		f.t.Fatalf("%s %s: %s %+v", r.Resource, target, result.Code, result.Progress)
	}
	p := result.Progress[0]
	if p.SourceID != r.ID || p.TargetResource != target || p.Completed+p.Returned+p.ClosedException+p.Remaining != p.Quantity ||
		p.Exception > p.Remaining || p.Accepted > p.Quantity {
		f.t.Fatal("invalid progress", p)
	}
	return p
}

func TestLinkedProgressRetailScope(t *testing.T) {
	f := linkedFixture{t: t}
	const goods = "retail-stock-movement"
	const refill = "supply-replenishment"
	const shipping = "logistics-manifest-review"
	r := f.move(Record{Resource: goods}, "create", 7, "sku", "B-14", "zone", "周转区")
	r = f.move(r, "allocate", 0)
	r = f.move(r, "ship", 7)
	list := Command{Resource: goods, Action: "list", VisibleTargets: []string{refill}}
	if len(f.apply(list).Progress) != 0 {
		t.Fatal("unconfirmed shipment")
	}
	r = f.move(r, "sign", 0)
	if p := f.progress(r, refill); p.Status != "pending" || p.Accepted != 0 || p.Remaining != 7 {
		t.Fatal(p)
	}
	intake := f.pending(refill, 1)[0]
	intake = f.move(intake, "allocate", 0, "stock_count", "10")
	if p := f.progress(r, refill); p.Status != "accepted" || p.Accepted != 7 || p.Completed != 0 {
		t.Fatal(p)
	}
	intake = f.move(intake, "stock", 2)
	f.restore()
	if p := f.progress(r, refill); p.Status != "partial" || p.Completed != 2 || p.Remaining != 5 {
		t.Fatal(p)
	}
	if got := f.apply(Command{Resource: refill, Action: "stock", ID: intake.ID, Revision: intake.Revision, Quantity: 6, RequestID: "too-many"}); got.Status == 200 {
		t.Fatal("accepted excess quantity")
	}
	if p := f.progress(r, refill); p.Completed != 2 {
		t.Fatal("credited a rejection")
	}
	intake = f.move(intake, "stock", 5)
	m := f.pending(shipping, 1)[0]
	f.move(m, "cancel", 0)
	if p := f.progress(intake, shipping); p.Status != "returned" || p.Returned != 7 || p.Remaining != 0 {
		t.Fatal(p)
	}
	if p := f.progress(r, refill); p.Status != "completed" || p.Completed != 7 || p.Returned != 0 {
		t.Fatal("second hop disclosed", p)
	}

	var injected Command
	if err := json.Unmarshal([]byte(`{"resource":"retail-stock-movement","action":"list","VisibleTargets":["supply-replenishment"],"visible_targets":["supply-replenishment"]}`), &injected); err != nil {
		t.Fatal(err)
	}
	if injected.VisibleTargets != nil {
		t.Fatal("accepted untrusted scope")
	}
	before, _ := json.Marshal(f.w)
	for _, cmd := range []Command{injected, {Resource: goods, Action: "list", VisibleTargets: []string{shipping}}, {Resource: goods, Action: "history", VisibleTargets: []string{refill}}} {
		result := f.apply(cmd)
		encoded, _ := json.Marshal(result)
		if result.Status != 200 || len(result.Progress) != 0 || bytes.Contains(encoded, []byte("supply-replenishment")) {
			t.Fatal("unauthorized read")
		}
	}
	if other := (&linkedFixture{t: t}).apply(list); len(other.Progress) != 0 {
		t.Fatal("workspace leak")
	}
	result := f.apply(list)
	copyResult := result.Clone()
	copyResult.Progress[0].Completed = 0
	if result.Progress[0].Completed != 7 {
		t.Fatal("shared projection")
	}
	after, _ := json.Marshal(f.w)
	if !bytes.Equal(before, after) || bytes.Contains(after, []byte(`"progress"`)) {
		t.Fatal("persisted view")
	}

	// A structurally valid receipt with a contradictory upstream SKU
	// cannot establish progress for either side of the handoff.
	for _, at := range f.w.index.resources[refill].latest {
		f.w.Receipts[at].Record.Fields["sku"] = "C-16"
	}
	for _, c := range []Command{list, {Resource: refill, Action: "list", VisibleTargets: []string{shipping}}} {
		if got := f.apply(c); got.Status != 200 || len(got.Progress) != 0 {
			t.Fatal("credited mismatched facts", got.Code, got.Progress)
		}
	}
}

func TestLinkedProgressInspection(t *testing.T) {
	f := linkedFixture{t: t}
	const target = "quality-surface"
	r := f.move(Record{Resource: "production-work-cell"}, "create", 9)
	r = f.move(r, "allocate", 0)
	r = f.move(r, "stock", 9)
	q := f.pending(target, 1)[0]
	q = f.move(q, "inspect", 0, "defects", "2")
	if p := f.progress(r, target); p.Status != "exception" || p.Exception != 2 || p.Remaining != 9 {
		t.Fatal(p)
	}
	q = f.move(q, "rework", 0)
	q = f.move(q, "reinspect", 0, "residual", "1")
	if p := f.progress(r, target); p.Exception != 1 || p.Completed != 0 {
		t.Fatal(p)
	}
	q = f.move(q, "rework", 0)
	if p := f.progress(r, target); p.Exception != 1 {
		t.Fatal("second repair counted the original defects", p)
	}
	q = f.move(q, "reinspect", 0, "residual", "1")
	f.move(q, "exception", 0)
	if p := f.progress(r, target); p.ClosedException != 9 || p.Remaining != 0 || p.Completed != 0 || p.Exception != 0 {
		t.Fatal(p)
	}
}

func TestLinkedProgressFreight(t *testing.T) {
	f := linkedFixture{t: t}
	r := f.move(Record{Resource: "factory-production-output"}, "create", 85)
	r = f.move(r, "inspect", 0, "defects", "0")
	r = f.move(r, "stock", 0)
	r = f.move(r, "ship", 70)
	if p := f.progress(r, freightTarget); p.Status != "pending" || p.Quantity != 70 || p.Remaining != 70 {
		t.Fatal(p)
	}
	r = f.move(r, "ship", 15)
	rows := f.apply(Command{Resource: freightTarget, Action: "list"}).Records
	if len(rows) != 3 {
		t.Fatal(len(rows))
	}
	part := f.move(rows[0], "allocate", 0, "vehicle", "V3")
	part = f.move(part, "depart", 0)
	part = f.move(part, "handover", 0)
	part = f.move(part, "sign", 17)
	part = f.move(part, "exception", 0, "reason", "damage")
	if p := f.progress(r, freightTarget); p.Status != "exception" || p.Exception != 43 || p.Accepted != 60 || p.Completed != 17 || p.Remaining != 68 {
		t.Fatal(p)
	}
	f.move(part, "resolve", 0, "decision", "return")
	f.restore()
	for _, load := range rows[1:] {
		load = f.move(load, "allocate", 0, "vehicle", "V1")
		load = f.move(load, "depart", 0)
		load = f.move(load, "handover", 0)
		f.move(load, "sign", 0)
	}
	if p := f.progress(r, freightTarget); p.Status != "mixed" || p.Accepted != 85 || p.Returned != 43 || p.Completed != 42 || p.Remaining != 0 {
		t.Fatal(p)
	}
	result := f.apply(Command{Resource: "factory-quality-inspections", Action: "list", VisibleTargets: []string{freightTarget}})
	if !slices.Equal(result.Progress, []LinkedProgress{f.progress(r, freightTarget)}) {
		t.Fatal("canonical projection mismatch")
	}
}

func TestLinkedProgressDispatch(t *testing.T) {
	f := linkedFixture{t: t}
	const target = "supply-dispatch"
	r := f.move(Record{Resource: "supply-packing"}, "create", 9)
	r = f.move(r, "allocate", 0, "pack_size", "6")
	r = f.move(r, "inspect", 0, "counted", "2")
	d := f.pending(target, 1)[0]
	d = f.move(d, "assign", 0, "vehicles", "1", "vehicle_load", "20")
	d = f.move(d, "depart", 0, "route", "直送")
	d = f.move(d, "sign", 4)
	d = f.move(d, "exception", 0, "problem", "收货点关闭")
	if p := f.progress(r, target); p.Status != "exception" || p.Completed != 4 || p.Exception != 5 || p.Remaining != 5 {
		t.Fatal(p)
	}
	d = f.move(d, "reopen", 0)
	if p := f.progress(r, target); p.Status != "partial" || p.Completed != 4 || p.Exception != 0 || p.Remaining != 5 {
		t.Fatal(p)
	}
	d = f.move(d, "sign", 2)
	d = f.move(d, "exception", 0, "problem", "余货破损")
	f.move(d, "resolve", 0, "return_qty", "3")
	f.restore()
	if p := f.progress(r, target); p.Status != "mixed" || p.Completed != 6 || p.Returned != 3 || p.Remaining != 0 || p.Exception != 0 {
		t.Fatal(p)
	}
}

func TestLinkedProgressReturnsReview(t *testing.T) {
	f := linkedFixture{t: t}
	const target = "supply-returns"
	r := f.move(Record{Resource: "retail-returns-desk"}, "create", 8)
	r = f.move(r, "inspect", 0, "condition", "待鉴别")
	r = f.move(r, "exception", 0)
	s := f.pending(target, 1)[0]
	s = f.move(s, "inspect", 0, "restock", "3", "isolated", "5")
	before := f.progress(r, target)
	s = f.move(s, "reinspect", 0, "cleared", "3")
	f.restore()
	if p := f.progress(r, target); p != before || p.Status != "exception" || p.Exception != 5 || p.Completed != 0 || p.Remaining != 8 {
		t.Fatal("review changed the unconfirmed split", p)
	}
	s = f.move(s, "resolve", 0)
	if p := f.progress(r, target); p.Exception != 2 || p.Completed != 0 || p.Remaining != 8 {
		t.Fatal("split was not reconciled", p)
	}
	f.move(s, "handover", 0, "hold_route", "复检区")
	if p := f.progress(r, target); p.Completed != 8 || p.Exception != 0 || p.Remaining != 0 || p.Returned != 0 {
		t.Fatal("reverse handoff not completed", p)
	}
}

func TestLinkedProgressArchiveMissingPages(t *testing.T) {
	f := linkedFixture{t: t}
	const target = "gov-records-archive"
	r := f.move(Record{Resource: "gov-permit-register"}, "create", 6)
	r = f.move(r, "inspect", 0, "docs", "齐全")
	r = f.move(r, "sign", 0)
	a := f.pending(target, 1)[0]
	a = f.move(a, "inspect", 0, "series", "乙")
	a = f.move(a, "stock", 2)
	a = f.move(a, "exception", 0, "incomplete", "3")
	f.restore()
	if p := f.progress(r, target); p.Status != "exception" || p.Exception != 3 || p.Completed != 2 || p.Remaining != 4 {
		t.Fatal("lost archived prefix", p)
	}
	a = f.move(a, "resolve", 0, "restored", "3")
	if p := f.progress(r, target); p.Status != "partial" || p.Exception != 0 || p.Completed != 2 || p.Remaining != 4 {
		t.Fatal("restored pages are not filed yet", p)
	}
	f.move(a, "stock", 4)
	if p := f.progress(r, target); p.Completed != 6 || p.Remaining != 0 || p.Exception != 0 {
		t.Fatal(p)
	}
}

func TestLinkedProgressBackup(t *testing.T) {
	f := linkedFixture{t: t}
	const target = "backup-checks"
	r := f.move(Record{Resource: "backup-database"}, "create", 3)
	r = f.move(r, "allocate", 0, "copies", "2", "retention_days", "14")
	r = f.move(r, "stock", 3)
	r = f.move(r, "sign", 0)
	c := f.pending(target, 1)[0]
	c = f.move(c, "inspect", 0, "failed", "2")
	c = f.move(c, "followup", 0, "readable", "1")
	if p := f.progress(r, target); p.Exception != 1 || p.Remaining != 3 || p.Completed != 0 {
		t.Fatal(p)
	}
	f.move(c, "exception", 0)
	f.restore()
	if p := f.progress(r, target); p.Status != "mixed" || p.ClosedException != 1 || p.Completed != 2 || p.Remaining != 0 || p.Exception != 0 {
		t.Fatal(p)
	}
}
