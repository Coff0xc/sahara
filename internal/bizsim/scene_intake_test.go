package bizsim

import (
	"slices"
	"testing"
)

func TestSceneIntakeQuotas(t *testing.T) {
	s := replayPlan()
	const resource = "coldchain-crossdock"
	if old := s.Intake("logistics", 3, resource); old != (IntakePolicy{}) {
		t.Fatal("legacy intake changed")
	}
	g := &s.Industries[1]
	for _, pair := range [][2]int{{0, 5}, {1, 0}, {4, 20}, {2, 4}, {3, 61}} {
		g.Variant, g.ReviewPercent = pair[0], pair[1]
		if s.Validate() == nil || s.Intake(g.Group, 4, resource) != (IntakePolicy{}) {
			t.Fatal("accepted invalid policy", pair)
		}
	}
	for rate := 5; rate <= 60; rate++ {
		g.Variant, g.ReviewPercent = 2, rate
		n := 0
		for tick := int64(117); tick < 217; tick++ {
			q := s.Intake(g.Group, tick, resource)
			if q.Variant != 2 || q != s.Clone().Intake(g.Group, tick+100, resource) {
				t.Fatal("unstable quota")
			}
			if q.Review {
				n++
			}
		}
		if n != rate {
			t.Fatal("incorrect quota", n, rate)
		}
	}
	g.ReviewPercent = 23
	different := false
	for tick := int64(0); tick < 100; tick++ {
		q := s.Intake(g.Group, tick, resource)
		r, ok := s.SampleIntake(resource, tick)
		if !ok || r.Fields["band"] != "2至8" || (r.State == "intake_review") != q.Review {
			t.Fatal("sample disagrees with intake", tick, r.State)
		}
		different = different || q.Review != s.Intake(g.Group, tick, "coldchain-readings").Review
	}
	if !different {
		t.Fatal("resource phases identical")
	}
}

func TestSceneStablePreferences(t *testing.T) {
	for _, tc := range []struct{ id, key, routine, complex string }{
		{"coldchain-crossdock", "band", "15至25", "2至8"},
		{"database-replicas", "tier", "250毫秒", "200毫秒"},
		{"cloud-billing-estimate", "account", "日常", "专项"},
		{"paper-packing", "wrapper", "牛皮纸", "防潮膜"},
		{"internet-content-review", "category", "资讯", "专题"},
	} {
		p, ok := Profile(tc.id)
		if !ok {
			t.Fatal(tc.id)
		}
		i := slices.IndexFunc(p.Steps[0].Fields, func(f Field) bool { return f.Key == tc.key })
		if i < 0 {
			t.Fatal(tc.id, tc.key)
		}
		f := p.Steps[0].Fields[i]
		for _, v := range []int{1, 3} {
			q := IntakePolicy{resource: tc.id, Variant: v}
			want := tc.routine
			if v == 3 {
				want = tc.complex
			}
			before, ok := q.Prefer(f)
			f.Label = "localized label"
			slices.Reverse(f.Options)
			after, ok2 := q.Prefer(f)
			if !ok || !ok2 || before != want || after != want {
				t.Fatal(tc.id, before, after, want)
			}
		}
	}
	q := IntakePolicy{resource: "internet-content-review", Variant: 1}
	if _, ok := q.Prefer(Field{Key: "category", Options: []string{"离线", "采样缺口"}}); ok {
		t.Fatal("unrelated option selected")
	}
}

func TestSceneCycleInputIsolation(t *testing.T) {
	s := replayPlan()
	const tick = SceneCycle*1000 + 7
	before := s.At("logistics", tick)
	s.Events[1].Percent = 10
	after := s.At("logistics", tick)
	if before.Capacity == after.Capacity {
		t.Fatal("event mutation reused a cached curve")
	}
	s.Industries[1].Capacity = 35
	if p := s.At("logistics", tick); p.Backlog <= after.Backlog {
		t.Fatal("same version reused another industry curve")
	}
	if replayPlan().At("logistics", tick) != before {
		t.Fatal("plan changed after slot replacement")
	}
}

func BenchmarkSceneReplay(b *testing.B) {
	s := replayPlan()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		tick := int64(200000000 + i%144)
		s.At("logistics", tick)
		s.Arrivals("logistics", tick)
	}
}
