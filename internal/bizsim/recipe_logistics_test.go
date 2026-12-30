package bizsim

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"
	"time"
)

type freightFixture struct {
	t   *testing.T
	w   Workspace
	seq int
}

func (f *freightFixture) submit(r Record, action string, quantity int, fields ...string) Result {
	f.t.Helper()
	f.seq++
	cmd := Command{Resource: r.Resource, Action: action, Quantity: quantity, ID: r.ID, Revision: r.Revision, Fields: map[string]string{}, RequestID: "move-" + strconv.Itoa(f.seq)}
	for i := 0; i < len(fields); i += 2 {
		cmd.Fields[fields[i]] = fields[i+1]
	}
	res := f.w.Apply(Scene{}, time.Time{}, cmd)
	if res.Status == 200 {
		before := len(f.w.Receipts)
		again := f.w.Apply(Scene{}, time.Time{}, cmd)
		if !again.Replayed || again.Status != 200 || len(f.w.Receipts) != before {
			f.t.Fatal("accepted command duplicated", r.Resource, action)
		}
	}
	return res
}

func (f *freightFixture) move(r Record, action string, n int, fields ...string) Record {
	f.t.Helper()
	res := f.submit(r, action, n, fields...)
	if res.Status != 200 || res.Record == nil {
		f.t.Fatal(r.Resource, action, res.Code)
	}
	return *res.Record
}

func (f *freightFixture) restore() {
	f.t.Helper()
	raw, err := json.Marshal(f.w)
	var next Workspace
	if err != nil || json.Unmarshal(raw, &next) != nil || !next.Valid() {
		f.t.Fatal("invalid restored workspace")
	}
	f.w = next
}

func TestFreightCatalogContinuations(t *testing.T) {
	count := 0
	for _, id := range Resources() {
		p, ok := Profile(id)
		if !ok || !slices.Contains([]string{"aviation", "building", "coldchain", "energy", "grid", "logistics", "maritime", "ports", "rail", "supply", "transport", "utilities", "water"}, p.Group) {
			continue
		}
		count++
		t.Run(id, func(t *testing.T) {
			f := freightFixture{t: t}
			r := Record{Resource: id}
			for i := 0; i < 8; i++ {
				var step Step
				for _, s := range p.Steps {
					if s.Action != "cancel" && s.matches(r.State, r.Fields) {
						step = s
						break
					}
				}
				if step.Action == "" {
					t.Fatalf("missing continuation from %s", r.State)
				}
				var fields []string
				for _, field := range step.Fields {
					v := strconv.Itoa(field.Min)
					if len(field.Options) > 0 {
						v = field.Options[0]
					}
					switch field.Key {
					case "restock":
						v = "1"
					case "confirmed":
						v = r.Fields["balance_qty"]
						if v == "" {
							v = r.Fields["net"]
						}
					case "counted":
						v = r.Fields["containers"]
					case "confirm":
						v = r.Fields["observed"]
					case "verified_cop":
						v = r.Fields["cop"]
					}
					fields = append(fields, field.Key, v)
				}
				r = f.move(r, step.Action, step.Min, fields...)
				f.restore()
				if len(r.NextActions) == 0 {
					if i < 2 || slices.Contains(p.Reserved, r.State) {
						t.Fatalf("early or reserved terminal %s", r.State)
					}
					history := f.w.Apply(Scene{}, time.Time{}, Command{Resource: id, Action: "history"})
					if len(history.History) != i+1 || history.History[i].Record.State != r.State {
						t.Fatal("history lost")
					}
					return
				}
			}
			t.Fatal("did not complete")
		})
	}
	if count != 78 {
		t.Fatalf("expected 78 additional resources, got %d", count)
	}
	for _, id := range []string{"coldchain-trucks", "logistics-shipment-batches", "logistics-parcel-tracking"} {
		if _, ok := Profile(id); ok {
			t.Fatal("legacy path shadowed", id)
		}
	}
}

