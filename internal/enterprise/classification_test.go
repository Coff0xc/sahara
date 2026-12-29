package enterprise

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

func classificationFixture() (ClassificationWindow, ClassificationSample, time.Time) {
	s, e, a := eventFixture()
	w := ClassificationWindow{Version: ClassificationVersion, Scope: s, From: time.Unix(60, 0).UTC(), Until: time.Unix(660, 0).UTC()}
	for _, category := range classificationCategories {
		w.Coverage = append(w.Coverage, ClassificationCoverage{category, "complete"})
	}
	e.Origin, a.Origin = "exercise", "exercise"
	a.AlertID = ""
	e.Result = "success"
	e.Observation.EventID = uuid.MustParse("50000000-0000-4000-8000-000000000001")
	return w, ClassificationSample{"interaction", "low", e, &a}, time.Unix(720, 0).UTC()
}

func classificationNext(x ClassificationSample, n byte) ClassificationSample {
	x.Activity.Observation.EventID[15] = n
	x.Activity.Observed = x.Activity.Observed.Add(time.Duration(n) * time.Second)
	x.Activity.Received = x.Activity.Received.Add(time.Duration(n) * time.Second)
	return x
}

func TestClassificationSevenCategories(t *testing.T) {
	for _, tc := range []struct{ code, category, layer string }{
		{"interaction", "access", "observation"},
		{"interaction", "business", "observation"},
		{"event_risk", "association", "decision"},
		{"case_withdraw", "association", "case"},
		{"enterprise_inventory_updated", "management", "action"},
		{"advisory_review", "model", "decision"},
		{"ingress_health", "health", "observation"},
		{"evidence_requested", "collaboration", "action"},
	} {
		t.Run(tc.category+"-"+tc.layer, func(t *testing.T) {
			w, x, now := classificationFixture()
			x.Code = tc.code
			if tc.category == "business" {
				x.Activity.Observation.Target = "projects"
			}
			failed := classificationNext(x, 2)
			failed.Activity.Result = "failure"
			retry := x
			retry.Activity.Received = retry.Activity.Received.Add(7 * time.Minute)
			late := classificationNext(x, 3)
			late.Activity.Received = late.Activity.Observed.Add(301 * time.Second)
			input := []ClassificationSample{x, failed, retry, late}
			report, err := ClassifyEvents(w, input, now)
			if err != nil || report.Recorded != 3 || report.Replayed != 1 || report.Quarantined != 0 ||
				len(report.Groups) != 3 || report.VerifiedAlerts != 0 || len(report.Gaps) > 0 ||
				report.Groups[0].Timing != "on_time" || report.Groups[1].Result != "failure" || report.Groups[2].Timing != "late" ||
				(report.MonitorFailures == 1) != (tc.category == "health") {
				t.Fatal(report, err)
			}
			for _, g := range report.Groups {
				if g.Category != tc.category || g.Layer != tc.layer || g.Recorded != 1 || g.Index[0].EvidenceRef != g.Index[0].EventID {
					t.Fatal(g)
				}
			}
			for _, c := range report.Counts {
				want := 0
				if c.Category == tc.category {
					want = 3
				}
				if c.Total == nil || *c.Total != want || c.Status != "complete" {
					t.Fatal(c)
				}
			}
		})
	}
}

