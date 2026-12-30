package bizsim

import (
	"errors"
	"slices"
	"sync/atomic"
	"time"
)

// A Scene is data only. Version, Seed and StartUnix are assigned by control.
// Events repeat every 144 ticks. Work still waiting crosses cycle boundaries.
type Scene struct {
	Version     int          `json:"version"`
	Seed        int64        `json:"seed"`
	StartUnix   int64        `json:"start_unix"`
	TickSeconds int          `json:"tick_seconds"`
	Industries  []Industry   `json:"industries"`
	Events      []SceneEvent `json:"events"`
}

type Industry struct {
	Group         string `json:"group"`
	Demand        int    `json:"demand"`
	Capacity      int    `json:"capacity"`
	Variant       int    `json:"variant,omitempty"`
	ReviewPercent int    `json:"review_percent,omitempty"`
}

type SceneEvent struct {
	Group    string `json:"group"`
	Kind     string `json:"kind"`
	Tick     int64  `json:"tick"`
	Duration int    `json:"duration"`
	Percent  int    `json:"percent"`
	Parent   int    `json:"parent,omitempty"` // one-based index of a preceding event
}

type Pulse struct {
	Demand    int    `json:"demand"`
	Capacity  int    `json:"capacity"`
	Completed int    `json:"completed"`
	Backlog   int    `json:"backlog"`
	Kind      string `json:"kind"`
}

const SceneCycle int64 = 144

var sceneGroups = [...]string{"manufacturing", "logistics", "hospitality", "support", "commerce", "operations"}

func (s Scene) Clone() Scene {
	s.Industries = slices.Clone(s.Industries)
	s.Events = slices.Clone(s.Events)
	return s
}

func (s Scene) Validate() error {
	if s.Version < 1 || s.Version > 2147483647 || s.Seed < 1 || s.Seed > 2147483647 ||
		s.StartUnix < 1577836800 || s.StartUnix >= 4102444800 || s.TickSeconds < 10 || s.TickSeconds > 3600 ||
		len(s.Industries) != len(sceneGroups) || len(s.Events) < 1 || len(s.Events) > 12 {
		return errors.New("invalid scene bounds")
	}
	var seen [len(sceneGroups)]bool
	for _, g := range s.Industries {
		i := slices.Index(sceneGroups[:], g.Group)
		if i < 0 || seen[i] || g.Demand < 5 || g.Demand > 100 || g.Capacity < 5 || g.Capacity > 100 || g.Demand > 2*g.Capacity {
			return errors.New("invalid scene industry")
		}
		if (g.Variant != 0 || g.ReviewPercent != 0) && (g.Variant < 1 || g.Variant > 3 || g.ReviewPercent < 5 || g.ReviewPercent > 60) {
			return errors.New("invalid scene intake")
		}
		seen[i] = true
	}
	for i, e := range s.Events {
		if !slices.Contains(sceneGroups[:], e.Group) || e.Kind != "surge" && e.Kind != "slowdown" ||
			e.Tick < 0 || e.Tick >= SceneCycle || e.Duration < 1 || e.Duration > 24 || e.Tick+int64(e.Duration) > SceneCycle || e.Percent < 5 || e.Percent > 60 ||
			e.Parent < 0 || e.Parent > i || e.Parent != 0 && (s.Events[e.Parent-1].Tick >= e.Tick || s.Events[e.Parent-1].Group == e.Group) {
			return errors.New("invalid scene event")
		}
		for _, other := range s.Events[:i] {
			if e.Group == other.Group && (inWindow(e, other.Tick) || inWindow(other, e.Tick)) {
				return errors.New("overlapping scene events")
			}
		}
	}
	return nil
}

func inWindow(e SceneEvent, t int64) bool {
	return t >= e.Tick && t-e.Tick < int64(e.Duration)
}

func (s Scene) Tick(now time.Time) int64 {
	if s.Version < 1 || s.TickSeconds < 10 || now.Unix() <= s.StartUnix {
		return 0
	}
	return (min(now.Unix(), int64(4102444800)) - s.StartUnix) / int64(s.TickSeconds)
}

