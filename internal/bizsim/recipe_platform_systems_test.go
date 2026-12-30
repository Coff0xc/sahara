package bizsim

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

func resumePlatform(t *testing.T, w Workspace) Workspace {
	t.Helper()
	data, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	var restored Workspace
	if err = json.Unmarshal(data, &restored); err != nil || !restored.Restore() {
		t.Fatal("restore failed", err)
	}
	return restored
}

// A pre-upgrade receipt carries no flow_version. The old partial checkout
// must use precisely its original balance and cannot acquire new actions.
func TestPlatformSystemLegacyResume(t *testing.T) {
	f := platformCase{t: t}
	a := f.create("ci-cache", 32, "pool", "甲池")
	a = f.step(a, "allocate", 0, "ok")
	a = f.step(a, "checkin", 0, "ok")
	a = f.step(a, "checkout", 13, "ok")
	old := resumePlatform(t, f.w)
	for _, entry := range old.Receipts {
		entry.Record.FlowVersion = 0
		entry.Record.NextActions = slices.DeleteFunc(entry.Record.NextActions, func(s string) bool { return s == "stock" })
	}
	f.w = resumePlatform(t, old)
	rows := f.w.Apply(Scene{}, time.Time{}, Command{Resource: a.Resource, Action: "list"})
	i := slices.IndexFunc(rows.Records, func(r Record) bool { return r.ID == a.ID })
	if i < 0 || !slices.Equal(rows.Records[i].NextActions, []string{"checkout"}) {
		t.Fatal(rows)
	}
	f.step(a, "stock", 2, "state_conflict", "dirty", "1")
	f.step(a, "checkout", 20, "invalid_quantity")
	a = f.step(a, "checkout", 19, "ok")
	if a.FlowVersion != 0 || a.Fields["processed"] != "32" || a.State != "released" {
		t.Fatal(a)
	}
}

func TestPlatformSystemStorageAndShiftContention(t *testing.T) {
	f := platformCase{t: t}
	lease := func(id string, n int) Record {
		return f.step(f.create(id, n, "pool", "甲池"), "allocate", 0, "ok")
	}
	a := f.step(lease("ci-cache", 64), "checkin", 0, "ok")
	a = f.step(a, "stock", 48, "ok", "dirty", "17")
	// An occupied cache stays charged against its original pool, even after
	// restart. The second pool must remain independently usable.
	for range 3 {
		lease("ci-cache", 64)
	}
	f.w = resumePlatform(t, f.w)
	b := f.create("ci-cache", 8, "pool", "甲池")
	f.step(b, "allocate", 0, "capacity_exceeded")
	f.step(f.create("ci-cache", 64, "pool", "乙池"), "allocate", 0, "ok")
	f.step(a, "checkout", 8, "state_conflict")
	f.step(a, "clean", 32, "invalid_quantity")
	a = f.step(a, "clean", 31, "ok")
	if !slices.Equal(a.NextActions, []string{"ship"}) {
		t.Fatal(a)
	}
	a = f.step(a, "ship", 17, "ok")
	a = f.step(a, "clean", 17, "ok")
	a = f.step(a, "sign", 0, "ok")
	a = f.step(a, "checkout", 8, "ok")
	f.step(a, "stock", 57, "invalid_quantity", "dirty", "0")
	f.step(b, "allocate", 0, "ok")
	j, k := lease("ci-runners", 4), lease("ci-runners", 4)
	j = f.step(j, "assign", 0, "ok", "start_hour", "8", "hours", "4")
	f.step(k, "assign", 0, "capacity_exceeded", "start_hour", "11", "hours", "1")
	f.step(k, "assign", 0, "invalid_fields", "start_hour", "23", "hours", "2")
	f.step(k, "assign", 0, "ok", "start_hour", "12", "hours", "3")
	j = f.step(j, "checkin", 0, "ok")
	f.step(j, "checkout", 4, "state_conflict")
	j = f.step(j, "inspect", 0, "ok", "elapsed", "3")
	if j.Fields["unused_hours"] != "4" {
		t.Fatal(j)
	}
	f.step(j, "checkout", 4, "ok")
}

