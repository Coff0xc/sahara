package bizsim

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

type linkedFixture struct {
	t       *testing.T
	w       Workspace
	request int
}

func (f *linkedFixture) apply(cmd Command) Result {
	f.t.Helper()
	return f.w.Apply(Scene{}, time.Time{}, cmd)
}

func (f *linkedFixture) move(r Record, action string, n int, fields ...string) Record {
	f.t.Helper()
	f.request++
	cmd := Command{Resource: r.Resource, ID: r.ID, Revision: r.Revision, Action: action, Quantity: n, RequestID: fmt.Sprintf("link-%d", f.request), Fields: map[string]string{}}
	for i := 0; i < len(fields); i += 2 {
		cmd.Fields[fields[i]] = fields[i+1]
	}
	result := f.apply(cmd)
	if result.Status != 200 || result.Record == nil || result.Replayed {
		f.t.Fatalf("%s %s: %d %s", r.Resource, action, result.Status, result.Code)
	}
	return *result.Record
}

func (f *linkedFixture) pending(resource string, want int) []Record {
	f.t.Helper()
	n := len(f.w.Receipts)
	result := f.apply(Command{Resource: resource, Action: "list"})
	if result.Status != 200 || len(f.w.Receipts) != n {
		f.t.Fatal(resource, result.Code)
	}
	rows := slices.DeleteFunc(result.Records, func(r Record) bool { return !strings.HasPrefix(r.ID, "LINK-") })
	if len(rows) != want {
		f.t.Fatalf("%s: got %d linked records, want %d", resource, len(rows), want)
	}
	return rows
}

func (f *linkedFixture) restore() {
	f.t.Helper()
	raw, err := json.Marshal(f.w)
	var w Workspace
	if err != nil || json.Unmarshal(raw, &w) != nil || !w.Valid() {
		f.t.Fatal("invalid journal")
	}
	f.w = w
}

func TestLinkedRetailManifest(t *testing.T) {
	f := linkedFixture{t: t}
	const goods = "retail-stock-movement"
	const refill = "supply-replenishment"
	const manifest = "logistics-manifest-review"
	r := f.move(Record{Resource: goods}, "create", 7, "sku", "B-14", "zone", "周转区")
	r = f.move(r, "allocate", 0)
	r = f.move(r, "ship", 3)
	if got := f.apply(Command{Resource: goods, ID: r.ID, Revision: r.Revision, Action: "ship", Quantity: 5, RequestID: "overflow"}); got.Status == 200 {
		t.Fatal("over-shipment")
	}
	f.pending(refill, 0)
	r = f.move(r, "ship", 4)
	f.pending(refill, 0)
	signed := f.move(r, "sign", 0)
	replay := f.apply(Command{Resource: goods, ID: r.ID, Revision: r.Revision, Action: "sign", RequestID: "link-5"})
	if !replay.Replayed || replay.Status != 200 {
		t.Fatal("missing sign replay")
	}
	p := f.pending(refill, 1)[0]
	scenario := replayPlan()
	otherClock := f.w.Apply(scenario, time.Unix(scenario.StartUnix+600, 0), Command{Resource: refill, Action: "list"})
	same := slices.ContainsFunc(otherClock.Records, func(r Record) bool {
		return r.ID == p.ID && r.Tick == p.Tick && r.Fields["scene_version"] == p.Fields["scene_version"] && r.Fields["arrival_tick"] == p.Fields["arrival_tick"] && r.Fields["sku"] == "B-14" && r.Fields["zone"] == "周转区"
	})
	if !same {
		t.Fatal("handoff changed under a different scene")
	}
	if p.Quantity != 7 || p.Fields["source_id"] != signed.ID || p.Fields["source_resource"] != goods || p.Fields["sku"] != "B-14" || p.Fields["zone"] != "周转区" {
		t.Fatal(p)
	}
	forged := Command{Resource: refill, ID: p.ID, Revision: 1, Action: "allocate", Fields: map[string]string{"stock_count": "7", "source_id": "fake"}, RequestID: "forge"}
	if f.apply(forged).Status != 400 {
		t.Fatal("accepted altered provenance")
	}
	delete(forged.Fields, "source_id")
	other := linkedFixture{t: t}
	if other.apply(forged).Status != 404 {
		t.Fatal("another workspace accepted an unknown handoff")
	}
	p = f.move(p, "allocate", 0, "stock_count", "8")
	p = f.move(p, "stock", 4)
	f.pending(manifest, 0)
	f.restore()
	p = f.pending(refill, 1)[0]
	if p.Fields["remaining"] != "3" || p.Fields["source_id"] != signed.ID {
		t.Fatal(p)
	}
	p = f.move(p, "stock", 3)
	for key, value := range map[string]string{"sku": "C-16", "zone": "常规区", "remaining": "1", "processed": "6", "source_id": "BIZ-0003"} {
		changed := p.clone()
		changed.Fields[key] = value
		if len(deriveLinked(Context{Resource: manifest}, []Record{signed, changed})) != 0 {
			t.Fatal("inconsistent handoff accepted", key)
		}
	}
	m := f.pending(manifest, 1)[0]
	if m.Fields["source_id"] != p.ID || m.Fields["source_resource"] != refill || m.Quantity != 7 || m.ID == p.ID || m.Fields["sku"] != "B-14" || m.Fields["zone"] != "周转区" {
		t.Fatal(m)
	}
	m = f.move(m, "allocate", 0, "pack_size", "6")
	m = f.move(m, "inspect", 0, "counted", "2")
	m = f.move(m, "handover", 0, "line", "干线")
	f.restore()
	if got := f.pending(manifest, 1)[0]; got.Fields["zone"] != "周转区" || got.Fields["sku"] != "B-14" || got.State != "handed" || got.ID != m.ID || got.Revision != 4 {
		t.Fatal(got)
	}
	history := f.apply(Command{Resource: manifest, Action: "history"})
	if len(history.History) != 3 || history.History[2].Record.Fields["source_id"] != p.ID {
		t.Fatal("missing persisted handoff history")
	}
}

