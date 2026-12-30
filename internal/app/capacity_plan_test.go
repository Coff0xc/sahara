package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
)

func checkCapacityPlan(t *testing.T, decision, line string) capacityReport {
	t.Helper()
	var out, diag bytes.Buffer
	args := append([]string{"capacity-plan", "--json"}, strings.Fields(line)...)
	err := Run(t.Context(), args, &out, &diag)
	if (decision == "within_model") != (err == nil) || err != nil && !errors.Is(err, errCapacityUnmet) || diag.Len() != 0 {
		t.Fatalf("unexpected capacity outcome %s %v", line, err)
	}
	var r capacityReport
	decoder := json.NewDecoder(bytes.NewReader(out.Bytes()))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&r); err != nil || r.Format != "sahara-capacity-plan-v1" || r.Decision != decision || r.ProductionVerified || len(r.Notes) == 0 || len(r.Formula) == 0 || decoder.Decode(&struct{}{}) != io.EOF {
		t.Fatalf("bad report %v %s", err, out.String())
	}
	for _, q := range r.Quotas {
		if r.Changes[q.Setting] > q.Maximum {
			t.Fatal("unsupported suggestion")
		}
	}
	return r
}

func TestCapacityPlanShared(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("TRAP_MAX_EVENTS", "bad")
	t.Setenv("TRAP_CONTROL_URL", "https://private.invalid")
	const line = "--sensor 60,10,2048,1024 --offline 30m --cleanup-lag 1h --retention-days 1 --disk-mib 1024 --drain-in 30m --backups 2"
	r := checkCapacityPlan(t, "within_model", line)
	l := r.Lanes[0]
	if l.Base != 1440 || l.Lag != 60 || l.Backlog != 40 || l.Peak != 1550 || *r.Drain != 80 || *r.Control != 3174400 || *r.Queue != 40960 || r.BackupCopies != 4 || len(r.Volumes) != 1 || r.Volumes[0].Minimum != 272 || *r.Volumes[0].Peak != 15912960 {
		t.Fatalf("incorrect shared forecast %+v", r)
	}
	var text bytes.Buffer
	if err := runCapacityPlan(strings.Fields(line), &text); err != nil || !strings.Contains(text.String(), "至少 272 MiB") || strings.Contains(text.String(), "private.invalid") {
		t.Fatal("human readable summary")
	}
	if files, err := os.ReadDir("."); err != nil || len(files) != 0 {
		t.Fatal("planner wrote files")
	}
	if err := runCapacityPlan([]string{"--help"}, &text); err != nil || !strings.Contains(text.String(), "--archive-required") {
		t.Fatal("help")
	}
}

func TestCapacityPlanSplitPools(t *testing.T) {
	r := checkCapacityPlan(t, "within_model", "--layout split --nodes 2 --replicas 1 --backups 3 --disk-mib 500 --node-disk-mib 500 --replica-disk-mib 500 --backup-disk-mib 500 --control-base-mib 1 --node-base-mib 2 --offline 1s --cleanup-lag 1m --retention-days 1 --sensor 1,1,10,11 --terminal 2,2,20,22 --ssh-lifecycle 3,3,30,33 --agent 4,4,40,44 --spool-limit 10 --max-events 300 --ssh-max-events 240 --ssh-per-node 120")
	if len(r.Volumes) != 4 || len(r.Lanes) != 4 || r.Lanes[1].Outbox != "terminal-outbox.db" || r.Lanes[2].Outbox != r.Lanes[1].Outbox {
		t.Fatal("wrong topology")
	}
	for i, n := range []uint64{16000 + capacityMiB, 440 + capacityMiB*2, 16000 + capacityMiB, 5 * (16000 + capacityMiB)} {
		if *r.Volumes[i].Peak != n {
			t.Fatal("volume mismatch", r.Volumes[i])
		}
	}
	want := map[string]uint64{"ordinary": 164, "agent_events": 212, "ssh_lifecycle": 160, "ssh_per_node": 80, "sensor_queue": 2, "terminal_queue": 3, "ssh-lifecycle_queue": 4, "agent_queue": 5, "registered_nodes": 2}
	for _, q := range r.Quotas {
		if want[q.Scope] != q.Required {
			t.Fatal("wrong pool", q)
		}
		delete(want, q.Scope)
	}
	if len(want) != 0 {
		t.Fatal("missing quota", want)
	}
	const small = "--sensor 0,1,1,1 --offline 1s --min-free-mib 0 --control-min-free-mib 0 --disk-mib 1"
	blocked := checkCapacityPlan(t, "blocked", small+" --layout split --node-disk-mib 1")
	if blocked.Volumes[0].State != "within_model" || blocked.Volumes[1].State != "blocked" || blocked.Volumes[1].Reserve != 64 || blocked.Volumes[1].Minimum != 65 {
		t.Fatal("node's default operational reserve not included")
	}
	nodeFloor := checkCapacityPlan(t, "within_model", small+" --layout split --node-disk-mib 1 --node-min-free-mib 0")
	if nodeFloor.Options.NodeFloor != 0 || nodeFloor.Volumes[1].Reserve != 0 || nodeFloor.Volumes[1].State != "within_model" {
		t.Fatal("explicit configurable node reserve not honored")
	}
	shared := checkCapacityPlan(t, "blocked", small)
	if shared.Volumes[0].Reserve != 64 || shared.Volumes[0].Minimum != 65 {
		t.Fatal("shared volume ignored node reserve")
	}
	checkCapacityPlan(t, "within_model", small+" --node-min-free-mib 0")
}

