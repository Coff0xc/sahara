package enterprise

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func calendarFixture() (Binding, CalendarSpec) {
	b := Binding{Tenant: "synth", Region: "east", Site: "northwind", Residency: "east"}
	return b, SyntheticCalendar(b)
}

func calendarClock(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func calendarLab(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "calendar")
	if err := privatefile.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestBusinessCalendarReplay(t *testing.T) {
	b, spec := calendarFixture()
	original, err := CompileCalendar(b, spec)
	if err != nil {
		t.Fatal(err)
	}
	if len(original.Days) != 30 || len(original.Objects) != 2 || len(original.History) != 240 ||
		original.Days[0].Date != "2027-02-22" || original.Days[29].Date != "2027-04-06" {
		t.Fatal(len(original.Days), len(original.History))
	}
	dates := map[string]bool{}
	hashes := map[string]bool{}
	for _, day := range original.Days {
		dates[day.Date] = true
		if hashes[day.SHA256] || !calendarDigest(day.SHA256) {
			t.Fatal("daily checksum", day)
		}
		hashes[day.SHA256] = true
		offset := -5 * 3600
		if day.Date >= "2027-03-14" {
			offset = -4 * 3600
		}
		if day.OffsetSeconds != offset {
			t.Fatal("DST", day)
		}
		for _, obj := range original.Objects {
			if obj.Inventory.Validate(b.Site) != nil || obj.Inventory.WorkflowState() == nil || !obj.Inventory.WorkflowState().SnapshotAvailable {
				t.Fatal("inventory dependency", obj.ID)
			}
			r, ok := original.At(obj.Template, day.End.Add(-time.Nanosecond), day.End)
			if !ok || r.Status != "expired" || r.EffectiveAt.UTC().Hour() != 18-offset/3600 || r.ObjectID != obj.ID {
				t.Fatal("local close", day, r)
			}
		}
	}
	if dates["2027-03-01"] || dates["2027-03-29"] || dates["2027-03-14"] {
		t.Fatal(dates)
	}
	previous := map[string]string{}
	for _, r := range original.History {
		if r.Source == "" || !calendarDigest(r.SourceRef) || r.PreviousSHA256 != previous[r.ObjectID] ||
			r.EffectiveAt.After(r.ObservedAt) || r.ObservedAt.After(r.ReceivedAt) || r.ReceivedAt.After(r.RevisedAt) {
			t.Fatal("missing source", r)
		}
		previous[r.ObjectID] = r.SHA256
		if r.Template == "purchase-review" {
			if r.Purchase == nil || r.Purchase.Amount != 3120 || r.Purchase.Revision != r.Revision ||
				(r.Status == "approved" || r.Status == "reapproved") != (r.Purchase.Allocated == 48 && r.Purchase.Reserved == 3120) {
				t.Fatal(r)
			}
		} else if r.Purchase != nil {
			t.Fatal("purchase leak")
		}
	}
	for _, step := range []struct {
		at, status string
		reserved   int
	}{
		{"2027-02-22T08:52:00-05:00", "approved", 3120},
		{"2027-02-22T09:04:00-05:00", "withdrawn", 0},
		{"2027-02-22T09:49:00-05:00", "reapproved", 3120},
		{"2027-03-01T17:00:00-05:00", "expired", 0},
	} {
		at := calendarClock(step.at)
		r, ok := original.At("purchase-review", at, at)
		if !ok || r.Status != step.status || r.Purchase.Reserved != step.reserved {
			t.Fatal(step, r)
		}
	}
	if _, ok := original.At("purchase-review", original.End, original.End); ok {
		t.Fatal("end is exclusive")
	}
	replay, err := CompileCalendar(b, spec)
	if err != nil || !reflect.DeepEqual(replay, original) {
		t.Fatal("deterministic replay", err)
	}
	dir := calendarLab(t)
	stored, err := PublishCalendar(dir, b, spec, original.SHA256)
	if err != nil || !reflect.DeepEqual(stored, original) {
		t.Fatal("publish", err)
	}
	if _, err := PublishCalendar(dir, b, spec, original.SHA256); err != nil {
		t.Fatal(err)
	}
	after, err := LoadCalendar(dir, b)
	if err != nil || !reflect.DeepEqual(after, original) {
		t.Fatal("restart", err)
	}
	changed := spec
	changed.Seed++
	other, err := CompileCalendar(b, changed)
	if err != nil || other.Objects[0].ID != original.Objects[0].ID || other.HistorySHA256 == original.HistorySHA256 {
		t.Fatal(err)
	}
	if _, err := PublishCalendar(dir, b, changed, other.SHA256); !errors.Is(err, ErrRevision) {
		t.Fatal("conflicting publish", err)
	}
	t.Logf("days=%d objects=%d revisions=%d package_sha256=%s history_sha256=%s", len(original.Days), len(original.Objects), len(original.History), original.SHA256, original.HistorySHA256)
	for _, day := range after.Days {
		t.Logf("local_date=%s utc_offset=%d revisions_sha256=%s", day.Date, day.OffsetSeconds, day.SHA256)
	}
}

func calendarWithdrawal() CalendarFact {
	return CalendarFact{ID: "synthetic-hold", Approval: "synthetic-review", Template: "purchase-review", Action: "withdraw",
		EffectiveAt: calendarClock("2027-02-22T14:00:00Z"), ObservedAt: calendarClock("2027-02-22T14:01:00Z"),
		ReceivedAt: calendarClock("2027-04-06T23:00:00Z"), RevisedAt: calendarClock("2027-04-06T23:05:00Z")}
}

func TestBusinessCalendarLateRevocation(t *testing.T) {
	b, spec := calendarFixture()
	dir := calendarLab(t)
	publish := func(spec CalendarSpec) CalendarPackage {
		t.Helper()
		p, err := CompileCalendar(b, spec)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = PublishCalendar(dir, b, spec, p.SHA256); err != nil {
			t.Fatal(err)
		}
		saved, err := LoadCalendar(dir, b)
		if err != nil || !reflect.DeepEqual(saved, p) {
			t.Fatal(err)
		}
		return saved
	}
	prior := publish(spec)
	f := calendarWithdrawal()
	spec.Generation++
	spec.ParentSHA256 = prior.SHA256
	spec.Facts = []CalendarFact{f}
	held := publish(spec)
	if !reflect.DeepEqual(held.History[:len(prior.History)], prior.History) || prior.Days[0].SHA256 == held.Days[0].SHA256 ||
		!slices.Equal(prior.Days[1:], held.Days[1:]) {
		t.Fatal("history rewritten or untraceable correction")
	}
	revoke := CalendarFact{ID: "synthetic-revoke", Approval: "synthetic-review-2", Template: f.Template, Action: "revoke", Target: f.ID,
		EffectiveAt: f.EffectiveAt, ObservedAt: f.RevisedAt.Add(time.Second), ReceivedAt: f.RevisedAt.Add(2 * time.Second), RevisedAt: f.RevisedAt.Add(time.Minute)}
	spec.Generation++
	spec.ParentSHA256 = held.SHA256
	spec.Facts = append(spec.Facts, revoke)
	restored := publish(spec)
	for _, test := range []struct {
		known  time.Time
		status string
		amount int
	}{
		{f.ReceivedAt, "approved", 3120}, {f.RevisedAt, "withdrawn", 0}, {revoke.RevisedAt, "approved", 3120},
	} {
		r, ok := restored.At(f.Template, f.EffectiveAt, test.known)
		if !ok || r.Status != test.status || r.Purchase.Reserved != test.amount {
			t.Fatal(test, r)
		}
		r.Purchase.Reserved = 1234
		again, _ := restored.At(f.Template, f.EffectiveAt, test.known)
		if again.Purchase.Reserved != test.amount {
			t.Fatal("mutable history")
		}
	}
	current, ok := held.At(f.Template, f.RevisedAt, f.RevisedAt)
	if !ok || current.Status != "expired" {
		t.Fatal("late event replaced current state")
	}
	spec.Generation++
	spec.ParentSHA256 = restored.SHA256
	spec.Through = "2027-04-08"
	extended := publish(spec)
	if len(extended.Days) != 32 || !reflect.DeepEqual(extended.History[:len(restored.History)], restored.History) {
		t.Fatal("extension")
	}
	if _, err := LoadCalendar(dir, Binding{Tenant: "other", Region: b.Region, Site: b.Site, Residency: b.Residency}); !errors.Is(err, ErrScope) {
		t.Fatal(err)
	}
	old, err := os.ReadFile(calendarPath(dir, 4))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(calendarPath(dir, 4), bytes.Replace(old, []byte("3120"), []byte("3100"), 1), 0600); err != nil {
		t.Fatal(err)
	}
	fallback, err := LoadCalendar(dir, b)
	if !errors.Is(err, ErrCalendarFrozen) || !reflect.DeepEqual(fallback, restored) {
		t.Fatal("corruption fallback", err)
	}
	if _, err := PublishCalendar(dir, b, spec, extended.SHA256); !errors.Is(err, ErrCalendarFrozen) {
		t.Fatal("frozen publish", err)
	}
}

func TestBusinessCalendarRejectsInvalidInputs(t *testing.T) {
	b, base := calendarFixture()
	f := calendarWithdrawal()
	for name, mutate := range map[string]func(*CalendarSpec){
		"owner":         func(s *CalendarSpec) { s.Binding.Residency = "foreign" },
		"source":        func(s *CalendarSpec) { s.Source = "customer" },
		"null-seed":     func(s *CalendarSpec) { s.Seed = 0 },
		"unbounded":     func(s *CalendarSpec) { s.Through = "2027-08-01" },
		"zone":          func(s *CalendarSpec) { s.TimeZone = "Local" },
		"repeated":      func(s *CalendarSpec) { s.Holidays = []string{"2027-03-01", "2027-03-01"} },
		"wrong-parent":  func(s *CalendarSpec) { s.Generation = 2 },
		"no-approval":   func(s *CalendarSpec) { s.Facts = []CalendarFact{f}; s.Facts[0].Approval = "" },
		"invalid-clock": func(s *CalendarSpec) { s.Facts = []CalendarFact{f}; s.Facts[0].ReceivedAt = f.EffectiveAt },
		"expired-interval": func(s *CalendarSpec) {
			s.Facts = []CalendarFact{f}
			s.Facts[0].EffectiveAt = calendarClock("2027-02-22T12:00:00Z")
		},
		"duplicate": func(s *CalendarSpec) { s.Facts = []CalendarFact{f, f} },
		"unknown-target": func(s *CalendarSpec) {
			s.Facts = []CalendarFact{f}
			s.Facts[0].Action = "revoke"
			s.Facts[0].Target = "invalid"
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := base
			mutate(&s)
			if _, err := CompileCalendar(b, s); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	dir := calendarLab(t)
	if _, err := PublishCalendar(dir, b, base, strings.Repeat("1", 64)); err == nil {
		t.Fatal("unapproved")
	}
	if _, err := LoadCalendar(dir, b); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected write", err)
	}
	if _, err := LoadCalendar(".", b); err == nil {
		t.Fatal("relative path")
	}
	raw, _ := json.Marshal(base)
	for _, key := range []string{"seed", "Seed", "unknown"} {
		input := append([]byte(`{"`+key+`":1,`), raw[1:]...)
		var got CalendarSpec
		if Decode(bytes.NewReader(input), &got) == nil {
			t.Fatal("unsafe JSON", key)
		}
	}
}

func BenchmarkBusinessCalendar(b *testing.B) {
	home, spec := calendarFixture()
	b.ReportAllocs()
	for b.Loop() {
		p, err := CompileCalendar(home, spec)
		if err != nil || len(p.Days) != 30 {
			b.Fatal(err)
		}
	}
}

func TestBusinessCalendarTimeZones(t *testing.T) {
	b, spec := calendarFixture()
	spec.StartDate, spec.Through, spec.AuthorizedThrough = "2027-10-25", "2027-11-12", "2027-12-31"
	spec.Holidays = []string{}
	for zone, offsets := range map[string][2]int{
		"America/New_York": {-4 * 3600, -5 * 3600},
		"Europe/Berlin":    {2 * 3600, 3600},
		"Asia/Kathmandu":   {20700, 20700},
	} {
		t.Run(zone, func(t *testing.T) {
			spec.TimeZone = zone
			p, err := CompileCalendar(b, spec)
			if err != nil || len(p.Days) != 15 || p.Days[0].OffsetSeconds != offsets[0] || p.Days[14].OffsetSeconds != offsets[1] {
				t.Fatal("unexpected fall transition", err)
			}
			if err := p.Validate(b); err != nil {
				t.Fatal(err)
			}
			foreign := b
			foreign.Region = "other"
			if err := p.Validate(foreign); !errors.Is(err, ErrScope) {
				t.Fatal("accepted foreign binding", err)
			}
			at := p.History[0].EffectiveAt
			if _, ok := p.At(p.History[0].Template, at, at.Add(-time.Second)); ok {
				t.Fatal("read future revision")
			}
			for i := range p.History {
				if p.History[i].Purchase != nil {
					p.History[i].Purchase.Amount++
					break
				}
			}
			if err := p.Validate(b); !errors.Is(err, ErrCalendar) {
				t.Fatal("modified amount accepted", err)
			}
		})
	}
}

func TestBusinessCalendarConcurrentPublish(t *testing.T) {
	b, spec := calendarFixture()
	dir := calendarLab(t)
	first, err := CompileCalendar(b, spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = PublishCalendar(dir, b, spec, first.SHA256); err != nil {
		t.Fatal(err)
	}
	// A staged, unlinked file is not an approved revision.
	if err := privatefile.WriteExclusive(filepath.Join(dir, ".calendar-interrupted"), []byte("{")); err != nil {
		t.Fatal(err)
	}
	second := spec
	second.Generation, second.ParentSHA256 = 2, first.SHA256
	second.Through = "2027-04-08"
	backdated := second
	f := calendarWithdrawal()
	f.ReceivedAt, f.RevisedAt = f.ObservedAt, f.ObservedAt
	backdated.Facts = []CalendarFact{f}
	p, err := CompileCalendar(b, backdated)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PublishCalendar(dir, b, backdated, p.SHA256); !errors.Is(err, ErrRevision) {
		t.Fatal("rewrote sealed chronology", err)
	}
	gate := make(chan struct{})
	results := make(chan error, 2)
	for _, end := range []string{"2027-04-08", "2027-04-09"} {
		candidate := second
		candidate.Through = end
		next, err := CompileCalendar(b, candidate)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			<-gate
			_, err := PublishCalendar(dir, b, candidate, next.SHA256)
			results <- err
		}()
	}
	close(gate)
	winners, conflicts := 0, 0
	for range 2 {
		err := <-results
		if err == nil {
			winners++
		} else if errors.Is(err, ErrRevision) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	report, err := LoadCalendar(dir, b)
	if err != nil || report.Spec.Generation != 2 || winners != 1 || conflicts != 1 || report.Validate(b) != nil {
		t.Fatal(winners, conflicts, err)
	}
}

func BenchmarkBusinessCalendarRead(b *testing.B) {
	home, spec := calendarFixture()
	dir := filepath.Join(b.TempDir(), "lab")
	if err := privatefile.Mkdir(dir); err != nil {
		b.Fatal(err)
	}
	p, err := CompileCalendar(home, spec)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := PublishCalendar(dir, home, spec, p.SHA256); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		loaded, err := LoadCalendar(dir, home)
		if err != nil || loaded.SHA256 != p.SHA256 {
			b.Fatal(err)
		}
	}
}
