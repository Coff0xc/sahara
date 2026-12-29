package scenario

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
)

func closureCalendar() job.EnterpriseInput {
	return job.EnterpriseInput{
		Version: 1, Site: "training-site", Organization: "Training Site",
		Industry: "software", Size: "medium", Region: "us-east", Language: "zh-CN",
		Template: "purchase-review", Seed: 67, StartDate: "2027-03-08", TimeZone: "America/New_York",
		BusinessDays: []string{"mon", "tue", "wed", "thu", "fri"},
		ClosedDates:  []string{"2027-03-31", "2027-03-14", "2027-03-10", "2027-03-15"},
		ScheduleDays: 5, SnapshotMins: 6, MaxEvents: 40, Rolling: true,
		PlacementUntil: time.Date(2027, 4, 22, 4, 0, 0, 0, time.UTC),
		Purchase:       job.DefaultPurchase(),
	}
}

// The first workday in section 4.1 uses the unbound example. Expectations
// here are literal accounting values, independent of the projection code.
func TestPurchaseSixCheckpoints(t *testing.T) {
	raw, err := os.ReadFile("../../docs/scenarios/enterprise-purchase-review.json")
	if err != nil {
		t.Fatal(err)
	}
	var in job.EnterpriseInput
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	in.Purchase = job.DefaultPurchase()
	spec, err := SynthesizeEnterprise(in, 1)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2027, 3, 12, 14, 0, 0, 0, time.UTC) // 09:00 New York, before DST
	type expected struct {
		rev                            int
		status                         string
		reserved, available, allocated int
	}
	approved := expected{1, "approved", 3120, 1880, 48}
	withdrawn := expected{2, "withdrawn", 0, 5000, 0}
	back := expected{3, "reapproved", 3120, 1880, 48}
	expired := expected{4, "expired", 0, 5000, 0}
	for _, point := range []struct {
		seconds, sshSeconds int
		live, ssh           expected
	}{
		{0, 0, approved, approved},
		{240, 0, withdrawn, approved},
		{359, 0, withdrawn, approved},
		{360, 360, withdrawn, withdrawn},
		{3600, 3600, back, back},
		{32400, 32400, expired, expired},
	} {
		for _, protocol := range []string{"http", "ssh", "mcp"} {
			when := start.Add(time.Duration(point.seconds) * time.Second)
			view, rev := spec.Workflow.Enterprise.ProjectAt(protocol, when)
			want := point.live
			if protocol == "ssh" {
				want = point.ssh
				if !view.SnapshotAt.Equal(start.Add(time.Duration(point.sshSeconds) * time.Second)) {
					t.Fatalf("%s %s unexpected snapshot %s", when, protocol, view.SnapshotAt)
				}
			}
			if view.Record == nil || view.Record.Purchase == nil {
				t.Fatalf("%s %s missing order", when, protocol)
			}
			p := view.Record.Purchase
			got := expected{rev, view.Status, p.Reserved, p.Budget - p.Reserved, p.Allocated}
			if got != want || p.Revision != rev || p.Approval != view.Status || p.Number != "PO-000042" ||
				p.Amount != 3120 || p.Units != 48 || p.Budget != 5000 || view.CanPreview() != (want.allocated == 48) {
				t.Fatalf("%s %s got %+v (%+v), want %+v", when, protocol, got, p, want)
			}
		}
	}
}

func TestCalendarClosureValidation(t *testing.T) {
	in := closureCalendar()
	original := slices.Clone(in.ClosedDates)
	history, err := job.CompileEnterprise(in)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(in.ClosedDates, original) || !slices.IsSorted(history.Input.ClosedDates) {
		t.Fatal("compilation must normalize its own copy")
	}
	reordered := in
	reordered.ClosedDates = slices.Clone(original)
	slices.Reverse(reordered.ClosedDates)
	recompiled, err := job.CompileEnterprise(reordered)
	if err != nil || !slices.Equal(history.Events, recompiled.Events) {
		t.Fatalf("closure order changed history: %v", err)
	}
	clone := history.Clone()
	clone.Input.ClosedDates[0] = "2027-03-11"
	in.ClosedDates[2] = "2027-03-12"
	if history.Input.ClosedDates[0] != "2027-03-10" {
		t.Fatal("closure list aliases caller or clone")
	}
	for _, invalid := range [][]string{
		{"2027-03-08"}, {"2027-03-07"}, {"2027-04-22"}, {"2027-04-23"},
		{"2027-03-11", "2027-03-11"}, {"2027-03-32"}, {"2027-3-11"}, {""},
	} {
		in.ClosedDates = invalid
		if _, err := job.CompileEnterprise(in); err == nil {
			t.Fatalf("accepted invalid closed_dates %q", invalid)
		}
	}
	in.ClosedDates = nil
	in.PlacementUntil = in.PlacementUntil.AddDate(0, 3, 0)
	for n := 0; n < 65; n++ {
		in.ClosedDates = append(in.ClosedDates, time.Date(2027, 3, 9+n, 0, 0, 0, 0, time.UTC).Format(time.DateOnly))
	}
	if _, err := job.CompileEnterprise(in); err == nil {
		t.Fatal("accepted 65 closure dates")
	}
	in.ClosedDates = in.ClosedDates[:64]
	if _, err := job.CompileEnterprise(in); err != nil {
		t.Fatalf("rejected 64 closure dates: %v", err)
	}
	in.Rolling = false
	in.ClosedDates = []string{"2027-03-13"}
	if _, err := job.CompileEnterprise(in); err == nil {
		t.Fatal("fixed calendar accepted a closure beyond its exclusive end")
	}
}

