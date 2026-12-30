package bizsim

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDataPools(t *testing.T) {
	f := platformCase{t: t}
	held := func(pool string) Record {
		return f.step(f.create("accelerator-bandwidth", 8, "pool", pool), "allocate", 0, "ok")
	}
	a := f.step(held("甲池"), "extend", 0, "ok", "route", "环路甲")
	b := held("乙池")
	f.step(b, "extend", 0, "capacity_exceeded", "route", "环路甲")
	a = f.step(a, "checkin", 0, "ok")
	a = f.step(a, "handover", 0, "ok")
	a = f.step(a, "checkout", 7, "ok")
	if a.Fields["protected"] != "1" || a.Fields["path_role"] != "备路" {
		t.Fatal(a)
	}
	f.step(b, "extend", 0, "capacity_exceeded", "route", "环路甲")
	f.step(a, "checkout", 1, "ok")
	f.step(b, "extend", 0, "ok", "route", "环路甲")

	d := f.create("database-storage", 10, "pool", "甲池")
	d = f.step(d, "allocate", 0, "ok")
	d = f.step(d, "checkin", 0, "ok")
	d = f.step(d, "stock", 0, "ok", "occupied", "8")
	d = f.step(d, "clean", 0, "ok", "freed", "5")
	f.step(d, "clean", 0, "invalid_quantity", "freed", "4")
	f.step(d, "checkout", 3, "invalid_quantity")
	d = f.step(d, "sign", 0, "ok")
	d = f.step(d, "checkout", 7, "ok")
	if d.Fields["idle"] != "0" || slices.Contains(d.NextActions, "checkout") {
		t.Fatal(d)
	}
	d = f.step(d, "clean", 0, "ok", "freed", "3")
	d = f.step(d, "sign", 0, "ok")
	f.step(d, "checkout", 3, "ok")

	ups := f.create("datacenter-ups", 20, "pool", "甲池")
	ups = f.step(ups, "allocate", 0, "ok")
	ups = f.step(ups, "inspect", 0, "ok", "energy", "2", "minutes", "10")
	if ups.Fields["shortfall"] != "2" || slices.Contains(ups.NextActions, "checkin") {
		t.Fatal(ups)
	}
	ups = f.step(ups, "rework", 0, "ok", "added", "2")
	f.step(ups, "checkin", 0, "ok")
}

func TestDataBatchResume(t *testing.T) {
	f := platformCase{t: t}
	a := f.create("compute-job-queue", 7, "shift", "早班")
	a = f.step(a, "assign", 0, "ok", "lane", "甲线")
	a = f.step(a, "allocate", 0, "ok", "cost", "3", "budget", "7")
	a = f.step(a, "depart", 0, "ok")
	f.step(a, "handover", 3, "invalid_quantity")
	a = f.step(a, "handover", 2, "ok")
	a = f.step(a, "exception", 0, "ok", "delay", "资源不足")
	a = f.step(a, "extend", 0, "ok", "increase", "8")
	data, err := json.Marshal(f.w)
	var restored Workspace
	if err != nil || json.Unmarshal(data, &restored) != nil || !restored.Restore() {
		t.Fatal("restore failed")
	}
	f.w = restored
	a = f.step(a, "resolve", 0, "ok")
	a = f.step(a, "handover", 5, "ok")
	if a.Fields["output"] != "21" || a.Fields["remaining"] != "0" {
		t.Fatal(a)
	}
	f.step(a, "sign", 0, "ok")

	m := f.create("messaging-ack", 5)
	m = f.step(m, "assign", 0, "ok", "order", "顺序")
	m = f.step(m, "ship", 3, "ok")
	f.step(m, "sign", 0, "invalid_fields", "ack", "4")
	m = f.step(m, "sign", 0, "ok", "ack", "2")
	m = f.step(m, "ship", 2, "ok")
	f.step(m, "inspect", 0, "invalid_fields", "missing", "4")
	m = f.step(m, "inspect", 0, "ok", "missing", "3")
	m = f.step(m, "rework", 0, "ok")
	m = f.step(m, "handover", 0, "ok", "recovered", "2")
	f.step(m, "reinspect", 0, "invalid_fields", "missing", "2")
	m = f.step(m, "reinspect", 0, "ok", "missing", "0")
	f.step(m, "sign", 0, "ok")
}