func TestCapacityPlanFleetExample(t *testing.T) {
	missing := checkCapacityPlan(t, "unknown", "--offline 30m --disk-mib 4096 --sensor 60,10,?,?")
	if missing.Lanes[0].Backlog != 40 || missing.Control != nil || missing.Queue != nil {
		t.Fatal("unknown bytes")
	}
	r := checkCapacityPlan(t, "within_model", "--layout fleet --nodes 2 --sensor 60,10,2048,1024 --terminal 20,4,3072,1536 --ssh-lifecycle 12,3,2048,1024 --offline 30m --drain-in 15m --retention-days 7 --cleanup-lag 1h --control-base-mib 32 --node-base-mib 8 --disk-mib 4096 --node-disk-mib 1024 --replicas 1 --replica-disk-mib 4096 --backups 3 --backup-disk-mib 8192")
	if len(r.Volumes) != 4 || r.BackupCopies != 5 || r.Drain == nil || *r.Drain != 206 {
		t.Fatal("unexpected fleet result", capacityText(r.Drain))
	}
	for _, q := range r.Quotas {
		if strings.HasSuffix(q.Scope, "_queue") && (q.Setting != "fleet_fixed_per_lane" || q.Maximum != 10000) {
			t.Fatal("fleet configuration mismatch")
		}
	}
}

func TestCapacityPlanDecisions(t *testing.T) {
	const base = "--disk-mib 1024 --offline 1s "
	for _, tc := range []struct{ params, decision, code string }{
		{"--sensor 1,0,?,1", "unknown", "control_bytes_missing"},
		{"--agent 1,0,1,?", "unknown", "queue_bytes_missing"},
		{"--sensor 1,0,1,1 --archive-required", "unknown", "archive_schedule_missing"},
		{"--terminal 2,0,1,1", "unknown", "lifecycle_missing"},
		{"--sensor 1,0,1,1 --layout fleet --node-disk-mib 500", "unknown", "fleet_channel_missing"},
		{"--sensor 1,0,1,1 --layout split", "unknown", "volume_budget_missing"},
		{"--sensor 1,0,1,1 --replicas 1", "unknown", "volume_budget_missing"},
		{"--sensor 1,0,1,1 --backups 1 --backup-disk-mib ?", "unknown", "volume_budget_missing"},
		{"--sensor 0,8,1,1 --spool-limit 10", "adjust", "quota_warning"},
		{"--sensor 0,11,1,1 --spool-limit 10", "adjust", "quota_shortfall"},
		{"--sensor 0,100001,1,1", "blocked", "above_supported_max"},
		{"--sensor 0,1,1,1 --nodes 65", "blocked", "above_supported_max"},
		{"--sensor 100000,0,1,1", "blocked", "above_supported_max"},
		{"--sensor 0,1,1,1 --control-min-free-mib 1024", "blocked", "volume_shortfall"},
		{"--sensor 0,1,1,? --replicas 1 --replica-disk-mib 0", "blocked", "volume_shortfall"},
		{"--sensor 0,1,4294967297,1 --backups 1 --backup-disk-mib 50000", "blocked", "checkpoint_size_risk"},
	} {
		r := checkCapacityPlan(t, tc.decision, base+tc.params)
		found := false
		for _, i := range r.Findings {
			if i.Code == tc.code {
				found = true
			}
		}
		if !found {
			t.Fatal("missed reason", tc.code, r.Findings)
		}
	}
	r := checkCapacityPlan(t, "unknown", base+"--sensor 0,2,?,11")
	if r.Control != nil || r.Queue == nil || *r.Queue != 22 || r.Volumes[0].Peak != nil || r.Volumes[0].Partial != 22 {
		t.Fatal("invented byte estimate")
	}
	f := checkCapacityPlan(t, "blocked", base+"--layout fleet --node-disk-mib 1024 --sensor 0,1,1,1 --terminal 0,10001,1,1 --ssh-lifecycle 0,1,1,1")
	if f.Changes[quotaSpool] != 0 {
		t.Fatal("fleet device accepted environment override")
	}
	r = checkCapacityPlan(t, "within_model", base+"--terminal 1,0,1,1 --no-ssh-lifecycle --archive-required --cleanup-lag 48h")
	if !r.Options.LifecycleOff || r.Lanes[0].Lag != 48 {
		t.Fatal("missing conditional assumptions")
	}
}