// The opening dates and expected delayed approvals are an independent
// fixture. March 14 is both the DST transition and an already closed Sunday.
func TestCalendarThirtyBusinessDays(t *testing.T) {
	in := closureCalendar()
	spec, err := SynthesizeEnterprise(in, 1)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := DecodeSpec(data)
	if err != nil || WorkflowDigest(spec.Workflow) != WorkflowDigest(reloaded.Workflow) {
		t.Fatalf("calendar failed to round-trip: %v", err)
	}
	history := spec.Workflow.Enterprise
	restored := reloaded.Workflow.Enterprise
	open := []string{
		"03-08", "03-09", "03-11", "03-12",
		"03-16", "03-17", "03-18", "03-19",
		"03-22", "03-23", "03-24", "03-25", "03-26",
		"03-29", "03-30", "04-01", "04-02",
		"04-05", "04-06", "04-07", "04-08", "04-09",
		"04-12", "04-13", "04-14", "04-15", "04-16",
		"04-19", "04-20", "04-21",
	}
	delayed := []string{"03-16", "03-26", "04-05", "04-15", "04-20"}
	zone, err := time.LoadLocation(in.TimeZone)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range history.Events {
		if event.At.In(zone).Format(time.DateOnly) == "2027-03-10" {
			t.Fatal("frozen prefix emitted an event during closure")
		}
	}
	var prior job.BusinessView
	count := 0
	for day := time.Date(2027, 3, 8, 0, 0, 0, 0, zone); day.Before(in.PlacementUntil); day = day.AddDate(0, 0, 1) {
		label := day.Format("01-02")
		at := func(h, m int) time.Time {
			return time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, zone)
		}
		check := func(instant time.Time, status string, revision, edition, reserved, allocated int) job.BusinessView {
			t.Helper()
			var first job.BusinessView
			for _, h := range []*job.Enterprise{history, restored} {
				for _, protocol := range []string{"http", "mcp", "ssh"} {
					got, r := h.ProjectAt(protocol, instant)
					if got.Status != status || r != revision || got.Edition != edition || got.Record == nil || got.Record.Purchase == nil {
						t.Fatalf("%v %s: want %s r%d edition %d, got %+v r%d", instant, protocol, status, revision, edition, got, r)
					}
					p := got.Record.Purchase
					if p.Number != fmt.Sprintf("PO-%06d", edition) || p.Amount != 3120 || p.Budget != 5000 ||
						p.Reserved != reserved || p.Allocated != allocated || p.Revision != revision || p.Approval != status {
						t.Fatalf("%v %s: purchase mismatch %+v", instant, protocol, p)
					}
					if got.SourceEvent == "" || got.ContentSHA256 == "" || got.EffectiveAt == nil || got.EffectiveAt.After(instant) {
						t.Fatalf("%v %s: incomplete or future event", instant, protocol)
					}
					if first.SourceEvent == "" {
						first = got
					} else if first.SourceEvent != got.SourceEvent || first.ContentSHA256 != got.ContentSHA256 {
						t.Fatalf("%v %s: revision diverged after reload or across protocols", instant, protocol)
					}
				}
			}
			return first
		}
		if !slices.Contains(open, label) {
			for _, instant := range []time.Time{at(9, 48), at(12, 30), at(18, 0)} {
				v := check(instant, "expired", count*4, 41+count, 0, 0)
				if v.SourceEvent != prior.SourceEvent || v.ContentSHA256 != prior.ContentSHA256 {
					t.Fatalf("%s advanced during a closure", label)
				}
			}
			continue
		}
		base, edition := count*4, 42+count
		switch {
		case count < 4:
			check(at(9, 0), "approved", base+1, edition, 3120, 48)
			check(at(9, 48), "withdrawn", base+2, edition, 0, 0)
			check(at(10, 0), "reapproved", base+3, edition, 3120, 48)
		case slices.Contains(delayed, label):
			check(at(9, 48), "held", base+1, edition, 0, 0)
			check(at(10, 48), "approved", base+2, edition, 3120, 48)
			check(at(12, 30), "withdrawn", base+3, edition, 0, 0)
		default:
			check(at(9, 48), "approved", base+1, edition, 3120, 48)
			check(at(10, 48), "withdrawn", base+2, edition, 0, 0)
			check(at(11, 48), "reapproved", base+3, edition, 3120, 48)
		}
		prior = check(at(18, 0), "expired", base+4, edition, 0, 0)
		if !prior.EffectiveAt.Equal(at(18, 0)) {
			t.Fatalf("%s: incorrect local closing time", label)
		}
		count++
	}
	if count != 30 {
		t.Fatalf("covered %d business days", count)
	}
	for _, protocol := range []string{"http", "mcp", "ssh"} {
		view, revision := restored.ProjectAt(protocol, in.PlacementUntil)
		if view.Status != "unavailable" || revision != 120 || view.Record != nil && view.Record.Purchase != nil {
			t.Fatalf("%s: order still available after placement expiry: %+v r%d", protocol, view, revision)
		}
	}
}
