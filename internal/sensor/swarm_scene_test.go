package sensor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func syntheticSceneUpdate() *swarm.SceneUpdate {
	s := bizsim.Scene{Version: 3, StartUnix: 1800000000, Seed: 97, TickSeconds: 10, Events: []bizsim.SceneEvent{
		{Group: "commerce", Kind: "surge", Duration: 5, Percent: 40},
	}}
	for _, g := range []string{"manufacturing", "logistics", "support", "hospitality", "commerce", "operations"} {
		s.Industries = append(s.Industries, bizsim.Industry{Group: g, Demand: 50, Capacity: 60})
	}
	return &swarm.SceneUpdate{Revision: 6, Unix: s.StartUnix + 30, Active: &s}
}

func TestBusinessSceneClock(t *testing.T) {
	now := time.Unix(1800000500, 0)
	v := &Runtime{now: func() time.Time { return now }}
	p := &swarm.Program{Revision: 7, Generation: 1, Services: []string{"crm"}, Scene: syntheticSceneUpdate()}
	v.swarm.apply(p, now)
	p.Scene.Active.Industries[0].Demand = 0
	now = now.Add(10 * time.Second)
	s, at := v.businessClock()
	if s.Validate() != nil || s.Tick(at) != 4 {
		t.Fatal("node drift or aliased plan", s, at)
	}
	s.Events[0].Kind = "write"
	now = now.Add(-8 * time.Second)
	p.Scene = syntheticSceneUpdate()
	v.swarm.apply(p, now)
	s, at = v.businessClock()
	if s.Tick(at) != 4 || s.Validate() != nil {
		t.Fatal("clock reversed or read copy leaked")
	}
	p.Scene = &swarm.SceneUpdate{Revision: 7, Unix: 1800000040}
	v.swarm.apply(p, now)
	p.Scene = syntheticSceneUpdate()
	v.swarm.apply(p, now)
	if c := v.sceneReceipt(v.swarm.snapshot()); c == nil || c.Version != 0 || c.Revision != 7 {
		t.Fatal("withdrawal reverted", c)
	}
	p.Scene.Revision = 8
	v.swarm.apply(p, now)
	if c := v.sceneReceipt(v.swarm.snapshot()); c == nil || c.Version != 3 || c.Revision != 8 {
		t.Fatal("failed to reactivate", c)
	}
	now = now.Add(policyStaleAfter + time.Second)
	if s, _ := v.businessClock(); s.Version != 0 {
		t.Fatal("expired")
	}
	p.Scene.Active.Events[0].Kind = "write"
	v.swarm.apply(p, now)
	if s, _ := v.businessClock(); s.Version != 0 || v.sceneReceipt(v.swarm.snapshot()) != nil {
		t.Fatal("invalid plan accepted")
	}
}

func TestBusinessSceneHeartbeat(t *testing.T) {
	var calls atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input heartbeatInput
		if json.NewDecoder(r.Body).Decode(&input) != nil {
			t.Error("invalid heartbeat")
		}
		p := swarm.Program{Generation: 2, Revision: 1, Services: []string{"crm"}}
		switch calls.Add(1) {
		case 1:
			p.Scene = syntheticSceneUpdate()
		case 2:
			if input.Swarm == nil || input.Swarm.Scene == nil || input.Swarm.Scene.Version != 3 || input.Swarm.Scene.Tick != 3 || !input.Swarm.Valid() {
				t.Error("missing applied scene")
			}
			w.WriteHeader(422)
			return
		default:
			if input.Swarm == nil || input.Swarm.Scene != nil || input.SwarmSlots == nil {
				t.Error("legacy retry discarded capacity or kept receipt")
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "swarm": p, "swarm_slots_version": 1})
	}))
	defer hub.Close()
	v := &Runtime{Config: config.Config{NodeID: "edge", SensorID: "edge-http", ControlURL: hub.URL, SwarmSlots: 1}, Client: hub.Client(), now: func() time.Time { return time.Unix(1800000500, 0) }}
	for _, version := range []int{3, 0, 0} {
		if err := v.sendHeartbeat(t.Context(), heartbeatInput{SensorID: "edge-http"}); err != nil {
			t.Fatal(err)
		}
		if s, _ := v.businessClock(); s.Version != version {
			t.Fatal("wrong active scene", s.Version)
		}
	}
	if calls.Load() != 4 {
		t.Fatal("unexpected retries", calls.Load())
	}
}
func TestBusinessSceneHTTPProjection(t *testing.T) {
	v := newSensorFixture(t, false, 120).runtime
	item, _ := swarm.Lookup("retail-sales-summary")
	p := &swarm.Program{Revision: 4, Generation: 1, Services: []string{item.ID}, CheckVersion: 1, Scene: syntheticSceneUpdate(), Language: "en"}
	v.swarm.apply(p, v.now())
	read := func() string {
		w := performRequest(v, "GET", item.Path, nil, "192.0.2.29:1234", nil)
		if w.Code != 200 {
			t.Fatal("read failed", w.Code)
		}
		return w.Body.String()
	}
	if report := v.swarmSnapshot(); report == nil || report.Checks != 1 || len(report.Failures) > 0 || report.Counts[item.ID] != 0 {
		t.Fatal("self-check", report)
	}
	a := read()
	if a == swarm.Render(item, "en") {
		t.Fatal("no projection")
	}
	p.Scene.Unix += 20
	v.swarm.apply(p, v.now())
	b := read()
	var before, after struct {
		Receipts   int64
		Simulation struct {
			Tick      int64
			Projected bool
		}
	}
	if json.Unmarshal([]byte(a), &before) != nil || json.Unmarshal([]byte(b), &after) != nil || !before.Simulation.Projected || after.Simulation.Tick != before.Simulation.Tick+2 || before.Receipts >= after.Receipts {
		t.Fatal("snapshot did not advance", before, after)
	}
	p.Scene = &swarm.SceneUpdate{Revision: 7, Unix: p.Scene.Unix}
	v.swarm.apply(p, v.now())
	if read() != swarm.Render(item, "en") {
		t.Fatal("withdrawal did not restore catalog")
	}
}
