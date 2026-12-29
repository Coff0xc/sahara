package federation

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

func at(raw string) time.Time {
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		panic(err)
	}
	return t
}

func regionalFixture() (ReviewInput, time.Time) {
	now := at("2026-10-20T23:30:00Z")
	from, until := now.Add(-30*24*time.Hour), now.Add(60*24*time.Hour)
	v := ReviewInput{Format: Format, Source: "synthetic", Receipts: []Receipt{},
		Baseline: Baseline{Tenant: "tenant", Region: "north", Gateway: "approved", Change: "lab-change", Revision: 1, Protocol: 1,
			From: from, Until: until, Approval: "hq", Representative: "c", BatchSize: 2},
		Local: Region{Tenant: "tenant", ID: "north", Gateway: "approved", Protocol: 1, From: from, Until: until, Approval: "local", Allowed: []string{"placement", "policy"}}}
	for _, id := range []string{"b", "d", "a", "c", "e"} {
		plan := strings.Repeat(id, 64)
		site := Site{Binding: enterprise.Binding{Tenant: "tenant", Region: "north", Site: id, Residency: "north"}, Authority: "lab", Epoch: 3, Lease: until, Current: 4, Approved: plan, Approval: "site-" + id, Allowed: []string{"placement"}, Delivery: "online", Timezone: "UTC", Maintenance: []string{"23:00", "04:00"}}
		if id == "b" {
			site.Delivery = "offline"
			site.PackageReview = "operator-checked"
		}
		v.Local.Sites = append(v.Local.Sites, site)
		if id != "e" {
			v.Baseline.Targets = append(v.Baseline.Targets, Target{Site: id, Residency: "north", Authority: "lab", Epoch: 3, Expected: 4, Desired: 5, Plan: plan, Changes: []string{"placement"}})
		}
	}
	return v, now
}

func checked(t *testing.T, v ReviewInput, now time.Time) Report {
	t.Helper()
	r, err := v.Review(now)
	if err != nil || r.Authorized || !hashPattern.MatchString(r.Digest) || !hashPattern.MatchString(r.InputDigest) {
		t.Fatal(r, err)
	}
	return r
}

func good(d Decision, when time.Time) Receipt {
	return Receipt{Site: d.Site, Operation: d.Operation, Issued: when, Completed: when.Add(time.Minute), Result: "verified", Actual: d.Target, Plan: strings.Repeat(d.Site, 64), Loaded: true, SelfTest: true, Business: true}
}

func TestRegionRepresentativeAndBatches(t *testing.T) {
	v, now := regionalFixture()
	before, _ := json.Marshal(v)
	report := checked(t, v, now)
	if report.Status != "review" || report.Untargeted == nil || *report.Untargeted != 1 || len(report.Decisions) != 4 || report.Decisions[0].Site != "c" || report.Decisions[0].Batch != 0 || report.Decisions[0].Operation == "" {
		t.Fatal(report)
	}
	for _, d := range report.Decisions[1:] {
		if d.Operation != "" || d.Status != "awaiting_prior_batch" {
			t.Fatal(d)
		}
	}
	after, _ := json.Marshal(v)
	if string(before) != string(after) || !reflect.DeepEqual(checked(t, v, now), report) {
		t.Fatal("review changed input or output")
	}
	rep := good(report.Decisions[0], now)
	v.Receipts = []Receipt{rep}
	when := now.Add(2 * time.Minute)
	batch := checked(t, v, when)
	if batch.Digest != report.Digest || batch.InputDigest == report.InputDigest || batch.Decisions[0].Status != "verified" ||
		batch.Decisions[1].Site != "a" || batch.Decisions[2].Site != "b" || batch.Decisions[2].Delivery != "offline" ||
		batch.Decisions[1].Operation == "" || batch.Decisions[2].Operation == "" || batch.Decisions[3].Operation != "" {
		t.Fatal(batch)
	}
	one, two := good(batch.Decisions[1], when), good(batch.Decisions[2], when)
	v.Receipts = []Receipt{two, rep, two}
	partial := checked(t, v, when.Add(time.Minute))
	if partial.Decisions[2].Status != "verified" || partial.Decisions[1].Operation != one.Operation || partial.Decisions[3].Operation != "" {
		t.Fatal(partial)
	}
	v.Receipts = append(v.Receipts, one)
	last := checked(t, v, when.Add(time.Minute))
	if last.Decisions[3].Batch != 2 || last.Decisions[3].Operation == "" {
		t.Fatal(last)
	}
	v.Receipts = append(v.Receipts, good(last.Decisions[3], when.Add(time.Minute)))
	complete := checked(t, v, when.Add(2*time.Minute))
	if complete.Status != "complete" || v.Local.Current != 0 {
		t.Fatal(complete)
	}
	for _, d := range complete.Decisions {
		if d.Status != "verified" || d.Operation != "" || d.Current != d.Target {
			t.Fatal(d)
		}
	}
	v.Local.Digest = complete.Digest
	v.Local.Current = v.Baseline.Revision
	duplicate := checked(t, v, when.Add(time.Hour))
	if duplicate.Status != "already_accepted" || len(duplicate.Decisions) > 0 {
		t.Fatal(duplicate)
	}
}

