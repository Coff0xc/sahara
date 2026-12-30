package control

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/testutil"
	"github.com/google/uuid"
)

func diagnostic(t *testing.T, f *controlFixture) healthSnapshot {
	t.Helper()
	response := f.request(t, http.MethodGet, "/api/v1/health", f.admin, nil)
	var health healthSnapshot
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &health) != nil || health.CheckedAt <= 0 {
		t.Fatalf("diagnostic failed: %d %s", response.Code, response.Body.String())
	}
	for _, forbidden := range []string{f.admin, f.node, f.config.AuditKey, f.config.PrivacyKey, "control.db", "protected.db", "private-cert.pem"} {
		if strings.Contains(response.Body.String(), forbidden) {
			t.Fatal("diagnostic exposed secret or file name")
		}
	}
	return health
}

func TestHealthStorageInterruptions(t *testing.T) {
	f := newControlFixture(t)
	for _, send := range []func(http.ResponseWriter, error){f.server.storageError, f.server.investigationError, f.server.operatorFailure} {
		w := httptest.NewRecorder()
		send(w, fmt.Errorf("queued: %w", store.ErrWriteQueueFull))
		if w.Code != 503 || !strings.Contains(w.Body.String(), "write_queue_full") || w.Header().Get("Retry-After") != "1" {
			t.Fatal("queue pressure was attributed to another failure", w.Code, w.Body.String())
		}
	}
	if f.server.storageFailures.Load() != 0 || f.server.investigationFailures.Load() != 0 || f.server.authFailed.Load() != 0 {
		t.Fatal("queue pressure counted as storage, evidence, or credential failure")
	}
	for _, failure := range []error{context.Canceled, fmt.Errorf("anonymous: %w", context.DeadlineExceeded)} {
		w := httptest.NewRecorder()
		f.server.storageError(w, failure)
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "storage_interrupted") {
			t.Fatal("interruption must not imply success")
		}
	}
	if f.server.storageFailures.Load() != 0 {
		t.Fatal("client interruption counted as store failure")
	}
	f.server.storageError(httptest.NewRecorder(), errors.Join(context.Canceled, store.ErrReplica))
	f.server.storageError(httptest.NewRecorder(), errors.New("storage fault"))
	interrupted := httptest.NewRecorder()
	f.server.investigationError(interrupted, fmt.Errorf("anonymous: %w", context.Canceled))
	if interrupted.Code != 503 || !strings.Contains(interrupted.Body.String(), "storage_interrupted") {
		t.Fatal("interrupted investigation reported an integrity fault")
	}
	f.server.investigationError(httptest.NewRecorder(), errors.Join(context.Canceled, errors.New("evidence fault")))
	metrics := f.request(t, http.MethodGet, "/metrics", f.admin, nil).Body.String()
	for _, want := range []string{`sahara_storage_interruptions_total{reason="canceled"} 2`,
		`sahara_storage_interruptions_total{reason="deadline"} 1`, "sahara_storage_failures_total 3",
		`sahara_control_operation_failures_total{operation="storage"} 2`,
		`sahara_control_operation_failures_total{operation="investigation"} 1`,
		`sahara_control_operation_failures_total{operation="narrative_preparation"} 0`,
		"sahara_control_replica_refusals_total 1"} {
		if !strings.Contains(metrics, want+"\n") {
			t.Fatal(want)
		}
	}
}

