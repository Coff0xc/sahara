package sensor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/swarm"
	"github.com/google/uuid"
)

func TestSwarmReadRetention(t *testing.T) {
	s := &swarmRuntime{}
	p := swarm.Program{ReadResultsVersion: 1, Revision: 1, Generation: 1, Services: []string{"crm"}}
	s.apply(&p, time.Now())
	entry := swarm.ReadOutcome{Revision: 1, Service: "crm", Method: "GET", State: "write_failed", Reason: "short_write", EventID: uuid.NewString()}
	s.completeRead(1, entry)
	first := s.snapshot()
	for range swarm.RecentReadLimit {
		entry.EventID = uuid.NewString()
		s.completeRead(1, entry)
	}
	now := s.snapshot()
	if !now.Valid() || len(now.ReadResults.Recent) != swarm.RecentReadLimit || now.ReadResults.WriteFailed != swarm.RecentReadLimit+1 ||
		len(first.ReadResults.Recent) != 1 || first.ReadResults.Recent[0].EventID == now.ReadResults.Recent[0].EventID || first.ReadResults.WriteFailed != 1 {
		t.Fatal("incorrect retention window or snapshot mutated")
	}
	p.Generation = 2
	s.apply(&p, time.Now())
	entry.State, entry.Reason = "write_succeeded", "receipt_unknown"
	s.completeRead(1, entry)
	if got := s.snapshot(); got.Counts["crm"] != 0 || got.ReadResults != nil {
		t.Fatal("old writer credited replacement assignment")
	}
}

func TestSwarmReadNegotiation(t *testing.T) {
	var calls atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body heartbeatInput
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("bad request")
		}
		n := calls.Add(1)
		// First three calls use a legacy hub. The third advertises support,
		// the fourth simulates a rollback, and the fifth must omit results.
		if (n > 1) != (body.Swarm != nil) || (body.Swarm != nil && (body.Swarm.ReadResults != nil) != (n == 4)) {
			t.Errorf("unexpected read results at call %d", n)
		}
		if n == 4 {
			w.WriteHeader(422)
			return
		}
		p := swarm.Program{Revision: 1, Generation: 1, Services: []string{"crm"}}
		if n == 3 {
			p.ReadResultsVersion = 1
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "swarm": p})
	}))
	defer hub.Close()
	v := &Runtime{Config: config.Config{NodeID: "edge", SensorID: "edge-http", ControlURL: hub.URL, SwarmSlots: 1}, Client: hub.Client()}
	for _, want := range []int32{1, 2, 3, 5, 6} {
		v.swarm.completeRead(1, swarm.ReadOutcome{Revision: 1, Service: "crm", Method: "GET", State: "write_succeeded", Reason: "receipt_unknown", EventID: uuid.NewString()})
		if err := v.sendHeartbeat(t.Context(), heartbeatInput{SensorID: "edge-http"}); err != nil || calls.Load() != want {
			t.Fatal(err, calls.Load(), want)
		}
	}
}