func TestFreightShipmentAndManifest(t *testing.T) {
	f := freightFixture{t: t}
	r := f.move(Record{Resource: "logistics-manifest-review"}, "create", 25, "sku", "B-14", "zone", "周转区")
	r = f.move(r, "allocate", 0, "pack_size", "12")
	if r.Fields["containers"] != "3" || r.Fields["last_load"] != "1" || f.submit(r, "inspect", 0, "counted", "2").Status != 400 {
		t.Fatal("last pallet was not counted")
	}
	r = f.move(r, "inspect", 0, "counted", "3")
	r = f.move(r, "handover", 0, "line", "干线")
	if r.Fields["sku"] != "B-14" || r.Fields["zone"] != "周转区" || r.State != "handed" {
		t.Fatal("manifest lost item or original zone")
	}
	d := f.move(Record{Resource: "supply-dispatch"}, "create", 41)
	if f.submit(d, "assign", 0, "vehicles", "2", "vehicle_load", "20").Status != 400 {
		t.Fatal("overloaded")
	}
	d = f.move(d, "assign", 0, "vehicles", "3", "vehicle_load", "20")
	if d.Fields["space_left"] != "19" || f.submit(d, "sign", 1).Status != 409 {
		t.Fatal("signed before departure")
	}
	d = f.move(d, "depart", 0, "route", "直送")
	d = f.move(d, "sign", 39)
	f.restore()
	if d.Fields["remaining"] != "2" || d.State != "dispatched" || f.submit(d, "sign", 3).Status != 400 {
		t.Fatal("overdelivery")
	}
	d = f.move(d, "sign", 2)
	if d.State != "delivered" || d.Fields["processed"] != "41" {
		t.Fatal("incomplete receipt")
	}
}

func TestFreightReservationAndBatchLimits(t *testing.T) {
	f := freightFixture{t: t}
	slot := Record{Resource: "logistics-dock-slots"}
	a := f.move(slot, "create", 4)
	b := f.move(slot, "create", 2)
	c := f.move(slot, "create", 2)
	a = f.move(a, "assign", 0, "lane", "东台", "start", "8")
	f.restore()
	if f.submit(b, "assign", 0, "lane", "东台", "start", "11").Status != 409 || f.submit(b, "assign", 0, "lane", "东台", "start", "23").Status != 400 {
		t.Fatal("overlap or midnight crossing")
	}
	f.move(b, "assign", 0, "lane", "东台", "start", "12")
	f.move(a, "cancel", 0)
	f.move(c, "assign", 0, "lane", "东台", "start", "8")
	r := f.move(Record{Resource: "rail-unload"}, "create", 64)
	if f.submit(r, "allocate", 0, "batch_limit", "1").Status != 400 {
		t.Fatal("unfinishable plan")
	}
	r = f.move(r, "allocate", 0, "batch_limit", "2")
	if f.submit(r, "handover", 3).Status != 400 || f.submit(r, "handover", 1).Status != 400 {
		t.Fatal("trip plan exceeded")
	}
	f.move(r, "handover", 2)
}

func TestFreightExceptionBranches(t *testing.T) {
	f := freightFixture{t: t}
	r := f.move(Record{Resource: "coldchain-crossdock"}, "create", 10, "band", "2至8")
	if f.submit(r, "inspect", 0, "low", "9", "high", "8").Status != 400 {
		t.Fatal("reversed temperature interval")
	}
	r = f.move(r, "inspect", 0, "low", "2", "high", "9")
	if f.submit(r, "handover", 0).Status != 409 || !slices.Equal(r.NextActions, []string{"exception"}) {
		t.Fatal("unreviewed excursion")
	}
	r = f.move(r, "exception", 0)
	r = f.move(r, "resolve", 0, "review", "转隔离台账")
	if r.State != "reviewed" || r.Fields["high"] != "9" {
		t.Fatal("lost excursion")
	}
	m := f.move(Record{Resource: "water-meters"}, "create", 12)
	if f.submit(m, "inspect", 0, "opening", "140", "closing", "130").Status != 400 {
		t.Fatal("reverse readings")
	}
	m = f.move(m, "inspect", 0, "opening", "130", "closing", "140")
	if m.Fields["variance"] != "-2" || f.submit(m, "sign", 0).Status != 409 {
		t.Fatal("ignored discrepancy")
	}
	m = f.move(m, "exception", 0)
	f.restore()
	if f.submit(m, "resolve", 0, "reason", "申报差异", "confirm", "12").Status != 400 {
		t.Fatal("incorrect reconciliation")
	}
	m = f.move(m, "resolve", 0, "reason", "申报差异", "confirm", "10")
	if m.State != "closed" || m.Fields["variance"] != "-2" {
		t.Fatal("variance overwritten")
	}
}