func TestRegionLimitedTargetAndVersion(t *testing.T) {
	v, now := regionalFixture()
	v.Baseline.Targets = v.Baseline.Targets[3:]
	single := checked(t, v, now)
	if len(single.Decisions) != 1 || single.Decisions[0].Site != "c" || single.Untargeted == nil || *single.Untargeted != 4 {
		t.Fatal(single)
	}
	v.Baseline.Revision = 2
	v.Baseline.Previous = single.Digest
	v.Local.Current = 1
	v.Local.Digest = single.Digest
	next := checked(t, v, now)
	if next.Status != "review" || next.Digest == single.Digest || next.Decisions[0].Operation == single.Decisions[0].Operation {
		t.Fatal(next)
	}
}

func TestRegionRejections(t *testing.T) {
	cases := []struct {
		name, reason string
		change       func(*ReviewInput, time.Time)
	}{
		{"tenant", "wrong_destination", func(v *ReviewInput, _ time.Time) { v.Baseline.Tenant = "other" }},
		{"region", "wrong_destination", func(v *ReviewInput, _ time.Time) { v.Baseline.Region = "other" }},
		{"gateway", "wrong_destination", func(v *ReviewInput, _ time.Time) { v.Baseline.Gateway = "other" }},
		{"protocol", "incompatible_protocol", func(v *ReviewInput, _ time.Time) { v.Local.Protocol = 2 }},
		{"paused", "region_paused", func(v *ReviewInput, _ time.Time) { v.Local.Paused = true }},
		{"expired", "outside_authorization", func(v *ReviewInput, n time.Time) { v.Baseline.Until = n }},
		{"not yet", "outside_authorization", func(v *ReviewInput, n time.Time) { v.Local.From = n.Add(time.Second) }},
		{"collision", "revision_conflict", func(v *ReviewInput, n time.Time) { v.Local.Current = 1; v.Local.Digest = strings.Repeat("a", 64) }},
		{"stale", "stale_revision", func(v *ReviewInput, n time.Time) { v.Local.Current = 2; v.Local.Digest = strings.Repeat("a", 64) }},
		{"gap", "missing_predecessor", func(v *ReviewInput, n time.Time) {
			v.Baseline.Revision = 3
			v.Baseline.Previous = strings.Repeat("a", 64)
		}},
		{"residency", "site_scope_mismatch", func(v *ReviewInput, _ time.Time) { v.Baseline.Targets[0].Residency = "west" }},
		{"epoch", "authority_mismatch", func(v *ReviewInput, _ time.Time) { v.Local.Sites[0].Epoch++ }},
		{"lease", "authority_mismatch", func(v *ReviewInput, n time.Time) { v.Local.Sites[0].Lease = n }},
		{"revision", "site_revision_or_plan_mismatch", func(v *ReviewInput, _ time.Time) { v.Local.Sites[0].Current++ }},
		{"plan", "site_revision_or_plan_mismatch", func(v *ReviewInput, _ time.Time) { v.Local.Sites[0].Approved = strings.Repeat("a", 64) }},
		{"unreviewed", "offline_package_unreviewed", func(v *ReviewInput, _ time.Time) { v.Local.Sites[0].PackageReview = "" }},
		{"site veto", "change_not_allowed", func(v *ReviewInput, _ time.Time) { v.Local.Sites[0].Allowed = []string{"scenario"} }},
		{"region veto", "change_not_allowed", func(v *ReviewInput, _ time.Time) { v.Local.Allowed = []string{"policy"} }},
		{"clock", "clock_inconsistent", func(v *ReviewInput, n time.Time) { v.Local.Sites[0].LastAttempt = n.Add(time.Hour) }},
		{"unselected", "receipt_outside_targets", func(v *ReviewInput, n time.Time) { v.Receipts = []Receipt{{Site: "e"}} }},
		{"out of order", "receipt_out_of_order", func(v *ReviewInput, n time.Time) { v.Receipts = []Receipt{{Site: "b"}} }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v, now := regionalFixture()
			c.change(&v, now)
			r := checked(t, v, now)
			if r.Status != "blocked" || r.Blocker != c.reason {
				t.Fatal(r)
			}
			for _, d := range r.Decisions {
				if d.Operation != "" {
					t.Fatal("rejected preview contains a proposed operation")
				}
			}
		})
	}
}

