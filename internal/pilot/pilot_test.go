package pilot

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func testPlan(t *testing.T) (Plan, string, ed25519.PrivateKey, ed25519.PrivateKey) {
	t.Helper()
	a, obs, _ := ed25519.GenerateKey(rand.Reader)
	b, rev, _ := ed25519.GenerateKey(rand.Reader)
	// In-memory synthetic timestamps exercise arithmetic only. No field
	// receipt, service, file, CLI clock or external observation is involved.
	p := Plan{Format: "sahara-pilot-plan-v1", Created: DaySeconds, Version: "test", Schema: 23, Profile: Digest([]byte("profile")), Observer: a, Reviewer: b,
		Spec: Spec{Format: SpecFormat, Site: strings.Repeat("f", 32), Scope: "synthetic", Topology: "single", Nodes: 1,
			Start: DaySeconds * 2, Step: 900, MaxDown: 1, MaxUnknown: 1, MaxRefused: 1,
			Maintenance: []Maintenance{{1, 2}}, Candidate: Digest([]byte("synthetic")), Configuration: Digest([]byte("config")), Authorization: Digest([]byte("test-only"))}}
	raw, err := sign(p, obs)
	if err != nil {
		t.Fatal(err)
	}
	pin := Digest(raw)
	if _, err := Open(raw, pin); err != nil {
		t.Fatal(err)
	}
	return p, pin, obs, rev
}

func TestPilotHistoricalSplitPlanRemainsReadable(t *testing.T) {
	p, _, observer, _ := testPlan(t)
	p.Spec.Topology, p.Spec.Nodes = "split", 32
	raw, err := sign(p, observer)
	if err != nil {
		t.Fatal(err)
	}
	if restored, err := Open(raw, Digest(raw)); err != nil || restored.Spec.Nodes != 32 {
		t.Fatal("historical plan rejected", err)
	}
}

func fakeReading() Observation {
	free, pending := int64(12345), int64(0)
	return Observation{Control: "ready", Reason: "ok", Free: &free, ElapsedMS: 3, Devices: []Device{{Identity: strings.Repeat("a", 32),
		HTTP: Queue{"ready", &pending, &Counter{1, 0}}, SSH: Queue{"ready", &pending, &Counter{2, 0}}}}}
}

func testEntry(t *testing.T, p Plan, pin, previous string, slot int, key ed25519.PrivateKey, obs Observation) []byte {
	t.Helper()
	line, err := sign(Record{"sahara-pilot-sample-v1", pin, previous, p.Spec.Candidate, p.Profile, slot, p.Spec.Start + int64(slot*p.Spec.Step), obs}, key)
	if err != nil {
		t.Fatal(err)
	}
	return line
}

func TestPilotSyntheticRecompute(t *testing.T) {
	p, pin, obs, review := testPlan(t)
	approval, _ := sign(Receipt{"sahara-pilot-witness-v1", pin, 0, 0, pin, p.Created, nil}, review)
	var records, receipts [Days + 1][]byte
	for day := 1; day <= Days; day++ {
		d, err := ReadDay(p, pin, day, nil)
		if err != nil {
			t.Fatal(err)
		}
		head := d.Head
		for i := 0; i < p.SamplesPerDay(); i++ {
			slot := (day-1)*p.SamplesPerDay() + i
			if slot == 4 {
				continue
			}
			o := fakeReading()
			if slot >= 5 {
				o.Devices[0].HTTP.Recovery.Refused = 2
			}
			if slot >= 12 {
				o.Devices[0].HTTP.Recovery.SinceUS = 140
			}
			if slot >= 17 {
				o.Devices[0].Identity = strings.Repeat("b", 32)
			}
			switch slot {
			case 1, 2, 3:
				o.Control = "unavailable"
			case 6:
				o.Devices[0].SSH.State = "unknown"
			case 7:
				o.Devices[0].HTTP.Recovery = nil
			case 9:
				o.Free = nil
			}
			line := testEntry(t, p, pin, head, slot, obs, o)
			records[day] = append(records[day], append(line, '\n')...)
			head = Digest(line)
		}
		n := p.SamplesPerDay()
		if day == 1 {
			n--
		}
		receipts[day], _ = sign(Receipt{"sahara-pilot-witness-v1", pin, day, n, head, p.Spec.Start + int64(day)*DaySeconds, nil}, review)
	}
	load := func(day int) ([]byte, []byte, error) { return records[day], receipts[day], nil }
	r, err := Verify(p, pin, approval, load)
	if err != nil || r.Status != "synthetic" || r.Due != 2880 || r.Captured != 2879 || r.Missing != 1 || r.MaintenanceDown != 1 || r.Unplanned != 2 || r.Unknown != 2 ||
		r.FreeUnknown != 2 || r.MissingCounters != 2 || r.Refused != 2 || r.Resets != 1 || r.IdentityChanges == 0 || r.ProbeP99 == nil || *r.ProbeP99 != 3 || r.RuntimeAttested || r.EventsReconciled {
		t.Fatal("incorrect synthetic totals", err, r.Issues)
	}
	if len(r.Gaps) != 1 || r.Gaps[0].From != p.Spec.Start+4*900 || r.Gaps[0].Until != p.Spec.Start+5*900 {
		t.Fatalf("incorrect outage window %+v", r.Gaps)
	}
	for _, code := range []string{"not_field_evidence", "downtime_budget", "refusal_budget", "unknown_budget", "counter_reset", "membership_changed", "missing_slots"} {
		if !slices.Contains(r.Issues, code) {
			t.Fatal("missing issue", code)
		}
	}
	records[1] = records[1][:bytes.LastIndexByte(records[1][:len(records[1])-1], '\n')+1]
	if _, err := Verify(p, pin, approval, load); !errors.Is(err, ErrTrust) {
		t.Fatal("accepted truncated day", err)
	}
}