func TestCapacityPlanLimits(t *testing.T) {
	const base = "--disk-mib 200000 --offline 1s "
	r := checkCapacityPlan(t, "adjust", base+"--sensor 0,51,1,1 --agent 0,61,1,1 --max-events 100 --spool-limit 10 --ssh-lifecycle 0,11,1,1 --ssh-max-events 3 --ssh-per-node 3")
	cfg := config.Defaults()
	if r.Changes[quotaEvents] != 153 || r.Changes[quotaSpool] != 77 || r.Changes[quotaLifecycle] != 28 || r.Changes[quotaLifeNode] != 28 {
		t.Fatal("incorrect suggestions", r.Changes)
	}
	cfg.MaxEvents = int(r.Changes[quotaEvents])
	cfg.SpoolLimit = int(r.Changes[quotaSpool])
	cfg.SSHLifecycleMaxEvents = int(r.Changes[quotaLifecycle])
	cfg.SSHLifecycleMaxEventsPerNode = int(r.Changes[quotaLifeNode])
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	checkCapacityPlan(t, "within_model", base+"--sensor 0,1,4294967296,1 --backups 1")
	impossible := checkCapacityPlan(t, "blocked", base+"--sensor 0,50001,1,1 --agent 0,5000001,1,1")
	if len(impossible.Changes) != 0 {
		t.Fatal("conflicting shared limit suggestions")
	}
	checkCapacityPlan(t, "adjust", base+"--sensor 0,1,4294967297,1 --backups 1")
	checkCapacityPlan(t, "within_model", base+"--nodes 64 --sensor 1,0,1,1 --retention-days 365 --max-nodes 64 --max-events 10000000 --spool-limit 100000 --backups 1000 --ssh-max-events 10000000 --ssh-per-node 10000000")
}

func TestCapacityPlanInvalidInputs(t *testing.T) {
	for _, line := range []string{"", "--sensor 1,1,1,1", "--offline 1m", "--offline 1m --sensor 1,1,1,1 --sensor 1,1,1,1",
		"--offline 0s --sensor 1,0,1,1", "--offline 1.1s --sensor 1,0,1,1", "--offline 8761h --sensor 1,0,1,1",
		"--offline 1m --sensor 1,1,1", "--offline 1m --sensor 0,0,1,1", "--offline 1m --sensor 1,1,0,1",
		"--offline 1m --sensor 1.2,0,1,1", "--offline 1m --sensor 1,2,-1,1", "--offline 1m --sensor 01,2,1,1",
		"--offline 1m --sensor 1,1,1,1 --unsupported private.invalid", "--offline 1m --sensor 1,1,1,1 --json --json"} {
		var b bytes.Buffer
		if err := runCapacityPlan(strings.Fields(line), &b); err == nil || b.Len() != 0 || strings.Contains(fmt.Sprint(err), "private.invalid") {
			t.Fatal("bad input", line)
		}
	}
	for _, extra := range []string{"--layout other", "--nodes 0", "--replicas 2", "--replica-disk-mib 5", "--backups 1001", "--backup-disk-mib 5", "--node-disk-mib 5", "--layout fleet --spool-limit 10", "--layout fleet --node-min-free-mib 64", "--min-free-mib 1099511627777", "--node-min-free-mib 2147483648", "--archive-required=false", "--cleanup-lag 1s", "--drain-in 0s", "--max-events 99", "--max-events 10000001", "--max-nodes 65", "--ssh-max-events 3 --ssh-per-node 4", "--ssh-per-node 2", "--spool-limit 9", "--spool-limit 100001", "--retention-days 366", "--retention-days 0"} {
		if err := runCapacityPlan(strings.Fields("--sensor 1,0,1,1 --offline 1m "+extra), io.Discard); err == nil || errors.Is(err, errCapacityUnmet) {
			t.Fatal("not rejected", extra)
		}
	}
	for _, line := range []string{"--sensor 9007199254740991,1,1,1", "--sensor 0,2,9007199254740991,1", "--sensor 1,0,1,1 --nodes 9007199254740991", "--sensor 0,1,1,1 --control-base-mib 9007199254740991", "--sensor 0,2,10000000000000,1 --backups 1000"} {
		var out bytes.Buffer
		if err := runCapacityPlan(strings.Fields("--offline 1m --json "+line), &out); !errors.Is(err, errCapacitySize) || out.Len() != 0 {
			t.Fatal("overflow", line, err)
		}
	}
	var c capacityMath
	if c.during(capacityExact, 3600) != capacityExact || c.failed {
		t.Fatal("lost exact integer boundary")
	}
	c.during(capacityExact, 365*86400)
	if !c.failed {
		t.Fatal("duration product overflow")
	}
}