func TestLinkedAllPendingAreReachable(t *testing.T) {
	f := linkedFixture{t: t}
	const target = "quality-surface"
	for i := 1; i <= maxBusinessRecords; i++ {
		r := f.move(Record{Resource: "production-work-cell"}, "create", i)
		r = f.move(r, "allocate", 0)
		f.move(r, "stock", i)
	}
	f.restore()
	rows := f.pending(target, maxBusinessRecords)
	seen := map[string]bool{}
	for i, r := range rows {
		if r.Quantity != i+1 || seen[r.ID] || r.Fields["source_id"] != businessID(i+1) {
			t.Fatal(i, r)
		}
		seen[r.ID] = true
	}
	last := rows[len(rows)-1]
	last = f.move(last, "inspect", 0, "defects", "0")
	last = f.move(last, "sign", 0)
	f.restore()
	rows = f.pending(target, maxBusinessRecords)
	if !slices.ContainsFunc(rows, func(r Record) bool { return r.ID == last.ID && r.State == "released" && r.Revision == 3 }) {
		t.Fatal("final handoff was lost or regenerated")
	}
}

func TestLinkedAppointmentsAndTurnover(t *testing.T) {
	f := linkedFixture{t: t}
	const permits = "gov-permit-register"
	const archive = "gov-records-archive"
	for _, cancel := range []bool{true, false} {
		r := f.move(Record{Resource: "gov-civic-appointments"}, "create", 3)
		r = f.move(r, "allocate", 0, "slot", "第一场")
		if cancel {
			f.move(r, "cancel", 0)
			f.pending(permits, 0)
			continue
		}
		r = f.move(r, "checkin", 0)
		f.pending(permits, 0)
		f.move(r, "checkout", 0)
	}
	p := f.pending(permits, 1)[0]
	p = f.move(p, "inspect", 0, "docs", "待补")
	f.pending(archive, 0)
	p = f.move(p, "rework", 0)
	p = f.move(p, "reinspect", 0)
	p = f.move(p, "sign", 0)
	a := f.pending(archive, 1)[0]
	if a.Quantity != 3 || a.Fields["source_id"] != p.ID || a.Fields["docs"] != "齐全" || a.Fields["slot"] != "第一场" {
		t.Fatal(a)
	}
	a = f.move(a, "inspect", 0, "series", "甲")
	if f.move(a, "stock", 3).State != "archived" {
		t.Fatal("archive not completed")
	}

	r := f.move(Record{Resource: "hospitality-booking-summary"}, "create", 5)
	for _, action := range []string{"assign", "checkin", "checkout", "clean"} {
		f.pending("hospitality-linen-inventory", 0)
		r = f.move(r, action, 0)
	}
	l := f.pending("hospitality-linen-inventory", 1)[0]
	if l.Quantity != 1 || l.Fields["room_type"] != "standard" || l.Fields["source_resource"] != roomInventory || l.Fields["source_id"] != r.ID {
		t.Fatal(l)
	}
	l = f.move(l, "inspect", 0, "wash", "常规")
	l = f.move(l, "clean", 0)
	if f.move(l, "stock", 1).State != "stored" {
		t.Fatal("linen stock not completed")
	}
}