func TestDataSampling(t *testing.T) {
	f := platformCase{t: t}
	s := f.create("inference-cache", 5, "rounds", "2")
	s = f.step(s, "assign", 0, "ok", "interval", "2")
	s = f.step(s, "checkin", 0, "ok", "miss", "2", "lost", "3", "tokens", "8")
	f.step(s, "sign", 0, "state_conflict")
	f.step(s, "reinspect", 0, "invalid_fields", "resampled", "2", "extra_miss", "3")
	s = f.step(s, "reinspect", 0, "ok", "resampled", "3", "extra_miss", "1")
	if s.Fields["hit_bp"] != "7000" || s.Fields["saved"] != "56" {
		t.Fatal(s)
	}
	f.step(s, "sign", 0, "ok")
	d := f.create("mlops-drift", 10, "rounds", "2")
	d = f.step(d, "assign", 0, "ok", "interval", "3")
	d = f.step(d, "checkin", 0, "ok", "reference", "10", "current", "13", "tolerance", "10")
	f.step(d, "sign", 0, "state_conflict")
	d = f.step(d, "reinspect", 0, "ok", "current", "8")
	if d.Fields["distance"] != "1000" {
		t.Fatal(d)
	}
	f.step(d, "sign", 0, "ok")
}

func TestDataAdjudicationAndBackup(t *testing.T) {
	f := platformCase{t: t}
	a := f.create("aiasset-annotation-batches", 8)
	a = f.step(a, "inspect", 0, "ok", "failed", "4")
	a = f.step(a, "escalate", 0, "ok")
	a = f.step(a, "inspect", 0, "ok", "accepted_count", "1", "rejected_count", "1")
	f.step(a, "inspect", 0, "invalid_fields", "accepted_count", "2", "rejected_count", "1")
	a = f.step(a, "inspect", 0, "ok", "accepted_count", "2", "rejected_count", "0")
	a = f.step(a, "resolve", 0, "ok")
	if a.Fields["failed"] != "1" || a.Fields["passed"] != "7" {
		t.Fatal(a)
	}
	a = f.step(a, "rework", 0, "ok")
	a = f.step(a, "reinspect", 0, "ok", "failed", "0")
	f.step(a, "sign", 0, "ok")

	b := f.create("backup-database", 3)
	b = f.step(b, "allocate", 0, "ok", "copies", "2", "retention_days", "14")
	b = f.step(b, "stock", 3, "ok")
	b = f.step(b, "inspect", 0, "ok", "absent", "2")
	f.step(b, "sign", 0, "state_conflict")
	b = f.step(b, "rework", 0, "ok", "recovered", "2")
	b = f.step(b, "sign", 0, "ok")
	list := f.w.Apply(Scene{}, time.Time{}, Command{Resource: "backup-checks", Action: "list"})
	for _, r := range list.Records {
		if r.Fields["source_id"] != b.ID {
			continue
		}
		r = f.step(r, "inspect", 0, "ok", "failed", "2")
		r = f.step(r, "followup", 0, "ok", "readable", "1")
		if r.Fields["failed"] != "1" || slices.Contains(r.NextActions, "followup") {
			t.Fatal(r)
		}
		return
	}
	t.Fatal("verified manifest did not reach the linked checks")
}

func TestDataLegacyLease(t *testing.T) {
	f := platformCase{t: t}
	r := f.create("database-storage", 8, "pool", "甲池")
	r = f.step(r, "allocate", 0, "ok")
	r = f.step(r, "checkin", 0, "ok")
	r = f.step(r, "checkout", 3, "ok")
	data, _ := json.Marshal(f.w)
	var legacy Workspace
	if json.Unmarshal(data, &legacy) != nil {
		t.Fatal("decode")
	}
	for _, receipt := range legacy.Receipts {
		receipt.Record.FlowVersion = 0
		receipt.Record.Fields = mapWithoutDataPool(receipt.Record.Fields)
	}
	if !legacy.Restore() {
		t.Fatal("restore")
	}
	f.w = legacy
	f.step(r, "stock", 0, "state_conflict", "occupied", "2")
	r = f.step(r, "checkout", 5, "ok")
	if r.FlowVersion != 0 || r.State != "released" || r.Fields["processed"] != "8" {
		t.Fatal(r)
	}
}

func mapWithoutDataPool(fields map[string]string) map[string]string {
	for _, key := range []string{"busy", "idle", "pending_free"} {
		delete(fields, key)
	}
	return fields
}

