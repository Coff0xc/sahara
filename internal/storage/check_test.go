package storage

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestStoragePressureAndMeasuredQueueChanges(t *testing.T) {
	opts := sampleOptions(t)
	cfg := opts.Settings["state"]
	cfg.MaxEvents = 10
	opts.Settings["state"] = cfg
	qPath := filepath.Join(opts.Root, "outbox.db")
	dbPath := filepath.Join(opts.Root, "control.db")
	q, err := delivery.OpenOutbox(t.Context(), qPath, cfg.SpoolLimit)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), dbPath, cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	first, err := inspect(t.Context(), opts, now)
	if err != nil || !first.Complete || first.MAC == "" {
		t.Fatal("first sample", err)
	}
	policy := Thresholds{WarnPercent: 80, CriticalPercent: 95, WarnDays: 7, QueueAge: 15 * time.Minute}
	if err := policy.Validate(); err != nil {
		t.Fatal(err)
	}
	if result := Assess(first, opts, policy); result.State != "ok" {
		t.Fatalf("unexpected initial findings %+v", result.Findings)
	}
	opts.Baseline = filepath.Join(privateDir(t), "baseline.json")
	raw, err := json.Marshal(first)
	if err != nil || privatefile.WriteExclusive(opts.Baseline, raw) != nil {
		t.Fatal("baseline")
	}
	db, err = store.Open(t.Context(), dbPath, cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.DB.Exec(`
        INSERT INTO sessions VALUES('s','n','k','peer','http',1,1,0,'state',0,'class','[]','dir','canary','[]','','');
        WITH RECURSIVE obs(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM obs WHERE n<8)
        INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response) SELECT printf('observation-%03d',n),'s',n,1,'demo','GET','[]','state',0,'{}' FROM obs;`)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	q, err = delivery.OpenOutbox(t.Context(), qPath, cfg.SpoolLimit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.DB.Exec("UPDATE outbox_recovery SET capacity_refusals=2"); err != nil {
		t.Fatal(err)
	}
	if err := q.Close(); err != nil {
		t.Fatal(err)
	}
	report, err := inspect(t.Context(), opts, now.Add(24*time.Hour))
	if err != nil || report.Trend == nil {
		t.Fatal("trend unavailable", err)
	}
	if report.Trend.DaysToCapacity["state/control/events"] != 0.25 || report.Trend.QueueRefusals["state/http_outbox"] != 2 {
		t.Fatalf("wrong projections %+v", report.Trend)
	}
	check := Assess(report, opts, policy)
	var metrics bytes.Buffer
	if err := check.Prometheus(&metrics); err != nil {
		t.Fatal(err)
	}
	if check.State != "critical" {
		t.Fatalf("missed alert %+v", check.Findings)
	}
	for _, name := range []string{"quota_pressure", "quota_exhaustion_projected", "new_refusals"} {
		if !strings.Contains(metrics.String(), name) {
			t.Fatalf("missing %s", name)
		}
	}
	for _, d := range first.Domains {
		if d.Statistics == nil {
			continue
		}
		if d.Kind == "http_outbox" {
			d.Statistics.Counters["tracked_since_unix"]--
		}
		if d.Kind == "control" {
			b := d.Statistics.Buckets["events"]
			*b.Capacity = 20
		}
	}
	report.Trend.compareDomains(first.Domains, report.Domains)
	if len(report.Trend.DaysToCapacity) != 0 || len(report.Trend.QueueRefusals) != 0 {
		t.Fatal("capacity or queue epoch change projected")
	}
}

func TestStorageThresholdValidation(t *testing.T) {
	for _, p := range []Thresholds{
		{}, {WarnPercent: 80, CriticalPercent: 80, WarnDays: 7, QueueAge: time.Hour},
		{WarnPercent: 80, CriticalPercent: 95, WarnDays: 7, QueueAge: time.Millisecond},
		{WarnPercent: 80, CriticalPercent: 95, WarnDays: 7, QueueAge: time.Hour, MinFreeMiB: -1},
	} {
		if p.Validate() == nil {
			t.Fatal("invalid threshold accepted")
		}
	}
}