func TestRegionReceiptBinding(t *testing.T) {
	v, now := regionalFixture()
	receipt := good(checked(t, v, now).Decisions[0], now)
	for name, change := range map[string]func(*ReviewInput, *Receipt){
		"local approval":    func(v *ReviewInput, r *Receipt) { v.Local.Approval = "revised" },
		"hq target changed": func(v *ReviewInput, r *Receipt) { v.Baseline.Targets[1].Desired++ },
		"another source":    func(v *ReviewInput, r *Receipt) { v.Source = "proposal" },
		"wrong date":        func(v *ReviewInput, r *Receipt) { r.Issued = r.Issued.Add(-24 * time.Hour) },
		"outside window":    func(v *ReviewInput, r *Receipt) { r.Issued = r.Issued.Add(-5 * time.Hour) },
		"future":            func(v *ReviewInput, r *Receipt) { r.Completed = now.Add(2 * time.Hour) },
		"forged operation":  func(v *ReviewInput, r *Receipt) { r.Operation = "unverified" },
		"conflict":          func(v *ReviewInput, r *Receipt) { v.Receipts = []Receipt{*r}; r.Loaded = false },
		"declined":          func(v *ReviewInput, r *Receipt) { r.Result = "declined" },
		"failure":           func(v *ReviewInput, r *Receipt) { r.Result = "failed" },
		"version":           func(v *ReviewInput, r *Receipt) { r.Actual-- },
		"load":              func(v *ReviewInput, r *Receipt) { r.Loaded = false },
		"self test":         func(v *ReviewInput, r *Receipt) { r.SelfTest = false },
		"business":          func(v *ReviewInput, r *Receipt) { r.Business = false },
		"wrong plan":        func(v *ReviewInput, r *Receipt) { r.Plan = strings.Repeat("b", 64) },
	} {
		t.Run(name, func(t *testing.T) {
			local, _ := regionalFixture()
			r := receipt
			change(&local, &r)
			local.Receipts = append(local.Receipts, r)
			out := checked(t, local, now.Add(time.Hour))
			if out.Blocker == "" || out.Status != "blocked" {
				t.Fatal(out)
			}
			for _, d := range out.Decisions {
				if d.Operation != "" {
					t.Fatal("receipt promoted batch")
				}
			}
		})
	}
}

func TestRegionMaintenanceWindows(t *testing.T) {
	v, now := regionalFixture()
	first := checked(t, v, now).Decisions[0]
	cross := checked(t, v, now.Add(3*time.Hour)).Decisions[0]
	if first.Operation != cross.Operation || first.Window != "2026-10-20" {
		t.Fatal(first, cross)
	}
	if got := checked(t, v, at("2026-10-21T04:00:00Z")); got.Status != "waiting" || got.Decisions[0].Operation != "" {
		t.Fatal(got)
	}
	site := &v.Local.Sites[3]
	site.Timezone = "America/New_York"
	site.Maintenance = []string{"01:00", "02:00"}
	early, late := at("2026-11-01T05:30:00Z"), at("2026-11-01T06:30:00Z")
	one := checked(t, v, early).Decisions[0]
	two := checked(t, v, late).Decisions[0]
	if one.Operation == "" || one.Operation != two.Operation || one.Window != two.Window {
		t.Fatal(one, two)
	}
	site.LastAttempt = early
	if got := checked(t, v, late).Decisions[0]; got.Status != "window_already_used" || got.Operation != "" {
		t.Fatal(got)
	}
	site.Maintenance = []string{"02:00", "03:00"}
	for _, when := range []string{"2026-03-08T06:59:00Z", "2026-03-08T07:00:00Z"} {
		if date, err := site.window(at(when)); err != nil || date != "" {
			t.Fatal("nonexistent local hour", date, err)
		}
	}
}

func TestRegionBadInputs(t *testing.T) {
	for _, change := range []func(*ReviewInput){
		func(v *ReviewInput) { v.Baseline.Targets[0].Changes = []string{"arbitrary"} },
		func(v *ReviewInput) { v.Local.Sites[0].Maintenance = []string{"02:00", "02:00"} },
		func(v *ReviewInput) { v.Local.Sites[0].Timezone = "Local" },
		func(v *ReviewInput) { v.Baseline.Representative = "unknown" },
		func(v *ReviewInput) { v.Baseline.BatchSize = 0 },
		func(v *ReviewInput) { v.Local.Sites[0].Region = "another" },
		func(v *ReviewInput) { v.Local.Sites = append(v.Local.Sites, v.Local.Sites[0]) },
		func(v *ReviewInput) { v.Baseline.Targets = append(v.Baseline.Targets, v.Baseline.Targets[0]) },
		func(v *ReviewInput) { v.Local.Allowed = []string{"policy", "policy"} },
		func(v *ReviewInput) { v.Receipts = nil },
	} {
		v, now := regionalFixture()
		change(&v)
		if _, err := v.Review(now); !errors.Is(err, ErrInput) {
			t.Fatal(err)
		}
	}
}

func BenchmarkRegionReview(b *testing.B) {
	v, now := regionalFixture()
	b.ReportAllocs()
	for b.Loop() {
		r, err := v.Review(now)
		if err != nil || r.Status != "review" {
			b.Fatal(r, err)
		}
	}
}
