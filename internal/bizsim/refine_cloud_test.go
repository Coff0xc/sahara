package bizsim

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

func restartCloud(t *testing.T, w Workspace) Workspace {
	t.Helper()
	raw, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	var restored Workspace
	if err = json.Unmarshal(raw, &restored); err != nil || !restored.Restore() {
		t.Fatalf("restore: %v", err)
	}
	return restored
}

func TestCloudStorageHoldAndLegacy(t *testing.T) {
	for _, id := range []string{"docker-disk-usage", "docker-volumes", "objectstore-bucket", "kubeops-volume-usage"} {
		t.Run(id, func(t *testing.T) {
			f := platformCase{t: t}
			r := f.create(id, 10, "pool", "甲池")
			r = f.step(r, "allocate", 0, "ok")
			r = f.step(r, "checkin", 0, "ok")
			r = f.step(r, "stock", 6, "ok")
			if slices.Contains(r.NextActions, "extend") != (id != "docker-disk-usage") {
				t.Fatal("retention offered on wrong resource", r)
			}
			if id != "docker-disk-usage" {
				r = f.step(r, "extend", 4, "ok")
				f.step(r, "clean", 3, "invalid_quantity")
				r = f.step(r, "rework", 4, "ok")
			}
			f.step(r, "checkout", 5, "invalid_quantity")
			r = f.step(r, "checkout", 4, "ok")
			f.w = restartCloud(t, f.w)
			f.step(r, "checkout", 1, "state_conflict")
			r = f.step(r, "clean", 6, "ok")
			r = f.step(r, "checkout", 6, "ok")
			if r.State != "released" || r.Fields["capacity"] != r.Fields["available"] {
				t.Fatal(r)
			}
		})
	}
	// Persist a pre-upgrade partially returned lease with no version or
	// extension fields. The old remaining counter is authoritative.
	f := platformCase{t: t}
	r := f.create("objectstore-bucket", 7, "pool", "甲池")
	r = f.step(r, "allocate", 0, "ok")
	r = f.step(r, "checkin", 0, "ok")
	r = f.step(r, "checkout", 2, "ok")
	for _, rec := range f.w.Receipts {
		row := rec.Record
		row.FlowVersion = 0
		for _, key := range []string{"stored", "pinned", "free_space", "reclaimable"} {
			delete(row.Fields, key)
		}
		if row.State == "active" {
			row.NextActions = []string{"checkout"}
		}
	}
	f.w = restartCloud(t, f.w)
	f.step(r, "stock", 1, "state_conflict")
	r = f.step(r, "checkout", 5, "ok")
	if r.FlowVersion != 0 || r.Fields["processed"] != "7" || r.Fields["available"] != "4096" {
		t.Fatal(r)
	}
}

func TestCloudPoolConflicts(t *testing.T) {
	f := platformCase{t: t}
	hold := func(id string, qty int) Record {
		return f.step(f.create(id, qty, "pool", "甲池"), "allocate", 0, "ok")
	}
	const id = "vm-virtual-switches"
	a := f.step(hold(id, 10), "assign", 0, "ok", "slot_start", "8")
	a = f.step(a, "checkin", 0, "ok")
	b := hold(id, 5)
	f.step(b, "assign", 0, "capacity_exceeded", "slot_start", "13")
	a = f.step(a, "checkout", 5, "ok")
	f.w = restartCloud(t, f.w)
	if a.Fields["slot_end"] != "12" {
		t.Fatal(a)
	}
	f.step(b, "assign", 0, "ok", "slot_start", "13")

	const window = "kubeops-disruption"
	a = f.step(hold(window, 2), "assign", 0, "ok", "begin", "5", "duration", "4")
	b = hold(window, 2)
	f.step(b, "assign", 0, "capacity_exceeded", "begin", "8", "duration", "2")
	c := f.create(window, 1, "pool", "甲池")
	f.step(c, "allocate", 0, "capacity_exceeded")
	a = f.step(a, "checkin", 0, "ok")
	a = f.step(a, "checkout", 1, "ok")
	f.step(c, "allocate", 0, "ok")
	f.step(b, "assign", 0, "capacity_exceeded", "begin", "6", "duration", "1")
	f.step(a, "checkout", 1, "ok")
	f.step(b, "assign", 0, "ok", "begin", "6", "duration", "1")

	const health = "cloud-load-balancers"
	failed := func(q int, failed string) Record {
		return f.step(f.create(health, q), "inspect", 0, "ok", "failed", failed)
	}
	a = f.step(failed(10, "10"), "assign", 10, "ok")
	b = failed(5, "5")
	f.step(b, "assign", 3, "capacity_exceeded")
	f.step(a, "sign", 0, "state_conflict")
	a = f.step(a, "handover", 0, "ok")
	f.step(b, "assign", 3, "ok")
	a = f.step(a, "reinspect", 0, "ok", "failed", "0")
	f.step(a, "sign", 0, "ok")
}

