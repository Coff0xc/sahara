package control

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
)

func TestPilotLegacyHeartbeatsAndPrivateCounters(t *testing.T) {
	f := newControlFixture(t)
	msg := heartbeatInput{SensorID: "edge-01-http", Queue: &model.QueueUsage{Capacity: 100}}
	post := func(want int) string {
		t.Helper()
		res := f.request(t, http.MethodPost, "/internal/v1/heartbeat", f.node, msg)
		if res.Code != want {
			t.Fatalf("unexpected status %d", res.Code)
		}
		return res.Body.String()
	}
	health := func() string {
		res := f.request(t, http.MethodGet, "/api/v1/health", f.admin, nil)
		if res.Code != 200 {
			t.Fatal("health failed")
		}
		return res.Body.String()
	}
	if strings.Contains(post(200), "pilot_counters_version") || strings.Contains(health(), "pilot_version") {
		t.Fatal("unexpected pilot data")
	}
	count := int64(5)
	msg.Queue.Admission = &model.AdmissionCounters{TrackedSinceUS: time.Now().UnixMicro(), CapacityRefusals: &count}
	post(422)
	f.server.Config.PilotCounters = true
	if !strings.Contains(post(200), "pilot_counters_version") || !strings.Contains(health(), `"capacity_refusals":5`) {
		t.Fatal("no negotiated counters")
	}
	for _, path := range []string{"/healthz", "/readyz"} {
		response := f.request(t, http.MethodGet, path, "", nil)
		if strings.Contains(response.Body.String(), "pilot") || strings.Contains(response.Body.String(), "tracked_since") {
			t.Fatal("diagnostic exposed on public endpoint")
		}
	}
	count = -1
	post(422)
	msg.Queue.Admission.CapacityRefusals = nil
	post(422)
	msg.Queue.Admission = nil
	post(200)
	if strings.Contains(health(), "capacity_refusals") {
		t.Fatal("previously reported counters survived legacy heartbeat")
	}
	msg.SensorID = "edge-01-agent"
	msg.Queue = nil
	if strings.Contains(post(200), "pilot_counters_version") {
		t.Fatal("unrelated role subscribed")
	}
}
