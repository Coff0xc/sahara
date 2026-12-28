package control

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/testutil"
	"github.com/google/uuid"
)

func TestReplicaLossAdvisesRetryAndCountsRefusals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "replica.db")
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) { cfg.RecoveryReplica = path })
	o := model.Observation{EventID: uuid.New(), SensorID: "edge-01-http", SessionKey: strings.Repeat("b", 64),
		PeerRef: strings.Repeat("e", 24), Transport: "http", Target: "root", Method: "GET", Respond: true}
	before := f.server.Store.WriteWait().Starts
	for _, route := range []string{"/metrics", "/api/v1/overview"} {
		if res := f.request(t, http.MethodGet, route, f.admin, nil); res.Code != 200 {
			t.Fatalf("%s failed: %d", route, res.Code)
		}
	}
	if f.server.Store.WriteWait().Starts != before {
		t.Fatal("steady-state monitoring started a write")
	}

	restore, err := testutil.InterruptReplica(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, req := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/readyz", nil},
		{http.MethodPost, "/internal/v1/interact", o},
	} {
		res := f.request(t, req.method, req.path, f.node, req.body)
		if res.Code != 503 || res.Header().Get("Retry-After") != "5" || !strings.Contains(res.Body.String(), "replica_unavailable") {
			t.Fatalf("replica refusal %s: status %d response %s", req.path, res.Code, res.Body.String())
		}
	}
	var count int
	if err := f.server.Store.DB.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM events WHERE id=?", o.EventID.String()).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unavailable replica committed event: count=%d err=%v", count, err)
	}
	metrics := f.request(t, http.MethodGet, "/metrics", f.admin, nil)
	if metrics.Code != 200 || !strings.Contains(metrics.Body.String(), "sahara_control_replica_refusals_total 1\n") ||
		!strings.Contains(metrics.Body.String(), "sahara_control_replica_ready 0\n") {
		t.Fatal("metrics did not expose the reason for refused writes")
	}
	// Use the same half-open window for both reads. Two adjacent requests
	// may share a clock tick, especially on Windows.
	window := "?until=" + time.Now().UTC().Add(time.Minute).Format(time.RFC3339Nano)
	beforeRetry := readTelemetry(t, f, window)
	i := beforeRetry.Stages.Ingress
	if i.Received != 1 || i.Refused != 1 || i.Replica != 1 || i.Failed != 0 || i.Capacity != 0 || i.Ack != 0 || beforeRetry.High != 0 {
		t.Fatalf("replica rejection was not reconciled: %+v", i)
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	restored := f.request(t, http.MethodPost, "/internal/v1/interact", f.node, o)
	if restored.Code != 200 {
		t.Fatalf("retry after replica path restored: %d %s", restored.Code, restored.Body.String())
	}
	afterRetry := readTelemetry(t, f, window)
	i = afterRetry.Stages.Ingress
	if i.Received != 2 || i.Refused != 1 || i.Replica != 1 || i.Failed != 0 || i.Accepted != 1 || i.Ack != 1 || afterRetry.High != 1 {
		t.Fatalf("recovered delivery was not reconciled: %+v", i)
	}
}
