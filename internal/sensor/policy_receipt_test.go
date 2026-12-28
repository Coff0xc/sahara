package sensor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/model"
)

func TestPolicyReceiptNegotiationAndDowngrade(t *testing.T) {
	var calls int
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input heartbeatInput
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Errorf("heartbeat: %v", err)
		}
		calls++
		withReceipt := calls == 2 || calls == 3 || calls == 5
		if (input.PolicyReceipt != nil) != withReceipt {
			t.Errorf("call %d: unexpected receipt", calls)
		}
		if withReceipt && input.PolicyReceipt != nil {
			if input.PolicyReceipt.State != "live" || input.PolicyReceipt.Policy.Version != 3 {
				t.Errorf("invalid actual policy: %+v", input.PolicyReceipt)
			}
		}
		switch calls {
		case 1, 2, 4:
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "policy_receipt_version": 1})
		case 3:
			w.WriteHeader(http.StatusUnprocessableEntity)
		case 5:
			w.WriteHeader(http.StatusForbidden)
		default:
			t.Error("unexpected heartbeat retry")
		}
	}))
	defer hub.Close()
	now := time.Now()
	runtime := &Runtime{
		Config: config.Config{NodeID: "edge", SensorID: "edge-http", ControlURL: hub.URL},
		Client: hub.Client(), now: func() time.Time { return now },
		policySource: "control", policy: model.Policy{Version: 3, Mode: "observe"}, seen: now,
	}
	input := heartbeatInput{SensorID: "edge-http"}
	for _, expected := range []int{1, 2, 4, 5} {
		err := runtime.sendHeartbeat(t.Context(), input)
		if (expected == 5) != (err != nil) || calls != expected {
			t.Fatalf("call count=%d expected=%d error=%v", calls, expected, err)
		}
	}
}