func TestHealthRetentionStopsAutomaticMaintenance(t *testing.T) {
	f := newControlFixture(t)
	if diagnostic(t, f).ArchiveRequired {
		t.Fatal("default maintenance unexpectedly disabled")
	}
	f.server.Config.RetentionArchiveRequired = true
	if !diagnostic(t, f).ArchiveRequired {
		t.Fatal("archive requirement not reported")
	}
	// A server with no store must never try to prune rows in archive mode.
	// Ephemeral reviews still expire, even when nobody queries them.
	s := Server{Config: f.server.Config}
	now := time.Now()
	active := agentClockKey{agentPreflight{ObservedAt: model.Epoch(now)}, 1}
	stale := agentClockKey{agentPreflight{ObservedAt: model.Epoch(now.Add(-11 * time.Minute))}, 2}
	deadline := agentClockKey{agentPreflight{ObservedAt: model.Epoch(now)}, 3}
	s.agentRejections.items = map[agentClockKey]time.Time{
		active: now.Add(time.Minute), stale: now.Add(time.Minute), deadline: now,
	}
	s.maintenanceTick(t.Context(), now)
	if len(s.agentRejections.items) != 1 || !s.agentRejections.allows(active, now) {
		t.Fatal("clock reviews were retained past their useful lifetime")
	}
	metrics := f.request(t, http.MethodGet, "/metrics", f.admin, nil).Body.String()
	if !strings.Contains(metrics, "sahara_retention_archive_required 1\n") || !strings.Contains(metrics, "sahara_retention_days ") {
		t.Fatal("archive mode not reported")
	}
	if s.retentionPruneRuns.Load() != 0 || !strings.Contains(metrics, "sahara_control_retention_prune_runs_total 0\n") {
		t.Fatal("archive-required maintenance recorded a prune")
	}
	// Only exercise the unchanged normal maintenance path on the isolated
	// test fixture, then verify the diagnostic attempt is observable.
	f.server.Config.RetentionArchiveRequired = false
	f.server.maintenanceTick(t.Context(), now)
	metrics = f.request(t, http.MethodGet, "/metrics", f.admin, nil).Body.String()
	if !strings.Contains(metrics, "sahara_control_retention_prune_runs_total 1\n") ||
		!strings.Contains(metrics, "sahara_control_retention_prune_errors_total 0\n") {
		t.Fatal("normal retention timing was not reported")
	}
}

func TestHealthStorageProbesAndDiagnosticIsolation(t *testing.T) {
	f := newControlFixture(t)
	for _, token := range []string{"", f.node} {
		if response := f.request(t, http.MethodGet, "/api/v1/health", token, nil); response.Code != 401 {
			t.Fatal("unauthorized diagnostic", response.Code)
		}
	}
	first := diagnostic(t, f)
	if !first.Storage.Ready || !first.Storage.PrimaryReadable || first.Storage.PrimaryFreeBytes == nil ||
		first.Storage.ReplicaConfigured || first.Storage.ReplicaReady || first.Storage.ReplicaFreeBytes != nil ||
		first.TLS.State != "disabled" || first.Readings == nil || first.Readings.ExhaustionSeconds != nil ||
		first.Readings.Queues.Unknown != 2 || first.Readings.OfflineNodes != 1 {
		t.Fatalf("unexpected startup health: %+v", first)
	}
	checkFailure := func(want string) {
		t.Helper()
		info := diagnostic(t, f)
		if info.Storage.Ready || info.Storage.Reason != want {
			t.Fatalf("diagnostic: %+v", info)
		}
		ready := f.request(t, http.MethodGet, "/readyz", "", nil)
		if ready.Code != 503 || !strings.Contains(ready.Body.String(), want) || strings.Contains(ready.Body.String(), "bytes") {
			t.Fatalf("public readiness: %d %s", ready.Code, ready.Body.String())
		}
		live := f.request(t, http.MethodGet, "/healthz", "", nil)
		if live.Code != 200 || strings.Contains(live.Body.String(), want) {
			t.Fatalf("process liveness: %d %s", live.Code, live.Body.String())
		}
	}
	f.server.Config.MinimumDiskMB = int(*first.Storage.PrimaryFreeBytes>>20) + 1024
	checkFailure("disk_pressure")
	metrics := f.request(t, http.MethodGet, "/metrics", f.admin, nil).Body.String()
	if !strings.Contains(metrics, "sahara_control_ready 0\n") || !strings.Contains(metrics, `sahara_control_disk_free_bytes{volume="primary"}`) ||
		strings.Contains(metrics, `sahara_control_disk_free_bytes{volume="replica"}`) {
		t.Fatal("missing pressure signal or invented replica")
	}
	f.server.Config.MinimumDiskMB = f.config.MinimumDiskMB
	f.server.Config.StateDir = filepath.Join(t.TempDir(), "missing")
	checkFailure("storage_unavailable")
	if diagnostic(t, f).Storage.PrimaryFreeBytes != nil {
		t.Fatal("invented disk sample")
	}
	f.server.Config.StateDir = f.config.StateDir
	if !diagnostic(t, f).Storage.Ready {
		t.Fatal("storage did not recover")
	}
	if err := f.server.Store.DB.Close(); err != nil {
		t.Fatal(err)
	}
	checkFailure("storage_unavailable")
	if got := diagnostic(t, f); got.Readings != nil || got.Storage.PrimaryReadable {
		t.Fatal("database failure reported as empty queues")
	}
}