func TestCloudRecountAndSampling(t *testing.T) {
	f := platformCase{t: t}
	r := f.create("middleware-transactions", 10)
	r = f.step(r, "inspect", 0, "ok", "failed", "6")
	r = f.step(r, "assign", 0, "ok", "absent", "2")
	f.step(r, "stock", 3, "invalid_fields")
	r = f.step(r, "stock", 2, "ok")
	f.step(r, "handover", 0, "state_conflict")
	r = f.step(r, "clean", 4, "ok")
	r = f.step(r, "handover", 0, "ok")
	r = f.step(r, "reinspect", 0, "ok", "failed", "0")
	f.step(r, "sign", 0, "ok")

	r = f.create("observability-traces", 4, "rounds", "3")
	r = f.step(r, "assign", 0, "ok", "interval", "5")
	r = f.step(r, "inspect", 0, "ok", "outliers", "5")
	r = f.step(r, "escalate", 0, "ok")
	r = f.step(r, "rework", 0, "ok", "lost", "5")
	r = f.step(r, "stock", 0, "ok", "replacement_samples", "3")
	f.w = restartCloud(t, f.w)
	f.step(r, "handover", 0, "state_conflict", "still_bad", "0")
	f.step(r, "stock", 0, "invalid_quantity", "replacement_samples", "3")
	r = f.step(r, "stock", 0, "ok", "replacement_samples", "2")
	r = f.step(r, "handover", 0, "ok", "still_bad", "0")
	if r.Fields["normal"] != "12" || !slices.Equal(r.NextActions, []string{"sign"}) {
		t.Fatal(r)
	}
	f.step(r, "sign", 0, "ok")
}

func TestCloudUsageAndReplay(t *testing.T) {
	f := platformCase{t: t}
	activate := func(id string) Record {
		r := f.create(id, 8, "pool", "甲池")
		r = f.step(r, "allocate", 0, "ok")
		return f.step(r, "checkin", 0, "ok")
	}
	a := activate("cloudops-commitment")
	a = f.step(a, "checkout", 5, "ok")
	a = f.step(a, "inspect", 0, "ok", "metered", "2")
	a = f.step(a, "sign", 0, "ok")
	f.step(a, "inspect", 0, "invalid_fields", "metered", "2")
	a = f.step(a, "inspect", 0, "ok", "metered", "1")
	a = f.step(a, "sign", 0, "ok")
	if slices.Contains(a.NextActions, "inspect") || a.Fields["usage_total"] != "3" {
		t.Fatal(a)
	}
	a = activate("cloud-compute-instances")
	a = f.step(a, "inspect", 0, "ok", "hours", "4")
	if a.Fields["unbilled"] != "32" {
		t.Fatal(a)
	}
	a = activate("middleware-pools")
	cmd := Command{Resource: a.Resource, ID: a.ID, Revision: a.Revision, Action: "assign", Quantity: 5, RequestID: "grant-once"}
	first := f.w.Apply(Scene{}, time.Time{}, cmd)
	f.w = restartCloud(t, f.w)
	again := f.w.Apply(Scene{}, time.Time{}, cmd)
	if first.Status != 200 || !again.Replayed || again.Record == nil || again.Record.Fields["granted"] != "5" {
		t.Fatal(first, again)
	}
	a = *again.Record
	f.step(a, "checkout", 4, "invalid_quantity")
	a = f.step(a, "handover", 2, "ok")
	a = f.step(a, "checkout", 5, "ok")
	a = f.step(a, "exception", 2, "ok")
	a = f.step(a, "handover", 2, "ok")
	if a.Fields["granted"] != "3" || a.Fields["backed_up"] != "0" || slices.Contains(a.NextActions, "checkout") {
		t.Fatal(a)
	}
	a = f.step(a, "handover", 3, "ok")
	f.step(a, "checkout", 3, "ok")
	a = activate("kubeops-allocatable")
	a = f.step(a, "inspect", 0, "ok", "protected", "3")
	f.step(a, "assign", 6, "invalid_quantity")
	a = f.step(a, "assign", 5, "ok")
	f.step(a, "inspect", 0, "invalid_quantity", "protected", "4")
}

func TestCloudFailureRecovery(t *testing.T) {
	f := platformCase{t: t}
	failed := func(id string) Record { return f.step(f.create(id, 6), "inspect", 0, "ok", "failed", "3") }
	a := f.step(failed("docker-health-checks"), "followup", 0, "ok")
	for _, n := range []string{"0", "1", "0"} {
		a = f.step(a, "followup", 0, "ok", "unstable", n)
	}
	f.step(a, "sign", 0, "state_conflict")
	a = f.step(a, "followup", 0, "ok", "unstable", "0")
	a = f.step(a, "sign", 0, "ok")
	if a.Fields["passed"] != "6" || a.Fields["windows"] != "4" {
		t.Fatal(a)
	}

	a = f.step(failed("mesh-proxies"), "assign", 0, "ok", "unlisted", "2")
	f.step(a, "checkin", 2, "invalid_quantity")
	a = f.step(a, "stock", 2, "ok")
	if a.Fields["ready_total"] != "3" {
		t.Fatal("registration marked ready", a)
	}
	f.step(a, "handover", 0, "state_conflict")
	a = f.step(a, "checkin", 3, "ok")
	a = f.step(a, "handover", 0, "ok")
	a = f.step(a, "reinspect", 0, "ok", "failed", "0")
	f.step(a, "sign", 0, "ok")

	a = f.step(failed("mesh-outcomes"), "followup", 0, "ok", "pending_replies", "3")
	a = f.step(a, "handover", 0, "ok", "arrived", "3", "duplicate_replies", "1")
	if a.Fields["failed"] != "1" || a.Fields["passed"] != "5" {
		t.Fatal(a)
	}
	f.step(a, "sign", 0, "state_conflict")
	a = f.step(a, "followup", 0, "ok", "pending_replies", "1")
	a = f.step(a, "handover", 0, "ok", "arrived", "1", "duplicate_replies", "0")
	f.step(a, "sign", 0, "ok")

	a = f.step(failed("objectstore-integrity"), "stock", 2, "ok")
	f.step(a, "handover", 0, "state_conflict")
	f.step(a, "stock", 2, "invalid_quantity")
	a = f.step(a, "stock", 1, "ok")
	a = f.step(a, "handover", 0, "ok")
	a = f.step(a, "reinspect", 0, "ok", "failed", "0")
	f.step(a, "sign", 0, "ok")
}
