package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/swarm"
)

type planInput = enterprise.PlanReplay

func planFixture(t testing.TB) (planInput, time.Time, enterprise.LocalResources) {
	t.Helper()
	raw, err := os.ReadFile("plan.synthetic.json")
	if err != nil {
		t.Fatal(err)
	}
	var f planInput
	if err = enterprise.Decode(bytes.NewReader(raw), &f); err != nil {
		t.Fatal(err)
	}
	return f, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), enterprise.LocalResources{CPUs: 4, FreeMiB: 1024, DiskFloorMiB: 64}
}

func TestPlanDeterminismAndIsolation(t *testing.T) {
	f, now, local := planFixture(t)
	cfg := config.Defaults()
	cfg.MaxNodes = enterprise.PlanNodeLimit
	if cfg.Validate() != nil {
		t.Fatal("registration ceiling unavailable")
	}
	cfg.MaxNodes++
	if cfg.Validate() == nil {
		t.Fatal("registration ceiling does not match the station")
	}
	before, _ := json.Marshal(f)
	compile := func() enterprise.PlanPreview {
		t.Helper()
		p, err := enterprise.CompilePlan(f.Request, f.Directory, local, now)
		if err != nil || len(p.Blockers) > 0 || p.FieldAuthorized || len(p.PlanDigest) != 64 || len(p.InputDigest) != 64 {
			t.Fatal(p, err)
		}
		return p
	}
	first := compile()
	for range 2 {
		local.FreeMiB++
		now = now.Add(time.Hour)
		if p := compile(); !reflect.DeepEqual(first, p) {
			t.Fatal("same request changed", first, p)
		}
	}
	after, _ := json.Marshal(f)
	if !bytes.Equal(before, after) {
		t.Fatal("compiler modified input")
	}
	actions := map[string]int{}
	for _, v := range first.Changes {
		actions[v.Action]++
		if v.Asset == "customers" && !strings.HasSuffix(v.To, "/node-3/1/crm") {
			t.Fatal("dependency not respected", v)
		}
	}
	if !reflect.DeepEqual(actions, map[string]int{"add": 2, "keep": 1, "withdraw": 1, "move": 1}) {
		t.Fatal(first)
	}
	if len(first.Zones) != 3 {
		t.Fatal(first)
	}
	if first.Zones[0].Zone != "business" || first.Zones[0].Slots == nil || *first.Zones[0].Slots != (enterprise.SlotCost{Capacity: 8, Current: 1, Planned: 2}) {
		t.Fatal(first.Zones)
	}
	// Removing only the DMZ target must not alter any other region of the proposal.
	f.Request.Targets = f.Request.Targets[1:]
	other := compile()
	expected := slices.DeleteFunc(slices.Clone(first.Changes), func(v enterprise.PlanDelta) bool { return v.Zone == "dmz" })
	if !reflect.DeepEqual(expected, other.Changes) || other.PlanDigest == first.PlanDigest {
		t.Fatal(first, other)
	}
	// Omission is not a deletion, even for a position not present in the profile.
	f.Request.Withdraw = []string{}
	f.Request.Profile.Positions = f.Request.Profile.Positions[1:3]
	same := compile()
	var kept int
	for _, x := range same.Changes {
		if x.Zone == "office" && x.Action == "keep" {
			kept++
		}
	}
	if kept != 2 {
		t.Fatal(same)
	}
}

