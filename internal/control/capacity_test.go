package control

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
)

func TestCapacityMetricsReflectFreshRegisteredQueueReports(t *testing.T) {
	f := newControlFixture(t)
	missing := f.request(t, http.MethodGet, "/metrics", f.admin, nil).Body.String()
	if !strings.Contains(missing, "sahara_collector_queue_reporting 0\n") ||
		strings.Contains(missing, "sahara_events_exhaustion_seconds 0\n") {
		t.Fatal(missing)
	}
	input := heartbeatInput{SensorID: "edge-01-http", Pending: 4, Queue: &model.QueueUsage{
		Capacity: 20, Ordinary: model.QueueLane{Depth: 4, Oldest: time.Now().Add(-time.Minute).Unix()},
		Refused: 1, ReplayFailure: 2,
	}}
	input.Pending = 3
	if got := f.request(t, http.MethodPost, "/internal/v1/heartbeat", f.node, input); got.Code != http.StatusUnprocessableEntity {
		t.Fatal(got.Code, got.Body.String())
	}
	input.Pending = 4
	if got := f.request(t, http.MethodPost, "/internal/v1/heartbeat", f.node, input); got.Code != http.StatusOK {
		t.Fatal(got.Code, got.Body.String())
	}
	scrape := f.request(t, http.MethodGet, "/metrics", f.admin, nil)
	for _, needle := range []string{
		`sahara_collector_queue_depth{node="edge-01",protocol="http",lane="ordinary"} 4`,
		`sahara_collector_queue_remaining{node="edge-01",protocol="http",lane="ordinary"} 16`,
		`sahara_collector_queue_refusals_total{node="edge-01",protocol="http"} 1`,
		`sahara_collector_replay_failures_total{node="edge-01",protocol="http"} 2`,
		"sahara_collector_queue_reporting 1\n",
		"sahara_notification_failed_backlog 0\n",
		"sahara_notification_delivery_delay_seconds_count 0\n",
	} {
		if scrape.Code != http.StatusOK || !strings.Contains(scrape.Body.String(), needle) {
			t.Fatalf("missing %q in %d: %s", needle, scrape.Code, scrape.Body.String())
		}
	}
	const oldestKey = `sahara_collector_queue_oldest_seconds{node="edge-01",protocol="http",lane="ordinary"} `
	_, oldest, _ := strings.Cut(scrape.Body.String(), oldestKey)
	age, _, _ := strings.Cut(oldest, "\n")
	value, err := strconv.Atoi(age)
	if err != nil || value < 60 || value >= 150 {
		t.Fatalf("invalid oldest age %q: %v", age, err)
	}
	input.Queue = nil
	if got := f.request(t, http.MethodPost, "/internal/v1/heartbeat", f.node, input); got.Code != http.StatusOK {
		t.Fatal(got.Code, got.Body.String())
	}
	legacy := f.request(t, http.MethodGet, "/metrics", f.admin, nil).Body.String()
	if strings.Contains(legacy, `sahara_collector_queue_depth{`) || !strings.Contains(legacy, "sahara_collector_queue_reporting 0\n") {
		t.Fatal(legacy)
	}
}
