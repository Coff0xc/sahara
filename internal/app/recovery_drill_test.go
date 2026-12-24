package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/backup"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/controlclient"
	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

const drillLaneCapacity = 10

func TestTwoNodeRestoreAndReplayDrill(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	root := t.TempDir()
	t.Setenv("TRAP_AIDECOY_GATEWAY", "")
	hubConfig := config.Defaults()
	hubConfig.StateDir = filepath.Join(root, "control")
	hubConfig.RecoveryReplica = filepath.Join(root, "protected.db")
	hubConfig.AdminToken, hubConfig.SensorToken, hubConfig.PrivacyKey, hubConfig.AuditKey =
		drillSecret(), drillSecret(), drillSecret(), drillSecret()
	hub, err := control.New(ctx, hubConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hub.Close() })
	var upstream atomic.Pointer[control.Server]
	upstream.Store(hub)
	ingress := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if target := upstream.Load(); target != nil {
			target.Handler.ServeHTTP(w, r)
			return
		}
		// Simulate a failed upstream connection with no HTTP acknowledgement.
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			_ = conn.Close()
		}
	}))
	defer ingress.Close()
	ca := filepath.Join(root, "lab-ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ingress.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}

	collectors := make([]*sensor.Runtime, 2)
	for i, id := range []string{"drill-a", "drill-b"} {
		created, err := hub.Registry.Create(ctx, nodes.CreateInput{ID: id, Label: "Recovery fixture", ControlURL: ingress.URL})
		if err != nil {
			t.Fatal(err)
		}
		cfg := hubConfig
		cfg.StateDir, cfg.ControlURL, cfg.ControlCA = filepath.Join(root, id), ingress.URL, ca
		cfg.NodeID, cfg.SensorID, cfg.SpoolLimit = id, id+"-http", drillLaneCapacity
		for _, line := range strings.Split(created["deployment_env"].(string), "\n") {
			name, value, _ := strings.Cut(line, "=")
			switch name {
			case "TRAP_SENSOR_TOKEN":
				cfg.SensorToken = value
			case "TRAP_EVIDENCE_KEY":
				cfg.EvidenceKey = value
			case "TRAP_PRIVACY_KEY":
				cfg.PrivacyKey = value
			case "TRAP_PERSONA_SEED":
				cfg.PersonaSeed = value
			}
		}
		collectors[i], err = sensor.New(ctx, cfg, "outbox.db")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if collectors[i] != nil {
				_ = collectors[i].Close()
			}
		})
	}

	before := make([]model.Observation, len(collectors))
	for i, collector := range collectors {
		if err := collector.Synchronize(ctx); err != nil {
			t.Fatal(err)
		}
		before[i] = drillObservation(t, collector)
		if _, err := collector.Deliver(ctx, before[i]); err != nil {
			t.Fatal(err)
		}
	}
	if collectors[0].Config.SensorToken == collectors[1].Config.SensorToken {
		t.Fatal("nodes were issued the same token")
	}
	foreign, err := json.Marshal(before[1])
	if err != nil {
		t.Fatal(err)
	}
	_, err = controlclient.Do(ctx, collectors[0].Config, collectors[0].Client, http.MethodPost, "/internal/v1/interact", foreign, 1<<20)
	var status *controlclient.StatusError
	if !errors.As(err, &status) || status.Status != http.StatusForbidden {
		t.Fatalf("cross-node observation was not rejected: %v", err)
	}
	checkpoint := filepath.Join(root, "checkpoint.db")
	checkpointAt := time.Now()
	if err := hub.Store.Backup(ctx, checkpoint); err != nil {
		t.Fatal(err)
	}
	postCheckpoint := drillObservation(t, collectors[0])
	if _, err := collectors[0].Deliver(ctx, postCheckpoint); err != nil {
		t.Fatal(err)
	}
	interruption := time.Now()
	upstream.Store(nil)
	if err := hub.Close(); err != nil {
		t.Fatal(err)
	}

	expect := make([][]model.Observation, len(collectors))
	overflow := make([]model.Observation, len(collectors))
	for i, collector := range collectors {
		offline := drillObservation(t, collector)
		reply, err := collector.Deliver(ctx, offline)
		if err == nil || reply.Status != http.StatusServiceUnavailable || reply.Source != "fallback" {
			t.Fatalf("node %d did not enter fallback during the outage: %+v %v", i, reply, err)
		}
		expect[i] = append(expect[i], offline)
		// The center committed this ID before the cut, but the queue did not
		// receive its acknowledgement in this fixture.
		if err := collector.Outbox.Put(ctx, before[i]); err != nil {
			t.Fatal(err)
		}
		for pending := 2; pending < drillLaneCapacity; pending++ {
			item := drillObservation(t, collector)
			if err := collector.Outbox.Put(ctx, item); err != nil {
				t.Fatal(err)
			}
			expect[i] = append(expect[i], item)
		}
		overflow[i] = drillObservation(t, collector)
		if err := collector.Outbox.Put(ctx, overflow[i]); !errors.Is(err, delivery.ErrQueueFull) {
			t.Fatalf("node %d failed to refuse overflow: %v", i, err)
		}
		code, health, err := queryDrillHealth(ctx, collector)
		if err != nil || code != http.StatusServiceUnavailable || health.Pending != drillLaneCapacity ||
			health.Queue.Recovery.CapacityRefusals != 1 || health.Queue.Recovery.LiveResponseUnavailable != 1 {
			t.Fatalf("node %d outage status: %+v %v", i, health, err)
		}
		cfg := collector.Config
		if err := collector.Close(); err != nil {
			t.Fatal(err)
		}
		collectors[i], err = sensor.New(ctx, cfg, "outbox.db")
		if err != nil {
			t.Fatal(err)
		}
		pending, err := collectors[i].Outbox.Pending(ctx)
		if err != nil || pending != drillLaneCapacity {
			t.Fatalf("node %d backlog after restart: %d %v", i, pending, err)
		}
	}

	restoredConfig := hubConfig
	restoredConfig.StateDir = filepath.Join(root, "restored")
	// The snapshot alone necessarily misses the later acknowledgement.
	snapshotDir := filepath.Join(root, "snapshot-only")
	snapshot, err := backup.Restore(ctx, checkpoint, snapshotDir, hubConfig.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	old, err := store.Open(ctx, snapshot, hubConfig.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	drillEventCount(t, ctx, old, postCheckpoint.EventID, 0)
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(hubConfig.StateDir); err != nil {
		t.Fatal(err)
	}
	restoredConfig.RecoveryReplica = filepath.Join(root, "new-replica.db")
	restoring := time.Now()
	if _, err := restoreReplica(ctx, hubConfig.RecoveryReplica, restoredConfig.StateDir, hubConfig.AuditKey); err != nil {
		t.Fatal(err)
	}
	restored, err := control.New(ctx, restoredConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	upstream.Store(restored)
	defer upstream.Store(nil)
	restoreMS := time.Since(restoring).Milliseconds()
	lostAck, lostDurable, duplicates := 0, 0, 0
	reconcile := func(id uuid.UUID, acked bool) {
		var count int
		if err := restored.Store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM events WHERE id=?", id.String()).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count == 0 {
			if acked {
				lostAck++
			} else {
				lostDurable++
			}
		} else {
			duplicates += count - 1
		}
	}
	for i, collector := range collectors {
		// A replay round is time-bounded. Require progress each round and
		// reconcile by ID before allowing the drill to report success.
		for remaining := drillLaneCapacity; remaining > 0; {
			if err := collector.Synchronize(ctx); err != nil {
				t.Fatal(err)
			}
			pending, err := collector.Outbox.Pending(ctx)
			if err != nil || pending >= remaining {
				t.Fatalf("collector %d stalled: %d -> %d: %v", i, remaining, pending, err)
			}
			remaining = pending
		}
		code, health, err := queryDrillHealth(ctx, collector)
		if err != nil || code != http.StatusOK || health.Pending != 0 || !health.ControlFresh ||
			health.Queue.Recovery.CapacityRefusals != 1 || health.Queue.Recovery.LiveResponseUnavailable != 1 ||
			health.Queue.Recovery.LastLiveResponseUnavailable <= health.Queue.Recovery.TrackedSince {
			t.Fatalf("node %d failed to recover: %d %+v %v", i, code, health, err)
		}
		reconcile(before[i].EventID, true)
		for _, item := range expect[i] {
			reconcile(item.EventID, false)
		}
		drillEventCount(t, ctx, restored.Store, overflow[i].EventID, 0)
	}
	reconcile(postCheckpoint.EventID, true)
	if lostAck+lostDurable+duplicates != 0 {
		t.Fatalf("reconciliation failed: acknowledged lost %d queued lost %d duplicates %d", lostAck, lostDurable, duplicates)
	}
	reconcileAt := time.Now()
	usage, err := restored.Store.CenterUsage(ctx, reconcileAt)
	if err != nil || usage.Events != len(collectors)*drillLaneCapacity+1 {
		t.Fatalf("unexpected restored event count: %+v %v", usage, err)
	}

	// Invoke the same operator command against a private, closed snapshot.
	verified := filepath.Join(root, "verification.db")
	if err := restored.Store.Backup(ctx, verified); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRAP_AUDIT_KEY", hubConfig.AuditKey)
	var stdout, stderr bytes.Buffer
	run := []string{"control-recovery-verify", "--database", verified}
	if err := Run(ctx, run, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	var report controlRecovery
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || report.EncryptedEvidence != usage.Events ||
		report.AuditEntries < 2 || !report.AuditKeyExercised {
		t.Fatalf("restored control verification: %+v %v", report, err)
	}
	fresh := drillObservation(t, collectors[0])
	if _, err := collectors[0].Deliver(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	drillEventCount(t, ctx, restored.Store, fresh.EventID, 1)
	rto := time.Since(interruption).Milliseconds()
	t.Setenv("TRAP_AUDIT_KEY", drillSecret())
	stdout.Reset()
	if err := Run(ctx, run, &stdout, &stderr); err == nil || stdout.Len() != 0 {
		t.Fatal("control verification accepted the wrong key")
	}
	if path := os.Getenv("SAHARA_RECOVERY_DRILL_REPORT"); path != "" {
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			t.Fatal(err)
		}
		reading := map[string]any{"acceptance": map[string]any{
			"rto_ms": rto, "checkpoint_age_ms": interruption.Sub(checkpointAt).Milliseconds(),
			"lost_acknowledged": lostAck, "lost_durable": lostDurable, "duplicate_rows": duplicates, "verified": true,
		}}
		if err := errors.Join(json.NewEncoder(file).Encode(reading), file.Close()); err != nil {
			t.Fatal(err)
		}
	}

	t.Logf("recovery nodes=%d backlog_after_restart=%d replayed_new=%d duplicate_replays=2 unqueued_overflow=2 realtime_fallbacks=2 acknowledged_after_checkpoint_missing=0 snapshot_window_ms=%d restore_ready_ms=%d interruption_to_reconciled_ms=%d",
		len(collectors), len(collectors)*drillLaneCapacity, len(expect[0])+len(expect[1]), interruption.Sub(checkpointAt).Milliseconds(),
		restoreMS, reconcileAt.Sub(interruption).Milliseconds())
}

func drillSecret() string { return rand.Text() + rand.Text() }

func drillObservation(t *testing.T, collector *sensor.Runtime) model.Observation {
	t.Helper()
	id := uuid.New()
	observation := model.Observation{
		EventID: id, SensorID: collector.Config.SensorID, SessionKey: fmt.Sprintf("%064x", id[:]),
		PeerRef: strings.Repeat("a", 24), Transport: "http", Target: "root", Method: "GET",
		Signals: []model.Signal{}, Respond: true,
	}
	sealed, err := evidence.Capture(collector.Config.EvidenceKey, "192.0.2.10", "http", "synthetic read", "GET /", id, observation.SensorID, nil)
	if err != nil {
		t.Fatal(err)
	}
	observation.Evidence = sealed
	return observation
}

type drillHealth struct {
	Pending      int                 `json:"pending"`
	ControlFresh bool                `json:"control_fresh"`
	Queue        delivery.QueueStats `json:"queue"`
}

func queryDrillHealth(ctx context.Context, runtime *sensor.Runtime) (int, drillHealth, error) {
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/_sensor/healthz", nil)
	r.RemoteAddr = "127.0.0.1:44444"
	runtime.Handler().ServeHTTP(w, r)
	var health drillHealth
	err := json.Unmarshal(w.Body.Bytes(), &health)
	return w.Code, health, err
}

func drillEventCount(t *testing.T, ctx context.Context, value *store.Store, id uuid.UUID, want int) {
	t.Helper()
	var actual int
	err := value.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM events WHERE id=?", id.String()).Scan(&actual)
	if err != nil || actual != want {
		t.Fatalf("replay reconciliation: count=%d expected=%d, %v", actual, want, err)
	}
}