// EventAt returns the index used by Parent, or zero in steady state.
func (s Scene) EventAt(group string, tick int64) int {
	for i, e := range s.Events {
		if e.Group == group && inWindow(e, tick%SceneCycle) {
			return i + 1
		}
	}
	return 0
}

// Baseline demand follows a seeded shift curve, stable across nodes and
// independent of read order. Events change arrivals or service, never records.
func (s Scene) load(g Industry, phase, t int64) Pulse {
	distance := (phase+t)%SceneCycle - SceneCycle/2
	if distance < 0 {
		distance = -distance
	}
	factor := 100 - distance/3
	p := Pulse{Demand: max(1, (g.Demand*int(factor)+50)/100), Capacity: g.Capacity, Kind: "steady"}
	if n := s.EventAt(g.Group, t); n != 0 {
		e := s.Events[n-1]
		p.Kind = e.Kind
		if e.Kind == "surge" {
			p.Demand += (p.Demand*e.Percent + 99) / 100
		} else {
			p.Capacity = max(1, p.Capacity-(p.Capacity*e.Percent+99)/100)
		}
	}
	return p
}

// At evaluates a validated scene without advancing a shared clock.
func (s Scene) At(group string, tick int64) Pulse {
	p, _ := s.evaluate(group, tick)
	return p
}

// Arrivals includes all demand from tick zero through the given tick.
func (s Scene) Arrivals(group string, tick int64) int64 {
	_, n := s.evaluate(group, tick)
	return n
}

func (s Scene) evaluate(group string, tick int64) (Pulse, int64) {
	idx := slices.Index(sceneGroups[:], group)
	if idx < 0 || tick < 0 || tick > 410244480 || s.Validate() != nil {
		return Pulse{}, 0
	}
	var g Industry
	for _, candidate := range s.Industries {
		if candidate.Group == group {
			g = candidate
			break
		}
	}
	phase := (s.Seed*37 + int64(idx)*23) % SceneCycle
	cycles, t := tick/SceneCycle, tick%SceneCycle
	p := s.load(g, phase, t)
	var queue, arrivals int64
	if tick > 0 {
		c := s.cycle(idx, g, phase)
		last := c.prefix[SceneCycle]
		if cycles > 0 {
			queue = last.pending + (cycles-1)*max(0, last.net)
		}
		before := c.prefix[t]
		queue = max(before.pending, queue+before.net)
		arrivals = cycles*last.arrivals + before.arrivals
	}
	queue += int64(p.Demand)
	p.Completed = int(min(queue, int64(p.Capacity)))
	queue -= int64(p.Completed)
	p.Backlog = int(min(queue, int64(^uint(0)>>1)))
	return p, arrivals + int64(p.Demand)
}

// Every prefix maps an initial queue q to max(pending, q+net).
// Store only synthetic curve data. Even across sites sharing a version,
// a cache hit requires equality of all inputs used by load, not a hash.
type sceneCycleIndex struct {
	phase    int64
	industry Industry
	events   []SceneEvent
	prefix   [SceneCycle + 1]struct{ arrivals, net, pending int64 }
}

// Fixed slots keep memory bounded. Readers see immutable completed indexes.
var sceneCycles [len(sceneGroups)][16]atomic.Pointer[sceneCycleIndex]

func (s Scene) cycle(idx int, g Industry, phase int64) *sceneCycleIndex {
	slots := &sceneCycles[idx]
	slot := &slots[phase%int64(len(slots))]
	if c := slot.Load(); c != nil && c.phase == phase && c.industry == g && slices.Equal(c.events, s.Events) {
		return c
	}
	c := &sceneCycleIndex{phase: phase, industry: g, events: slices.Clone(s.Events)}
	for t := int64(0); t < SceneCycle; t++ {
		p := s.load(g, phase, t)
		delta := int64(p.Demand - p.Capacity)
		prev, next := c.prefix[t], &c.prefix[t+1]
		next.arrivals = prev.arrivals + int64(p.Demand)
		next.net = prev.net + delta
		next.pending = max(0, prev.pending+delta)
	}
	slot.Store(c)
	return c
}