func TestClassificationStableLocalIndex(t *testing.T) {
	w, x, now := classificationFixture()
	y := classificationNext(x, 2)
	y.Activity.Observation.Evidence = "other-sealed-only"
	z := classificationNext(x, 3)
	z.Activity.Observation.Method = "HEAD"
	a := classificationNext(x, 4)
	a.Risk = "high"
	b := classificationNext(a, 5)
	c := classificationNext(x, 6)
	c.Activity.Clock = "uncertain"
	d := classificationNext(c, 7)
	e := classificationNext(x, 8)
	e.Activity.Observed = time.Unix(120, 0).UTC()
	e.Activity.Received = time.Unix(121, 0).UTC()
	f := classificationNext(x, 9)
	f.Activity.Observation.SessionKey = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaab"
	u := classificationNext(x, 10)
	u.Code = "case_opened"
	v := classificationNext(u, 11)
	input := []ClassificationSample{x, y, z, a, b, c, d, e, f, u, v}
	report, err := ClassifyEvents(w, input, now)
	if err != nil || len(report.Groups) != len(input)-1 || report.Recorded != len(input) {
		t.Fatal(report, err)
	}
	first := report.Groups[0]
	if first.Recorded != 2 || !first.First.Equal(x.Activity.Observed) || !first.Last.Equal(y.Activity.Observed) {
		t.Fatal(first)
	}
	ids := map[string]bool{}
	for _, group := range report.Groups {
		if group.Recorded != len(group.Index) {
			t.Fatal(group)
		}
		for _, ref := range group.Index {
			if ids[ref.EventID] || ref.EvidenceRef != ref.EventID {
				t.Fatal(ref)
			}
			ids[ref.EventID] = true
		}
	}
	for _, item := range input {
		if !ids[item.Activity.Observation.EventID.String()] {
			t.Fatal("lost observation")
		}
	}
	slices.Reverse(input)
	another, err := ClassifyEvents(w, input, now)
	if err != nil || !reflect.DeepEqual(report, another) {
		t.Fatal("order-dependent grouping", err)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{x.Activity.Observation.EventID.String(), w.Scope.Site, w.Scope.Lineage, x.Activity.Observation.Evidence,
		x.Activity.Observation.PeerRef, x.Activity.Observation.SessionKey, x.Activity.Observation.SensorID, x.Authority.SourceRef, "evidence_ref", "event_id"} {
		if bytes.Contains(raw, []byte(field)) {
			t.Fatal("local index disclosed")
		}
	}
}

func TestClassificationCoverageAndConflict(t *testing.T) {
	w, x, now := classificationFixture()
	w.Coverage = []ClassificationCoverage{{"access", "partial"}, {"health", "failed"}, {"model", "complete"}}
	other := classificationNext(x, 2)
	changed := x
	changed.Activity.Observation.Method = "HEAD"
	risk := x
	risk.Risk = "high"
	code := x
	code.Code = "case_opened"
	complete, _, _ := classificationFixture()
	isolated, err := ClassifyEvents(complete, []ClassificationSample{x, other, changed}, now)
	if err != nil || isolated.Displayed != 2 || isolated.Submitted != isolated.Recorded+isolated.Replayed+isolated.Quarantined ||
		!isolated.Groups[0].Conflict || isolated.Groups[1].Conflict {
		t.Fatal("conflict hidden by grouping", err)
	}
	got, err := ClassifyEvents(w, []ClassificationSample{x, x, other, changed, risk, code}, now)
	if err != nil || len(got.Groups) != 2 || got.Recorded != 2 || got.Replayed != 1 || got.Quarantined != 3 || len(got.Conflicts) != 3 || len(got.Gaps) != 6 {
		t.Fatal(got, err)
	}
	for _, c := range got.Counts {
		if c.Category == "model" {
			if c.Total == nil || *c.Total != 0 {
				t.Fatal("measured zero missing")
			}
		} else if c.Status != "unknown" || c.Total != nil {
			t.Fatal("unknown was changed to zero")
		}
	}
	for _, g := range got.Groups {
		if g.Risk != "low" || g.Layer != "observation" {
			t.Fatal("first record overwritten")
		}
	}
	w.Coverage = nil
	empty, err := ClassifyEvents(w, nil, now)
	if err != nil || len(empty.Gaps) != 7 || empty.Recorded != 0 {
		t.Fatal(empty, err)
	}
}

func TestClassificationTiming(t *testing.T) {
	w, x, now := classificationFixture()
	x.Activity.Received = x.Activity.Observed.Add(5 * time.Minute)
	uncertain := classificationNext(x, 2)
	zero := int64(0)
	x.Activity.ErrorMS = &zero
	boundary := classificationNext(uncertain, 3)
	boundary.Activity.Observed = w.From
	boundary.Activity.Received = w.From.Add(time.Second)
	pair := boundary
	pair.Activity.Observation.EventID[15] = 4
	missing := classificationNext(uncertain, 5)
	missing.Activity.ErrorMS = nil
	missing.Activity.Clock = "unknown"
	r, err := ClassifyEvents(w, []ClassificationSample{x, uncertain, boundary, pair, missing}, now)
	if err != nil || r.Displayed != 5 || r.Groups[2].Timing != "late" ||
		r.Groups[3].Timing != "unknown" || r.Groups[4].Timing != "unknown" {
		t.Fatal(r, err)
	}
}

func TestClassificationAuthorityAndBoundaries(t *testing.T) {
	w, x, now := classificationFixture()
	var input []ClassificationSample
	for i, origin := range []string{"exercise", "inspection", "test", "operations", "generation", "unknown", "interaction", "interaction"} {
		item := classificationNext(x, byte(i+2))
		a := *x.Authority
		item.Authority = &a
		item.Activity.Origin, a.Origin = origin, origin
		a.AlertID = "50000000-0000-4000-8000-000000000011"
		if origin != "interaction" {
			a.AlertID = uuid.NewString()
		}
		input = append(input, item)
	}
	report, err := ClassifyEvents(w, input, now)
	if err != nil || report.VerifiedAlerts != 1 || len(report.Groups) != len(input) {
		t.Fatal(report, err)
	}
	for _, change := range []func(*ClassificationWindow, *ClassificationSample){
		func(w *ClassificationWindow, _ *ClassificationSample) { w.Version = "other" },
		func(w *ClassificationWindow, _ *ClassificationSample) { w.Scope.Region = "other" },
		func(w *ClassificationWindow, _ *ClassificationSample) { w.Coverage[1] = w.Coverage[0] },
		func(w *ClassificationWindow, _ *ClassificationSample) { w.Until = now.Add(time.Hour) },
		func(w *ClassificationWindow, x *ClassificationSample) { x.Activity.Observed = w.Until },
		func(w *ClassificationWindow, x *ClassificationSample) {
			x.Activity.Observed = w.From.Add(-time.Nanosecond)
		},
		func(_ *ClassificationWindow, x *ClassificationSample) { x.Activity.Received = now.Add(time.Second) },
		func(_ *ClassificationWindow, x *ClassificationSample) { x.Risk = "none" },
		func(_ *ClassificationWindow, x *ClassificationSample) { x.Code = "unmapped" },
		func(_ *ClassificationWindow, x *ClassificationSample) { x.Code = "ssh_closed" },
		func(_ *ClassificationWindow, x *ClassificationSample) {
			x.Authority = nil
			x.Activity.Origin = "interaction"
		},
		func(_ *ClassificationWindow, x *ClassificationSample) {
			x.Activity.Origin = "interaction"
			x.Authority.Origin = "interaction"
			x.Code = "heartbeat"
		},
	} {
		window, item, _ := classificationFixture()
		change(&window, &item)
		if bad, err := ClassifyEvents(window, []ClassificationSample{item}, now); err == nil || len(bad.Groups) != 0 {
			t.Fatal("accepted invalid sample or window")
		}
	}
}

func BenchmarkClassification(b *testing.B) {
	w, x, now := classificationFixture()
	x.Activity.Observation.Signals = nil
	input := make([]ClassificationSample, 1024)
	for i := range input {
		item := x
		item.Activity.Observation.EventID[14] = byte((i + 1) >> 8)
		item.Activity.Observation.EventID[15] = byte(i + 1)
		input[i] = item
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r, err := ClassifyEvents(w, input, now)
		if err != nil || r.Recorded != 1024 || len(r.Groups) != 1 || len(r.Groups[0].Index) != 1024 {
			b.Fatal(err)
		}
	}
}