func TestHealthReadOnlyDuringReplicaLossAndPolicyExpiry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "protected.db")
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) { cfg.RecoveryReplica = path })
	if _, ok, err := f.server.Store.ChangePolicy(t.Context(), model.PolicyChange{
		ExpectedVersion: 1, Mode: "paused", TTLSeconds: -1,
	}, "edge-01"); err != nil || !ok {
		t.Fatal(err)
	}
	starts := f.server.Store.WriteWait().Starts
	restore, err := testutil.InterruptReplica(path)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := diagnostic(t, f)
	if snapshot.Storage.Ready || !snapshot.Storage.PrimaryReadable || snapshot.Storage.ReplicaReady ||
		snapshot.Storage.Reason != "replica_unavailable" || snapshot.Readings == nil || snapshot.Readings.PausedNodes != 0 {
		t.Fatalf("replica loss: %+v", snapshot)
	}
	if got := f.request(t, http.MethodGet, "/metrics", f.admin, nil); got.Code != 200 || !strings.Contains(got.Body.String(), "sahara_nodes_paused 0\n") {
		t.Fatal("failed to read metrics during replica loss")
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	snapshot = diagnostic(t, f)
	if !snapshot.Storage.Ready || !snapshot.Storage.ReplicaReady || snapshot.Storage.ReplicaFreeBytes == nil || f.server.Store.WriteWait().Starts != starts {
		t.Fatal("diagnostic attempted a mutation or failed to observe recovery")
	}
}

func TestHealthQueueCoveragePauseAndRevocation(t *testing.T) {
	f := newControlFixture(t)
	now := time.Now()
	if _, ok, err := f.server.Store.ChangePolicy(t.Context(), model.PolicyChange{
		ExpectedVersion: 1, Mode: "paused", TTLSeconds: 300,
	}, ""); err != nil || !ok {
		t.Fatal(err)
	}
	sample := &model.QueueUsage{Capacity: 10, Ordinary: model.QueueLane{Depth: 11, Oldest: now.Unix()}}
	f.server.terminalMu.Lock()
	f.server.recordQueueUsage("edge-01-ssh", sample, now.Add(-capacityReportTTL))
	f.server.terminalMu.Unlock()
	heartbeat := heartbeatInput{SensorID: "edge-01-http", Pending: 11, Queue: sample}
	if result := f.request(t, http.MethodPost, "/internal/v1/heartbeat", f.node, heartbeat); result.Code != 200 {
		t.Fatalf("heartbeat: %s", result.Body.String())
	}
	response := f.request(t, http.MethodGet, "/api/v1/overview", f.admin, nil)
	var overview struct {
		Runtime runtimeStatus `json:"runtime_status"`
	}
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &overview) != nil {
		t.Fatal(response.Code, response.Body.String())
	}
	status := overview.Runtime.Health.Readings
	if status == nil || status.PausedNodes != 1 || status.Queues != (queueSummary{Fresh: 1, Stale: 1, Pending: 11, FullLanes: 1}) {
		t.Fatalf("queue summary: %+v", status)
	}
	queues := status.Nodes["edge-01"].Queues
	if queues["ssh"].State != "stale" || queues["ssh"].Usage != nil || queues["http"].Usage == nil || queues["http"].Usage.Ordinary.Depth != 11 {
		t.Fatal("stale queue used for current coverage")
	}
	metrics := f.request(t, http.MethodGet, "/metrics", f.admin, nil).Body.String()
	for _, part := range []string{"sahara_collector_queue_full_lanes 1\n", "sahara_nodes_paused 1\n",
		`sahara_collector_queue_fresh{node="edge-01",protocol="http"} 1`,
		`sahara_collector_queue_fresh{node="edge-01",protocol="ssh"} 0`} {
		if !strings.Contains(metrics, part) {
			t.Fatal("missing metric", part)
		}
	}
	if strings.Contains(metrics, `sahara_collector_queue_depth{node="edge-01",protocol="ssh"`) {
		t.Fatal("stale depth published")
	}
	if _, err := f.server.Registry.Credential(t.Context(), "edge-01", 1, false); err != nil {
		t.Fatal(err)
	}
	status = diagnostic(t, f).Readings
	if status.Queues != (queueSummary{}) || status.PausedNodes != 0 || status.OfflineNodes != 0 || status.Nodes["edge-01"].Queues != nil {
		t.Fatal("revoked collector included")
	}
}