func TestPilotBindings(t *testing.T) {
	p, pin, obs, review := testPlan(t)
	d, _ := ReadDay(p, pin, 1, nil)
	a := testEntry(t, p, pin, d.Head, 1, obs, fakeReading())
	b := testEntry(t, p, pin, Digest(a), 0, obs, fakeReading())
	altered := p
	altered.Spec.Candidate = Digest([]byte("different"))
	bad := testEntry(t, altered, pin, d.Head, 0, obs, fakeReading())
	for _, raw := range [][]byte{a, append(bad, '\n'), bytes.Join([][]byte{a, b, nil}, []byte{'\n'}), append(testEntry(t, p, pin, d.Head, 0, review, fakeReading()), '\n')} {
		if _, err := ReadDay(p, pin, 1, raw); err == nil {
			t.Fatal("accepted altered or out-of-order day")
		}
	}
	if _, err := Witness(p, pin, d, review); err == nil {
		t.Fatal("backdated witness")
	}
	if _, err := NewSample(p, pin, d, 0, fakeReading(), obs); err == nil {
		t.Fatal("backdated sample")
	}
	if _, err := Create(p.Spec, "test", 23, p.Profile, obs, p.Observer); err == nil {
		t.Fatal("same key approval")
	}
	s := p.Spec
	s.Scope = "field"
	s.Start = time.Now().Unix() / DaySeconds * DaySeconds
	if _, err := Create(s, "test", 23, p.Profile, obs, p.Reviewer); err == nil {
		t.Fatal("field plan in past")
	}
	s.Start += DaySeconds
	s.Maintenance = []Maintenance{{0, 7}, {4, 9}}
	if _, err := Create(s, "test", 23, p.Profile, obs, p.Reviewer); err == nil {
		t.Fatal("overlap")
	}
}

func TestPilotMeasuredRecoveryAndTenantCoverage(t *testing.T) {
	p, _, observer, reviewer := testPlan(t)
	tenants := []Tenant{{p.Spec.Site, Digest([]byte("s1")), Digest([]byte("a1"))}, {strings.Repeat("a", 32), Digest([]byte("s2")), Digest([]byte("a2"))}}
	p.Spec.Objectives = &Objectives{MinWritesPerSecond: 20, MaxRecoveryMS: 1000, MaxMinutes: 60, MinDrills: 1, Tenants: tenants}
	tenants[1].Authority = tenants[0].Authority
	if p.validate() == nil {
		t.Fatal("shared tenant authority was accepted")
	}
	tenants[1].Authority = Digest([]byte("a2"))
	raw, _ := sign(p, observer)
	pin := Digest(raw)
	approval, _ := sign(Receipt{Format: "sahara-pilot-witness-v1", Plan: pin, Head: pin, At: p.Created}, reviewer)
	zero, one, two := int64(0), int64(1), int64(2)
	m := Measurements{Plan: pin, Day: 1, Evidence: Digest([]byte("field-day")), Writes: 6000, Seconds: 300, Conflicts: &zero, Minutes: &two, Alerts: &two, Effective: &one,
		Handoff: "confirmed", Recovery: &Drill{1001, 2, &one, "pass"}, Checks: []BoundaryCheck{{0, 1, 1, &one}}}
	first, err := ReadDay(p, pin, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	seal, _ := sign(Receipt{Format: "sahara-pilot-witness-v1", Plan: pin, Day: 1, Head: first.Head, At: p.Spec.Start + DaySeconds, Metrics: &m}, reviewer)
	report, err := Verify(p, pin, approval, func(day int) ([]byte, []byte, error) {
		if day == 1 {
			return nil, seal, nil
		}
		return nil, nil, nil
	})
	if err != nil || report.Status != "synthetic" || report.Assessment == nil || report.Assessment.Lost != 1 || report.Assessment.SlowDrills != 1 ||
		report.Assessment.Pairs != 1 || report.Assessment.Crossed != 1 || report.Assessment.ReleaseApproved {
		t.Fatal("invalid measured drill", report.Assessment, err)
	}
	for _, issue := range []string{"acknowledged_records_lost", "tenant_boundary_violation", "tenant_coverage_incomplete", "recovery_budget", "daily_metrics_missing"} {
		if !slices.Contains(report.Issues, issue) {
			t.Fatal("missing issue", issue)
		}
	}
	m.Day = 2
	if m.valid(p, pin, 1) {
		t.Fatal("reused day")
	}
	m.Day = 1
	m.Conflicts = nil
	if m.valid(p, pin, 1) {
		t.Fatal("unreported conflicts counted as zero")
	}
}