func TestLinkedRouteContracts(t *testing.T) {
	// Exercise real terminal actions on every source at its full intake size.
	routes := map[string]string{
		"production-backlog":      "allocate stock",
		"production-lot-transfer": "allocate depart handover sign",
		"production-work-cell":    "allocate stock",
		"electronics-reflow":      "allocate stock",
		"retail-stock-movement":   "allocate ship sign",
		"supply-replenishment":    "allocate stock",
		"retail-returns-desk":     "inspect exception",
		"supply-allocation":       "allocate inspect ship",
		"supply-packing":          "allocate inspect",
		"gov-civic-appointments":  "allocate checkin checkout",
		"gov-permit-register":     "inspect sign",
		"healthcare-clinic-slots": "allocate checkin checkout",
		"backup-database":         "allocate stock sign",
		"warehouse-extract":       "assign ship inspect sign",
	}
	values := map[string]string{"sku": "C-16", "zone": "周转区", "stock_count": "120", "condition": "待鉴别", "pick": "合并清单", "pack_size": "12", "counted": "10",
		"slot": "第三场", "docs": "齐全", "copies": "2", "retention_days": "30", "order": "并行", "missing": "0"}
	for _, route := range LinkedRoutes() {
		if route.From == roomInventory {
			continue
		} // covered with its legacy alias above
		t.Run(route.From, func(t *testing.T) {
			f := linkedFixture{t: t}
			p, ok := Profile(route.From)
			if !ok || !Registered(route.To) {
				t.Fatal("unregistered endpoint")
			}
			var r *Record
			for _, action := range strings.Fields("create " + routes[route.From]) {
				step, ok := p.step(r, action)
				if !ok {
					t.Fatal("no matching action", action)
				}
				var fields []string
				for _, field := range step.Fields {
					fields = append(fields, field.Key, values[field.Key])
				}
				current := Record{Resource: route.From}
				if r != nil {
					current = *r
				}
				next := f.move(current, action, step.Max, fields...)
				r = &next
			}
			if r.State != route.State || len(r.NextActions) != 0 {
				t.Fatal("invalid terminal state", r)
			}
			target := f.pending(route.To, 1)[0]
			if target.Quantity != r.Quantity || target.Fields["source_id"] != r.ID || target.Fields["source_resource"] != route.From || len(target.NextActions) == 0 || !target.valid() {
				t.Fatal("cannot forward full batch", target)
			}
			for key, value := range r.Fields {
				if _, known := values[key]; known && key != "stock_count" && key != "missing" && target.Fields[key] != value {
					t.Fatal("lost fact", key)
				}
			}
			r.ID = "LINK-unbound"
			if len(deriveLinked(Context{Resource: route.To}, []Record{*r})) != 0 {
				t.Fatal("orphan source")
			}
		})
	}
}