func TestHealthCapacityIndependentOfReadiness(t *testing.T) {
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) {
		cfg.MaxEvents, cfg.SSHLifecycleMaxEvents, cfg.SSHLifecycleMaxEventsPerNode = 2, 3, 1
	})
	phase := controlLifecycleObservation(t, f, "198.51.100.44", uuid.NewString(), "connected")
	observation := model.Observation{EventID: uuid.New(), SensorID: "edge-01-http", SessionKey: strings.Repeat("b", 64),
		PeerRef: strings.Repeat("e", 24), Transport: "http", Target: "root", Method: "GET", Respond: true}
	for _, item := range []model.Observation{phase, observation} {
		if response := f.request(t, http.MethodPost, "/internal/v1/interact", f.node, item); response.Code != 200 {
			t.Fatal(response.Code, response.Body.String())
		}
	}
	status := diagnostic(t, f)
	readings := status.Readings
	if readings.Ordinary.Remaining != 1 || readings.ExhaustionSeconds == nil || *readings.ExhaustionSeconds != 300 ||
		readings.Lifecycle.Remaining != 2 || readings.Nodes["edge-01"].LifecycleRemaining != 0 || readings.Agent.Remaining != 2 {
		t.Fatalf("global/node capacity mixup: %+v", readings)
	}
	f.server.Config.MaxEvents = 1
	if replay := f.request(t, http.MethodPost, "/internal/v1/interact", f.node, observation); replay.Code != 200 {
		t.Fatal("full queue rejected a known event")
	}
	observation.EventID = uuid.New()
	for _, item := range []model.Observation{observation, controlLifecycleObservation(t, f, "198.51.100.44", uuid.NewString(), "connected")} {
		if response := f.request(t, http.MethodPost, "/internal/v1/interact", f.node, item); response.Code != 503 || !strings.Contains(response.Body.String(), "capacity_reached") {
			t.Fatal("admission did not match diagnostics", response.Code, response.Body.String())
		}
	}
	status = diagnostic(t, f)
	if !status.Storage.Ready || status.Readings.Ordinary.Remaining != 0 || *status.Readings.ExhaustionSeconds != 0 ||
		f.request(t, http.MethodGet, "/readyz", "", nil).Code != 200 {
		t.Fatal("ordinary fullness confused with unavailable storage")
	}
}

func TestHealthCertificateLoadedOnceAndInvalidPairRetry(t *testing.T) {
	f := newControlFixture(t)
	dir := t.TempDir()
	cfg := &f.server.Config
	cfg.ControlTLSCert, cfg.ControlTLSKey = filepath.Join(dir, "private-cert.pem"), filepath.Join(dir, "private-key.pem")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := f.server.Serve(ctx, "127.0.0.1:0"); err == nil || strings.Contains(err.Error(), dir) {
		t.Fatal("missing TLS pair accepted or path disclosed")
	}
	origin := httptest.NewTLSServer(http.NotFoundHandler())
	pair, leaf := origin.TLS.Certificates[0], origin.Certificate()
	origin.Close()
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.ControlTLSCert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.ControlTLSKey, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.server.Serve(ctx, "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(cfg.ControlTLSCert); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		at   time.Time
		want string
	}{
		{leaf.NotBefore.Add(-time.Second), "not_yet_valid"},
		{leaf.NotBefore, "within_window"},
		{leaf.NotAfter.Add(-14 * 24 * time.Hour), "expires_soon"},
		{leaf.NotAfter, "expired"},
	} {
		if got := f.server.certificateStatus(tc.at); got.State != tc.want || got.NotAfter != leaf.NotAfter.Unix() {
			t.Fatalf("certificate %s: %+v", tc.want, got)
		}
	}
	if got := diagnostic(t, f); got.TLS.NotAfter != leaf.NotAfter.Unix() {
		t.Fatal("lost active certificate dates after file removal")
	}
}