func TestPlatformSystemPartialReconciliation(t *testing.T) {
	f := platformCase{t: t}
	a := f.create("edge-sync", 12)
	a = f.step(a, "assign", 0, "ok", "order", "顺序")
	a = f.step(a, "ship", 8, "ok")
	a = f.step(a, "exception", 0, "ok")
	f.step(a, "inspect", 0, "invalid_fields", "received", "9")
	a = f.step(a, "inspect", 0, "ok", "received", "3")
	a = f.step(a, "handover", 2, "ok")
	f.w = resumePlatform(t, f.w)
	f.step(a, "handover", 4, "invalid_quantity")
	f.step(a, "resolve", 0, "state_conflict")
	a = f.step(a, "handover", 3, "ok")
	a = f.step(a, "resolve", 0, "ok")
	if a.Fields["remaining"] != "4" || a.Fields["processed"] != "8" {
		t.Fatal("recovery double-counted", a)
	}
	a = f.step(a, "ship", 4, "ok")
	a = f.step(a, "inspect", 0, "ok", "missing", "0")
	f.step(a, "sign", 0, "ok")

	q := f.create("scheduler-queues", 7, "shift", "早班")
	q = f.step(q, "assign", 0, "ok", "lane", "甲线")
	q = f.step(q, "depart", 0, "ok")
	q = f.step(q, "allocate", 0, "ok", "window_size", "4")
	q = f.step(q, "checkin", 0, "ok")
	f.step(q, "handover", 5, "invalid_quantity")
	q = f.step(q, "handover", 4, "ok")
	f.step(q, "handover", 1, "state_conflict")
	q = f.step(q, "extend", 0, "ok", "window_size", "1")
	f.step(q, "handover", 2, "invalid_quantity")
	q = f.step(q, "handover", 1, "ok")
	q = f.step(q, "extend", 0, "ok", "window_size", "4")
	if q.Fields["window_left"] != "2" {
		t.Fatal(q)
	}
	q = f.step(q, "handover", 2, "ok")
	f.step(q, "sign", 0, "ok")
}

func TestPlatformSystemFailureReview(t *testing.T) {
	f := platformCase{t: t}
	q := f.step(f.create("ci-quality", 40), "inspect", 0, "ok", "failed", "2")
	f.step(q, "escalate", 0, "invalid_fields", "blocking", "3")
	q = f.step(q, "escalate", 0, "ok", "blocking", "1")
	f.step(q, "sign", 0, "state_conflict")
	q = f.step(q, "rework", 0, "ok")
	q = f.step(q, "reinspect", 0, "ok", "failed", "1")
	q = f.step(q, "escalate", 0, "ok", "blocking", "0")
	q = f.step(q, "sign", 0, "ok")
	if q.State != "waiver" || q.Fields["waived"] != "1" || q.Fields["passed"] != "39" {
		t.Fatal(q)
	}
	a := f.step(f.create("iot-firmware", 12), "allocate", 0, "ok", "pilot_size", "4")
	a = f.step(a, "inspect", 0, "ok", "failures", "2")
	a = f.step(a, "rework", 0, "ok")
	f.step(a, "resolve", 3, "invalid_quantity")
	a = f.step(a, "resolve", 2, "ok")
	a = f.step(a, "handover", 0, "ok")
	f.step(a, "reinspect", 0, "invalid_fields", "residual", "3")
	a = f.step(a, "reinspect", 0, "ok", "residual", "0")
	a = f.step(a, "extend", 0, "ok")
	if a.Fields["covered"] != "12" {
		t.Fatal(a)
	}
	f.step(a, "sign", 0, "ok")
	s := f.create("kernel-load", 2, "rounds", "3")
	s = f.step(s, "assign", 0, "ok", "interval", "4")
	s = f.step(s, "inspect", 0, "ok", "outliers", "4")
	s = f.step(s, "escalate", 0, "ok")
	f.step(s, "resolve", 0, "state_conflict", "finding", "短时波动")
	s = f.step(s, "assign", 0, "ok", "relief", "错峰")
	s = f.step(s, "resolve", 2, "ok")
	f.step(s, "followup", 0, "state_conflict")
	s = f.step(s, "resolve", 2, "ok")
	s = f.step(s, "followup", 0, "ok")
	f.step(s, "sign", 0, "ok")
}

func TestPlatformSystemObservationRecheck(t *testing.T) {
	f := platformCase{t: t}
	sample := func(id string) Record {
		a := f.create(id, 2, "rounds", "3")
		a = f.step(a, "assign", 0, "ok", "interval", "10")
		return f.step(a, "inspect", 0, "ok", "outliers", "0")
	}
	a := sample("kernel-power")
	a = f.step(a, "inspect", 0, "ok", "watts", "100", "budget_wh", "1")
	if a.Fields["excess_ws"] != "2400" {
		t.Fatal(a)
	}
	f.step(a, "sign", 0, "state_conflict")
	a = f.step(a, "rework", 0, "ok")
	f.w = resumePlatform(t, f.w)
	f.step(a, "sign", 0, "state_conflict")
	a = f.step(a, "inspect", 0, "ok", "watts", "60", "budget_wh", "1")
	if a.Fields["excess_ws"] != "0" || a.Fields["watt_seconds"] != "3600" {
		t.Fatal(a)
	}
	f.step(a, "sign", 0, "ok")

	b := sample("scheduler-idle")
	f.step(b, "followup", 0, "invalid_fields", "busy_seconds", "45", "idle_seconds", "16")
	b = f.step(b, "followup", 0, "ok", "busy_seconds", "45", "idle_seconds", "10")
	if b.Fields["unknown_seconds"] != "5" {
		t.Fatal(b)
	}
	f.step(b, "sign", 0, "state_conflict")
	b = f.step(b, "rework", 0, "ok")
	f.step(b, "sign", 0, "state_conflict")
	b = f.step(b, "followup", 0, "ok", "busy_seconds", "45", "idle_seconds", "15")
	if b.Fields["busy_pct"] != "75" {
		t.Fatal(b)
	}
	f.step(b, "sign", 0, "ok")
}