// Each string is an ordinary form action followed by key/value pairs.
// A leading ! marks a rejected form, which leaves the current revision intact.
func dataForms(f *platformCase, r Record, steps []string) Record {
	f.t.Helper()
	for _, line := range steps {
		parts := strings.Fields(line)
		code := "ok"
		if strings.HasPrefix(parts[0], "!") {
			code = "invalid_fields"
			parts[0] = parts[0][1:]
		}
		r = f.step(r, parts[0], 0, code, parts[1:]...)
	}
	return r
}

func TestDataLatencyRecovery(t *testing.T) {
	for id, forms := range map[string][]string{
		"accelerator-latency":          {"assign affected 2", "handover circuit 甲环", "!resolve reachable 1", "rework", "handover circuit 乙环", "resolve reachable 2"},
		"compute-collective-benchmark": {"assign width 2", "checkin joined 1", "!checkin joined 2", "checkin joined 1", "resolve"},
		"database-replicas":            {"assign lag 2", "stock incoming 2 applied 1", "!stock incoming 0 applied 4", "stock incoming 0 applied 3", "resolve"},
		"database-slow":                {"!assign execution 5 wait_ms 1", "assign execution 4999 wait_ms 1", "escalate", "!clean saved_ms 2", "clean saved_ms 1"},
		"aiasset-inference-latency":    {"assign cold_count 2", "!resolve primed 1", "resolve primed 2"},
		"inference-first-response":     {"assign queue_ms 1 prefill_ms 2", "!resolve cut_wait 2 cut_work 0", "resolve cut_wait 1 cut_work 0"},
		"inference-queue":              {"assign parallel 1", "!extend extra 2", "extend extra 1", "depart", "resolve"},
		"messaging-latency":            {"assign late_count 2", "ship sent 1", "!sign acknowledged 2", "sign acknowledged 1", "ship sent 1", "sign acknowledged 1", "resolve"},
		"streaming-watermark":          {"assign grace_sec 1", "rework late_groups 2", "!handover rebuilt 1", "handover rebuilt 2"},
		"warehouse-freshness":          {"assign missing_batches 2", "stock received 2", "inspect", "rework duplicates 1", "!stock received 2", "stock received 1", "inspect", "resolve total_batches 2"},
	} {
		t.Run(id, func(t *testing.T) {
			p, _ := Profile(id)
			f := platformCase{t: t}
			r := f.create(id, 2, "tier", p.Steps[0].Fields[0].Options[0])
			inspect, _ := p.step(&r, "inspect")
			r = f.step(r, "inspect", 0, "ok", "median", "1", "p95", strconv.Itoa(inspect.Fields[1].Max))
			r = dataForms(&f, r, forms)
			if r.State != "repeat" || !slices.Equal(r.NextActions, []string{"reinspect"}) {
				t.Fatal("bypassed retest", r)
			}
			r = f.step(r, "reinspect", 0, "ok", "median", "1", "p95", "1")
			r = f.step(r, "sign", 0, "ok")
			if r.State != "closed" || r.Fields["available"] != strconv.Itoa(p.Capacity) {
				t.Fatal(r)
			}
		})
	}
}

func TestDataResourceLimits(t *testing.T) {
	for id, forms := range map[string][]string{
		"cache-clients":         {"stock occupied 1", "depart", "!clean closed 2", "clean closed 1", "resolve"},
		"database-connections":  {"stock occupied 2", "assign bound 1", "!clean freed 2", "sign finished 1", "clean freed 2"},
		"messaging-publishers":  {"stock occupied 1", "ship per_sender 2", "!sign acks 3", "sign acks 2", "resolve"},
		"inference-kv-capacity": {"stock occupied 1", "!extend prefix_blocks 2 suffix_blocks 1", "extend prefix_blocks 1 suffix_blocks 1", "handover", "clean freed 1"},
		"cache-traffic":         {"exception backlog_mb 1", "handover duration 4", "resolve"},
		"compute-power-budget":  {"inspect draw 1", "assign energy_cap 3", "!stock hours 4", "stock hours 3", "resolve drop 1"},
		"datacenter-power":      {"allocate headroom 1", "inspect draw 1", "resolve drop 1", "rework"},
	} {
		t.Run(id, func(t *testing.T) {
			f := platformCase{t: t}
			r := f.create(id, 2, "pool", "甲池")
			r = f.step(r, "allocate", 0, "ok")
			r = f.step(r, "checkin", 0, "ok")
			r = dataForms(&f, r, forms)
			r = f.step(r, "checkout", 2, "ok")
			if r.State != "released" || r.Fields["remaining"] != "0" {
				t.Fatal(r)
			}
		})
	}
}
