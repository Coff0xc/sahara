package bizsim

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"
	"time"
)

// Take each recipe's first non-cancellation path at its maximum batch size.
// Exercise the workspace API (including projections and receipts), not just
// the Check hook. Every path must end and release its entire reservation.
func TestPlatformCatalogWorkflows(t *testing.T) {
	recipes := platformRecipes()
	if len(recipes) != 241 {
		t.Fatalf("platform catalog changed: %d", len(recipes))
	}
	for id := range recipes {
		t.Run(id, func(t *testing.T) {
			p, ok := Profile(id)
			if !ok || p.Resource != id || p.SceneGroup != "operations" {
				t.Fatal("missing independent platform recipe")
			}
			var w Workspace
			var row *Record
			for n := 1; n <= 9; n++ {
				action := "create"
				if row != nil {
					if len(row.NextActions) == 0 {
						break
					}
					action = row.NextActions[0]
					if action == "cancel" {
						t.Fatal("happy path requires cancellation")
					}
				}
				step, ok := p.step(row, action)
				if !ok {
					t.Fatal("missing step", action)
				}
				c := Command{Resource: id, Action: action, RequestID: strconv.Itoa(n), Quantity: step.Max, Fields: map[string]string{}}
				if row != nil {
					c.ID = row.ID
					c.Revision = row.Revision
				}
				for _, f := range step.Fields {
					v := strconv.Itoa(f.Min)
					if len(f.Options) > 0 {
						v = f.Options[0]
					}
					c.Fields[f.Key] = v
				}
				result := w.Apply(Scene{}, time.Time{}, c)
				if result.Status != 200 || result.Record == nil || result.Record.Revision != n {
					t.Fatalf("step %d %s: %s", n, action, result.Code)
				}
				row = result.Record
				for key := range row.Fields {
					if p.Labels[key] == "" {
						t.Fatalf("unlabelled %s", key)
					}
				}
				replay := w.Apply(Scene{}, time.Time{}, c)
				if !replay.Replayed || replay.Record == nil || replay.Record.Revision != n {
					t.Fatal("replay changed")
				}
			}
			history := w.Apply(Scene{}, time.Time{}, Command{Resource: id, Action: "history"})
			if !w.Valid() || len(row.NextActions) > 0 || row.Fields["available"] != strconv.Itoa(p.Capacity) || row.Revision < 3 || len(history.History) != row.Revision {
				t.Fatalf("unfinished batch: %+v", row)
			}
		})
	}
}

type platformCase struct {
	t   *testing.T
	w   Workspace
	seq int
}

func (f *platformCase) step(row Record, action string, quantity int, want string, fields ...string) Record {
	f.t.Helper()
	f.seq++
	cmd := Command{Resource: row.Resource, Action: action, ID: row.ID, Revision: row.Revision, Quantity: quantity, RequestID: "sim-" + strconv.Itoa(f.seq), Fields: map[string]string{}}
	for i := 0; i < len(fields); i += 2 {
		cmd.Fields[fields[i]] = fields[i+1]
	}
	res := f.w.Apply(Scene{}, time.Time{}, cmd)
	if res.Code != want {
		f.t.Fatalf("%s %s: got %s want %s", row.Resource, action, res.Code, want)
	}
	if want != "ok" {
		return row
	}
	if res.Record == nil || !f.w.Valid() {
		f.t.Fatal("missing record or broken journal")
	}
	return *res.Record
}

func (f *platformCase) create(id string, n int, fields ...string) Record {
	f.t.Helper()
	return f.step(Record{Resource: id}, "create", n, "ok", fields...)
}

func TestPlatformCapacityAndResume(t *testing.T) {
	f := platformCase{t: t}
	lease := func(n int) Record { return f.create("ci-runners", n, "pool", "甲池") }
	a := f.step(lease(8), "allocate", 0, "ok")
	b := f.step(lease(8), "allocate", 0, "ok")
	c := lease(3)
	f.step(c, "allocate", 0, "capacity_exceeded")
	a = f.step(a, "checkin", 0, "ok")
	f.step(a, "checkout", 9, "invalid_quantity")
	a = f.step(a, "checkout", 3, "ok")
	if a.State != "active" || a.Fields["remaining"] != "5" {
		t.Fatal(a)
	}
	data, err := json.Marshal(f.w)
	var saved Workspace
	if err != nil || json.Unmarshal(data, &saved) != nil || !saved.Valid() {
		t.Fatal("cannot restore")
	}
	f.w = saved
	f.step(c, "allocate", 0, "ok")
	f.step(b, "cancel", 0, "ok")
	a = f.step(a, "checkout", 5, "ok")
	if a.State != "released" || a.Fields["available"] != "29" {
		t.Fatal(a)
	}
	// Same line and shift cannot be double booked, including interruptions.
	j := f.create("ci-queue", 2, "shift", "早班")
	k := f.create("ci-queue", 1, "shift", "早班")
	book := func(r Record, want string) Record {
		return f.step(r, "assign", 0, want, "lane", "甲线")
	}
	j = book(j, "ok")
	j = f.step(j, "depart", 0, "ok")
	j = f.step(j, "exception", 0, "ok", "delay", "资源不足")
	book(k, "capacity_exceeded")
	j = f.step(j, "resolve", 0, "ok")
	f.step(j, "handover", 2, "ok")
	book(k, "ok")
}

