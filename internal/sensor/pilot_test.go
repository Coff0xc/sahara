package sensor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/model"
)

func TestPilotNegotiatedCounters(t *testing.T) {
	var calls atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m heartbeatInput
		if r.URL.Path != "/internal/v1/heartbeat" || json.NewDecoder(r.Body).Decode(&m) != nil || m.Queue == nil {
			t.Error("bad heartbeat")
			w.WriteHeader(400)
			return
		}
		n := calls.Add(1)
		if (m.Queue.Admission != nil) != (n == 3 || n == 4) {
			t.Error("unexpected pilot counter", n)
		}
		if n == 3 && (m.Queue.Admission == nil || m.Queue.Admission.TrackedSinceUS <= 0 || m.Queue.Admission.CapacityRefusals == nil || *m.Queue.Admission.CapacityRefusals != 8) {
			t.Error("missing durable counters")
		}
		switch n {
		case 2, 3, 6:
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "pilot_counters_version": 1})
		case 4:
			w.WriteHeader(http.StatusUnprocessableEntity)
		default:
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		}
	}))
	defer hub.Close()
	q, err := delivery.OpenOutbox(t.Context(), filepath.Join(t.TempDir(), "outbox.db"), 100)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	if _, err := q.DB.Exec("UPDATE outbox_recovery SET capacity_refusals=8"); err != nil {
		t.Fatal(err)
	}
	v := &Runtime{Config: config.Config{NodeID: "node", SensorID: "node-http", ControlURL: hub.URL}, Client: hub.Client(), Outbox: q}
	m := heartbeatInput{SensorID: "node-http", Queue: &model.QueueUsage{Capacity: 100}}
	for _, want := range []int32{1, 2, 3, 5, 6} {
		if err := v.sendHeartbeat(t.Context(), m); err != nil || calls.Load() != want || m.Queue.Admission != nil {
			t.Fatal("heartbeat extension", want, err)
		}
	}
	m.SensorID = "node-agent"
	if err := v.sendHeartbeat(t.Context(), m); err != nil || calls.Load() != 7 {
		t.Fatal("other protocol heartbeat", err)
	}
}