func TestPlanGapsAndRecovery(t *testing.T) {
	type mutate func(*planInput, *enterprise.LocalResources)
	cases := []struct {
		name, code string
		change     mutate
	}{
		{"expired", "authorization_window_invalid", func(f *planInput, _ *enterprise.LocalResources) {
			f.Request.Profile.Until = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		}},
		{"not_yet_valid", "authorization_window_invalid", func(f *planInput, _ *enterprise.LocalResources) {
			f.Request.Profile.From = f.Request.Profile.Until.Add(-time.Hour)
		}},
		{"approval", "approval_missing", func(f *planInput, _ *enterprise.LocalResources) { f.Request.Profile.Approval = "" }},
		{"missing_zone", "position_missing", func(f *planInput, _ *enterprise.LocalResources) {
			f.Request.Profile.Positions = f.Request.Profile.Positions[1:]
		}},
		{"zone_mismatch", "zone_mismatch", func(f *planInput, _ *enterprise.LocalResources) { f.Request.Profile.Positions[0].Zone = "business" }},
		{"cross_zone", "cross_zone_colocation", func(f *planInput, _ *enterprise.LocalResources) {
			f.Request.Targets[0].Requires = []string{"orders"}
			f.Request.Targets[0].With = "orders"
		}},
		{"cross_zone_pin", "suggestion_outside_scope", func(f *planInput, _ *enterprise.LocalResources) { f.Request.Targets[0].Suggested = "node-2" }},
		{"capability", "service_not_allowed_or_supported", func(f *planInput, _ *enterprise.LocalResources) {
			f.Request.Profile.Positions[0].Services = []string{"mail", "vpn"}
			f.Request.Profile.Positions[0].Capabilities = []string{"mail"}
		}},
		{"disjoint_capabilities", "capability_missing", func(f *planInput, _ *enterprise.LocalResources) {
			f.Request.Profile.Positions[0].Capabilities = []string{"mail"}
		}},
		{"revoked", "registration_unavailable", func(f *planInput, _ *enterprise.LocalResources) { f.Directory.Nodes[0].Revoked = true }},
		{"rotated", "registration_unavailable", func(f *planInput, _ *enterprise.LocalResources) { f.Request.Profile.Positions[0].Generation++ }},
		{"unapproved", "position_unapproved", func(f *planInput, _ *enterprise.LocalResources) { f.Request.Profile.Positions[0].Approval = "" }},
		{"over_capacity", "insufficient_slots", func(f *planInput, _ *enterprise.LocalResources) { f.Request.Profile.Positions[2].Slots = 1 }},
		{"over_limit", "invalid_capacity", func(f *planInput, _ *enterprise.LocalResources) {
			f.Request.Profile.Positions[2].Slots = swarm.MaxServices + 1
		}},
		{"forbidden_withdrawal", "withdrawal_unapproved", func(f *planInput, _ *enterprise.LocalResources) {
			f.Request.Profile.Positions = f.Request.Profile.Positions[:3]
		}},
		{"cross_zone_move", "migration_unapproved", func(f *planInput, _ *enterprise.LocalResources) { f.Request.Targets[1].Zone = "office" }},
		{"unhealthy_disk", "local_disk_insufficient", func(_ *planInput, l *enterprise.LocalResources) { l.FreeMiB = 0 }},
		{"configured_floor", "local_disk_insufficient", func(_ *planInput, l *enterprise.LocalResources) { l.DiskFloorMiB = l.FreeMiB + 1 }},
		{"cpus", "local_cpu_insufficient", func(_ *planInput, l *enterprise.LocalResources) { l.CPUs = 0 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, now, local := planFixture(t)
			tc.change(&f, &local)
			p, err := enterprise.CompilePlan(f.Request, f.Directory, local, now)
			if err != nil || len(p.Blockers) == 0 || len(p.Changes) > 0 || p.PlanDigest != "" || p.FieldAuthorized {
				t.Fatal(p, err)
			}
			found := slices.Contains(p.Blockers, tc.code)
			for _, z := range p.Zones {
				if slices.Contains(z.Gaps, tc.code) {
					found = true
					if z.Status == "ready" || tc.name == "missing_zone" && z.Status != "needs_position" {
						t.Fatal(z)
					}
				}
			}
			if !found {
				t.Fatal(tc.code, p)
			}
			fixed, now, local := planFixture(t)
			if ok, err := enterprise.CompilePlan(fixed.Request, fixed.Directory, local, now); err != nil || len(ok.Blockers) > 0 || ok.PlanDigest == "" {
				t.Fatal(ok, err)
			}
		})
	}
}

