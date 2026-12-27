package sensor

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
)

func TestListenerTrafficNegotiationAndDowngrade(t *testing.T) {
	var calls atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data map[string]json.RawMessage
		if r.Method != "POST" || r.URL.Path != "/internal/v1/heartbeat" || json.NewDecoder(r.Body).Decode(&data) != nil {
			t.Error("invalid heartbeat")
		}
		n := calls.Add(1)
		_, withTraffic := data["listener_traffic"]
		if withTraffic != (n == 3 || n == 4 || n == 7) {
			t.Error("unexpected traffic capability", n)
		}
		switch n {
		case 2, 3, 6:
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "listener_traffic_version": 1})
		case 4:
			w.WriteHeader(422) // downgraded strict legacy control
		case 7:
			w.WriteHeader(403) // never retry authorization failures
		default:
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		}
	}))
	defer hub.Close()
	v := &Runtime{Config: config.Config{NodeID: "edge", SensorID: "edge-http", ControlURL: hub.URL}, Client: hub.Client()}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	v.Traffic.Listener("http", l)
	in := heartbeatInput{SensorID: "edge-http"}
	for _, want := range []int32{1, 2, 3, 5, 6, 7} {
		err := v.sendHeartbeat(t.Context(), in)
		if (err != nil) != (want == 7) || calls.Load() != want {
			t.Fatal(want, calls.Load(), err)
		}
	}
	v.Config.NodeID = ""
	if err := v.sendHeartbeat(t.Context(), in); err != nil || calls.Load() != 8 {
		t.Fatal("legacy sensor", err)
	}
}
