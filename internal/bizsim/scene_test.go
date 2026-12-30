package bizsim

import (
	"slices"
	"testing"
	"time"
)

func replayPlan() Scene {
	s := Scene{Version: 5, Seed: 227, StartUnix: 1800000000, TickSeconds: 30, Events: []SceneEvent{
		{Group: "commerce", Kind: "surge", Duration: 12, Percent: 60},
		{Group: "logistics", Kind: "slowdown", Tick: 5, Duration: 16, Percent: 50, Parent: 1},
		{Group: "support", Kind: "surge", Tick: 10, Duration: 20, Percent: 20, Parent: 2},
	}}
	for _, group := range sceneGroups {
		s.Industries = append(s.Industries, Industry{Group: group, Demand: 70, Capacity: 72})
	}
	return s
}

func TestScenePlanBounds(t *testing.T) {
	valid := replayPlan()
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for i, change := range []func(*Scene){
		func(s *Scene) { s.Version = 0 },
		func(s *Scene) { s.Seed = -1 },
		func(s *Scene) { s.StartUnix = 0 },
		func(s *Scene) { s.TickSeconds = 1 },
		func(s *Scene) { s.Industries[0] = s.Industries[1] },
		func(s *Scene) { s.Industries[1].Demand = 101 },
		func(s *Scene) { s.Industries[1].Capacity = 10 },
		func(s *Scene) { s.Events = nil },
		func(s *Scene) { s.Events[0].Kind = "approve" },
		func(s *Scene) { s.Events[1].Group = "external" },
		func(s *Scene) { s.Events[1].Tick = 140 },
		func(s *Scene) { s.Events[1].Duration = 25 },
		func(s *Scene) { s.Events[1].Parent = 2 },
		func(s *Scene) { s.Events[1].Percent = 61 },
		func(s *Scene) { s.Events[1].Tick = 0 },
		func(s *Scene) { s.Events = append(s.Events, s.Events[0]) },
	} {
		s := valid.Clone()
		change(&s)
		if s.Validate() == nil || s.At("commerce", 1) != (Pulse{}) {
			t.Fatal("accepted invalid scene", i)
		}
	}
	if valid.Validate() != nil {
		t.Fatal("clone leaked changes")
	}
	for _, tc := range []struct{ seconds, want int64 }{{-30, 0}, {0, 0}, {29, 0}, {30, 1}, {60, 2}} {
		if valid.Tick(time.Unix(valid.StartUnix+tc.seconds, 0)) != tc.want {
			t.Fatal(tc)
		}
	}
}

func TestSceneReplayQueue(t *testing.T) {
	s := replayPlan()
	// Cover both a steadily growing queue and one that drains between events.
	s.Industries[3].Capacity = 35
	twin := s.Clone()
	slices.Reverse(twin.Industries)
	for _, group := range sceneGroups {
		var pending, arrivals int
		for tick := int64(0); tick < 4*SceneCycle+7; tick++ {
			p := s.At(group, tick)
			arrivals += p.Demand
			pending += p.Demand
			if p.Completed != min(pending, p.Capacity) || p.Demand < 1 || p.Capacity < 1 {
				t.Fatal("invalid throughput", group, tick, p)
			}
			pending -= p.Completed
			if pending != p.Backlog || s.Arrivals(group, tick) != int64(arrivals) || twin.At(group, tick) != p {
				t.Fatal("replay mismatch", group, tick, p, pending)
			}
		}
	}
	if p := s.At("logistics", SceneCycle+5); p.Kind != "slowdown" || p.Capacity != 36 || p.Backlog == 0 {
		t.Fatal("missing disruption", p)
	}
	if p := s.At("commerce", 0); p.Kind != "surge" || p.Demand <= 70 {
		t.Fatal("missing surge", p)
	}
	if s.At("commerce", 12).Kind != "steady" || s.At("unknown", 0) != (Pulse{}) {
		t.Fatal("bad boundary")
	}
	if s.At("support", 200000000).Backlog <= 0 {
		t.Fatal("lost long-running backlog")
	}
	s.Seed++
	if s.At("commerce", 0) == twin.At("commerce", 0) {
		t.Fatal("seed ignored")
	}
}