func TestPlanInvalidInputs(t *testing.T) {
	for name, edit := range map[string]func(*planInput){
		"duplicate_node":        func(f *planInput) { f.Request.Profile.Positions[2].Node = "node-2" },
		"duplicate_position":    func(f *planInput) { f.Request.Profile.Positions[2].Position = "mock-2" },
		"duplicate_asset":       func(f *planInput) { f.Request.Targets[0].Asset = "orders" },
		"duplicate_withdrawal":  func(f *planInput) { f.Request.Withdraw = append(f.Request.Withdraw, f.Request.Withdraw[0]) },
		"cycle":                 func(f *planInput) { f.Request.Targets[1].Requires = []string{"customers"} },
		"missing_asset":         func(f *planInput) { f.Request.Targets[1].Requires = []string{"unknown"} },
		"cross_tenant":          func(f *planInput) { f.Request.Tenant = "other" },
		"cross_site":            func(f *planInput) { f.Request.Site = "other" },
		"cross_residency":       func(f *planInput) { f.Request.Residency = "other" },
		"stale_revision":        func(f *planInput) { f.Request.Plan++ },
		"stale_directory":       func(f *planInput) { f.Request.Revision++ },
		"synthetic_as_position": func(f *planInput) { f.Request.Targets[0].Asset = "mock-2" },
		"node_as_asset":         func(f *planInput) { f.Request.Targets[0].Asset = "node-2" },
		"foreign_instance":      func(f *planInput) { f.Request.Targets[1].From = "another/site-1/node-1/1/erp" },
		"invented_service":      func(f *planInput) { f.Request.Targets[0].Service = "invalid-service" },
		"malformed_ids":         func(f *planInput) { f.Directory.Nodes[0].Key = "wrong" },
		"out_of_scope":          func(f *planInput) { f.Request.Profile.Positions[0].Position = "https://no.example.invalid/" },
	} {
		t.Run(name, func(t *testing.T) {
			f, now, l := planFixture(t)
			edit(&f)
			if _, err := enterprise.CompilePlan(f.Request, f.Directory, l, now); err == nil {
				t.Fatal("invalid input accepted")
			}
		})
	}
}

type failedPlanOutput struct{}

func (failedPlanOutput) Write([]byte) (int, error) { return 0, errors.New("full") }

func TestPlanCLI(t *testing.T) {
	f, now, _ := planFixture(t)
	raw, err := os.ReadFile("plan.synthetic.json")
	if err != nil {
		t.Fatal(err)
	}
	runCase := func(input string, code int) enterprise.PlanPreview {
		t.Helper()
		var buf bytes.Buffer
		if got := runPlan(strings.NewReader(input), &buf, now); got != code {
			t.Fatalf("code %d want %d, output %s", got, code, buf.String())
		}
		var p enterprise.PlanPreview
		if code == 2 {
			if buf.Len() > 0 {
				t.Fatal("input leaked", buf.String())
			}
			return p
		}
		if err := json.Unmarshal(buf.Bytes(), &p); err != nil || p.FieldAuthorized {
			t.Fatal(p, err)
		}
		return p
	}
	if p := runCase(string(raw), 0); len(p.Changes) != 5 || p.PlanDigest == "" {
		t.Fatal(p)
	}
	if p := runCase(" \n", 0); p.Source != "isolated_demo" || len(p.Changes) != 1 || p.Changes[0].Action != "simulate" || p.Changes[0].To != "" || p.PlanDigest != "" {
		t.Fatal(p)
	}
	f.Request.Profile.MinFree = 1 << 52
	insufficient, _ := json.Marshal(f)
	runCase(string(insufficient), 1)
	for _, doc := range []string{"{}", "null", string(raw) + "{}", strings.Repeat(" ", 1<<20+1),
		strings.Replace(string(raw), `"slots": 4`, `"slots": 1, "slots": 4`, 1),
		strings.Replace(string(raw), `"slots": 4`, `"SLOTS": 1, "slots": 4`, 1),
		strings.Replace(string(raw), `"slots": 4`, `"slots": null`, 1),
		strings.Replace(string(raw), `"slots": 4`, `"slots": 4, "address": "forbidden"`, 1),
		strings.Replace(string(raw), `"slots": 4`, `"slots": 4, "password": "forbidden"`, 1),
		strings.Replace(string(raw), `"revoked": false`, `"revoked": false, "label":"forbidden"`, 1),
		strings.Replace(string(raw), `"revoked": false`, `"revoked": false, "REVOKED":true`, 1),
		strings.Replace(string(raw), `"revoked": false`, `"revoked": false, "exposure":{"password":"forbidden"}`, 1),
		strings.Replace(string(raw), "2037-01-01T00:00:00Z", "2037-01-01T00:00:00+24:00", 1),
	} {
		runCase(doc, 2)
	}
	if code := runPlan(bytes.NewReader(raw), failedPlanOutput{}, now); code != 2 {
		t.Fatal("output failure accepted")
	}
	if code := runPlan(bytes.NewReader(raw), io.Discard, now); code != 0 {
		t.Fatal("recovery failed")
	}
}

func BenchmarkPlacementPlan(b *testing.B) {
	f, now, local := planFixture(b)
	b.ReportAllocs()
	for b.Loop() {
		if p, err := enterprise.CompilePlan(f.Request, f.Directory, local, now); err != nil || len(p.Blockers) > 0 {
			b.Fatal(p, err)
		}
	}
}