func TestPlatformReviewGates(t *testing.T) {
	f := platformCase{t: t}
	a := f.create("backup-checks", 4)
	f.step(a, "inspect", 0, "invalid_fields", "failed", "5")
	a = f.step(a, "inspect", 0, "ok", "failed", "2")
	f.step(a, "sign", 0, "state_conflict")
	a = f.step(a, "rework", 0, "ok")
	f.step(a, "reinspect", 0, "invalid_fields", "failed", "3")
	a = f.step(a, "reinspect", 0, "ok", "failed", "0")
	if a.Fields["passed"] != "4" || !slices.Equal(a.NextActions, []string{"sign"}) {
		t.Fatal(a)
	}
	a = f.create("edge-updates", 4)
	a = f.step(a, "allocate", 0, "ok", "pilot_size", "2")
	f.step(a, "inspect", 0, "invalid_fields", "failures", "3")
	a = f.step(a, "inspect", 0, "ok", "failures", "1")
	f.step(a, "extend", 0, "state_conflict")
	a = f.step(a, "cancel", 0, "ok")
	if a.Fields["covered"] != "0" || a.State != "restored" {
		t.Fatal(a)
	}
	l := f.create("accelerator-latency", 3, "tier", "40微秒")
	f.step(l, "inspect", 0, "invalid_fields", "median", "60", "p95", "50")
	l = f.step(l, "inspect", 0, "ok", "median", "15", "p95", "50")
	if l.Fields["excess"] != "10微秒" {
		t.Fatal(l)
	}
	f.step(l, "sign", 0, "state_conflict")
	l = f.step(l, "rework", 0, "ok")
	l = f.step(l, "reinspect", 0, "ok", "median", "15", "p95", "40")
	f.step(l, "sign", 0, "ok")
}

func TestPlatformQuantityConservation(t *testing.T) {
	f := platformCase{t: t}
	a := f.create("compute-gpu-allocation", 3, "hours", "5")
	a = f.step(a, "allocate", 0, "ok")
	a = f.step(a, "checkin", 0, "ok")
	f.step(a, "checkout", 0, "invalid_fields", "elapsed", "6")
	a = f.step(a, "checkout", 0, "ok", "elapsed", "4")
	if a.Fields["cards"] != "24" || a.Fields["used_hours"] != "96" || a.Fields["unused_hours"] != "24" {
		t.Fatal(a)
	}
	b := f.create("backup-database", 32)
	book := func(r Record, want string) Record {
		return f.step(r, "allocate", 0, want, "copies", "3", "retention_days", "14")
	}
	b = book(b, "ok")
	c := f.create("backup-database", 16)
	book(c, "capacity_exceeded")
	b = f.step(b, "stock", 8, "ok")
	book(c, "ok")
	f.step(b, "sign", 0, "state_conflict")
	b = f.step(b, "stock", 24, "ok")
	b = f.step(b, "sign", 0, "ok")
	if b.State != "sealed" || b.Fields["stored_copies"] != "96" || b.Fields["copy_days"] != "1344" {
		t.Fatal(b)
	}
	d := f.create("warehouse-extract", 7)
	d = f.step(d, "assign", 0, "ok", "order", "顺序")
	d = f.step(d, "ship", 7, "ok")
	d = f.step(d, "inspect", 0, "ok", "missing", "2")
	f.step(d, "sign", 0, "state_conflict")
	d = f.step(d, "rework", 0, "ok")
	f.step(d, "reinspect", 0, "invalid_fields", "missing", "3")
	d = f.step(d, "reinspect", 0, "ok", "missing", "0")
	d = f.step(d, "sign", 0, "ok")
	if d.State != "delivered" || d.Fields["confirmed"] != "7" {
		t.Fatal(d)
	}
	e := f.create("warehouse-cleanse", 7)
	f.step(e, "inspect", 0, "invalid_fields", "duplicates", "6", "invalid", "2")
	e = f.step(e, "inspect", 0, "ok", "duplicates", "6", "invalid", "1")
	if e.Fields["kept"] != "0" || slices.Contains(e.NextActions, "stock") {
		t.Fatal(e)
	}
	m := f.create("mlops-splits", 10)
	m = f.step(m, "allocate", 0, "ok", "ratio", "7:2:1")
	if m.Fields["train"] != "70" || m.Fields["validation"] != "20" || m.Fields["test"] != "10" {
		t.Fatal(m)
	}
	m = f.step(m, "inspect", 0, "ok", "overlap", "1")
	f.step(m, "sign", 0, "state_conflict")
}

func TestPlatformBudgetsAndSampling(t *testing.T) {
	f := platformCase{t: t}
	plan := func() Record { return f.create("cloudops-spend", 250, "account", "专项") }
	a := f.step(plan(), "allocate", 0, "ok")
	f.step(plan(), "allocate", 0, "ok")
	b := plan()
	f.step(b, "allocate", 0, "capacity_exceeded")
	a = f.step(a, "inspect", 0, "ok", "actual", "175")
	if a.Fields["refund"] != "75" {
		t.Fatal(a)
	}
	f.step(a, "sign", 0, "ok")
	f.step(b, "allocate", 0, "ok")
	s := f.create("memory-pressure", 5, "rounds", "6")
	s = f.step(s, "assign", 0, "ok", "interval", "10")
	f.step(s, "inspect", 0, "invalid_fields", "outliers", "31")
	s = f.step(s, "inspect", 0, "ok", "outliers", "4")
	if s.Fields["samples"] != "30" || s.Fields["seconds"] != "60" || s.Fields["normal"] != "26" || !slices.Equal(s.NextActions, []string{"escalate"}) {
		t.Fatal(s)
	}
	s = f.step(s, "escalate", 0, "ok")
	f.step(s, "resolve", 0, "ok", "finding", "短时波动")
	d := f.create("accelerator-latency", 2, "tier", "32微秒")
	d = f.step(d, "inspect", 0, "ok", "median", "20", "p95", "35")
	if d.Fields["excess"] != "3微秒" || slices.Contains(d.NextActions, "sign") {
		t.Fatal(d)
	}
}
