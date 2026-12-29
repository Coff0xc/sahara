package control

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/backup"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/traffic"
)

// Readiness is a storage probe. Independent admission quotas are reported
// separately because replay and the other event classes can still succeed.
type storageStatus struct {
	Ready             bool   `json:"ready"`
	Reason            string `json:"reason,omitempty"`
	PrimaryReadable   bool   `json:"primary_readable"`
	PrimaryFreeBytes  *int64 `json:"primary_free_bytes"`
	MinimumFreeBytes  int64  `json:"minimum_free_bytes"`
	ReplicaConfigured bool   `json:"replica_configured"`
	ReplicaReady      bool   `json:"replica_ready"`
	ReplicaFreeBytes  *int64 `json:"replica_free_bytes"`
}

func (value *Server) storageStatus(ctx context.Context) storageStatus {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	state := storageStatus{
		ReplicaConfigured: value.Config.RecoveryReplica != "",
		MinimumFreeBytes:  int64(value.Config.MinimumDiskMB) << 20,
	}
	replicaAvailable := value.Store.ReplicaReady()
	if state.ReplicaConfigured {
		if free, err := diskFreeBytes(filepath.Dir(value.Config.RecoveryReplica)); err == nil {
			state.ReplicaFreeBytes = &free
			state.ReplicaReady = replicaAvailable
		}
	}
	if free, err := diskFreeBytes(value.Config.StateDir); err == nil {
		state.PrimaryFreeBytes = &free
	}
	// SELECT 1 alone succeeds even if the open file has gone away or the
	// center's admission counters are no longer readable.
	var count int
	info, err := os.Stat(value.Store.Path)
	state.PrimaryReadable = err == nil && info.Mode().IsRegular() &&
		value.Store.DB.QueryRowContext(ctx, "SELECT total FROM center_counts WHERE kind='total' AND name='events'").Scan(&count) == nil && count >= 0
	switch {
	case !replicaAvailable || (state.ReplicaConfigured && !state.ReplicaReady):
		state.Reason = "replica_unavailable"
	case !state.PrimaryReadable || state.PrimaryFreeBytes == nil:
		state.Reason = "storage_unavailable"
	case *state.PrimaryFreeBytes < state.MinimumFreeBytes ||
		(state.ReplicaFreeBytes != nil && *state.ReplicaFreeBytes < state.MinimumFreeBytes):
		state.Reason = "disk_pressure"
	default:
		state.Ready = true
	}
	return state
}

type certificateWindow struct {
	start, end time.Time
}

// Report dates from the same leaf the server actually uses, even after
// operators replace files on disk in preparation for a restart.
func controlTLS(certPath, keyPath string) (*tls.Config, certificateWindow, error) {
	if certPath == "" && keyPath == "" {
		return nil, certificateWindow{}, nil
	}
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, certificateWindow{}, errors.New("cannot load the control TLS certificate and matching key")
	}
	leaf := pair.Leaf
	if leaf == nil {
		leaf, err = x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return nil, certificateWindow{}, errors.New("cannot parse the control TLS certificate")
		}
	}
	return &tls.Config{Certificates: []tls.Certificate{pair}}, certificateWindow{leaf.NotBefore, leaf.NotAfter}, nil
}

type certificateStatus struct {
	State     string `json:"state"`
	NotBefore int64  `json:"not_before,omitempty"`
	NotAfter  int64  `json:"not_after,omitempty"`
}

func (value *Server) certificateStatus(now time.Time) certificateStatus {
	value.lifecycleMu.Lock()
	window := value.certificate
	value.lifecycleMu.Unlock()
	if window.end.IsZero() {
		if value.Config.ControlTLSCert != "" {
			return certificateStatus{State: "unknown"}
		}
		return certificateStatus{State: "disabled"}
	}
	result := certificateStatus{NotBefore: window.start.Unix(), NotAfter: window.end.Unix()}
	switch {
	case now.Before(window.start):
		result.State = "not_yet_valid"
	case !now.Before(window.end):
		result.State = "expired"
	case window.end.Sub(now) <= 14*24*time.Hour:
		result.State = "expires_soon"
	default:
		result.State = "within_window"
	}
	return result
}

type healthSnapshot struct {
	ProtocolCatalog protocolCatalog        `json:"protocol_catalog"`
	PilotVersion    string                 `json:"pilot_version,omitempty"`
	PilotSchema     int                    `json:"pilot_schema,omitempty"`
	ControlBackup   backup.RehearsalStatus `json:"control_backup"`
	CheckedAt       int64                  `json:"checked_at"`
	Storage         storageStatus          `json:"storage"`
	TLS             certificateStatus      `json:"tls"`
	RetentionDays   int                    `json:"retention_days"`
	ArchiveRequired bool                   `json:"retention_archive_required"`
	Readings        *healthReadings        `json:"readings"`
}

type healthReadings struct {
	Ordinary          capacityStatus        `json:"ordinary"`
	Agent             capacityStatus        `json:"agent"`
	Lifecycle         capacityStatus        `json:"ssh_lifecycle"`
	RecentEvents      int                   `json:"events_last_5m"`
	ExhaustionSeconds *float64              `json:"events_exhaustion_seconds"`
	OfflineNodes      int                   `json:"offline_nodes"`
	PausedNodes       int                   `json:"paused_nodes"`
	DeadLetters       int                   `json:"dead_letters"`
	RetractionFailed  int                   `json:"retraction_failed"`
	Queues            queueSummary          `json:"queues"`
	Nodes             map[string]nodeHealth `json:"nodes"`
	ControlTraffic    traffic.Snapshot      `json:"control_traffic,omitempty"`
	usage             store.CenterUsage
}

type nodeHealth struct {
	Registration       int                       `json:"registration_version,omitempty"`
	LifecycleRetained  int                       `json:"ssh_lifecycle_retained"`
	LifecycleRemaining int                       `json:"ssh_lifecycle_remaining"`
	Queues             map[string]queueStatus    `json:"queues,omitempty"`
	ListenerTraffic    map[string]listenerStatus `json:"listener_traffic,omitempty"`
	ProtocolHealth     *protocolStatus           `json:"protocol_health,omitempty"`
	AgentDead          *agentDeadStatus          `json:"agent_dead,omitempty"`
}

type capacityStatus struct {
	Retained  int `json:"retained"`
	Capacity  int `json:"capacity"`
	Remaining int `json:"remaining"`
}

func capacity(retained, limit int) capacityStatus {
	return capacityStatus{Retained: retained, Capacity: limit, Remaining: max(0, limit-retained)}
}

func (value *Server) healthSnapshot(ctx context.Context, now time.Time) healthSnapshot {
	s := healthSnapshot{
		ProtocolCatalog: currentProtocolCatalog(),
		ControlBackup:   backup.LastRehearsal(value.Config.StateDir, value.Config.AuditKey, now),
		CheckedAt:       now.Unix(), RetentionDays: value.Config.RetentionDays,
		ArchiveRequired: value.Config.RetentionArchiveRequired,
		Storage:         value.storageStatus(ctx), TLS: value.certificateStatus(now),
	}
	if value.Config.PilotCounters {
		s.PilotVersion = Version
		s.PilotSchema = store.SchemaVersion
	}
	return s
}

// The diagnostic endpoint and metrics must not resolve expired policy via a
// write transaction. They remain usable when the replica blocks mutations.
func (value *Server) readHealth(ctx context.Context, now time.Time) (healthSnapshot, []map[string]any, map[string]int, error) {
	status := value.healthSnapshot(ctx, now)
	registered, err := value.Registry.ListHealth(ctx)
	if err != nil {
		return status, nil, nil, err
	}
	deliveries, err := value.Notifications.Metrics(ctx)
	if err != nil {
		return status, nil, nil, err
	}
	status.Readings, err = value.healthReadings(ctx, now, registered, deliveries)
	return status, registered, deliveries, err
}

func (value *Server) operationalHealth(writer http.ResponseWriter, request *http.Request) {
	status, _, _, err := value.readHealth(request.Context(), time.Now())
	value.protocolChecks(request.Context(), &status.ProtocolCatalog)
	if err != nil {
		// The HTTP request succeeded. A failed diagnostic query must not
		// manufacture zero queue depths or empty event tables.
		status.Readings = nil
	}
	api.JSON(writer, http.StatusOK, status)
}

func (value *Server) healthReadings(ctx context.Context, now time.Time, registered []map[string]any, deliveries map[string]int) (*healthReadings, error) {
	usage, err := value.Store.CenterUsage(ctx, now)
	if err != nil {
		return nil, err
	}
	result := &healthReadings{
		usage:        usage,
		Ordinary:     capacity(usage.Events, value.Config.MaxEvents),
		Agent:        capacity(usage.AgentEvents, value.Config.MaxEvents),
		RecentEvents: usage.RecentEvents,
		DeadLetters:  deliveries["dead_letter"], RetractionFailed: deliveries["retraction_failed"],
		Nodes: make(map[string]nodeHealth, len(registered)),
	}
	if result.Ordinary.Remaining == 0 || usage.RecentEvents > 0 {
		seconds := float64(result.Ordinary.Remaining) * 300 / float64(max(1, usage.RecentEvents))
		result.ExhaustionSeconds = &seconds
	}
	// An expired override reverts to observation, matching Store.policyTx.
	if err := value.Store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM (
 SELECT COALESCE(o.value,p.value) AS effective FROM nodes n JOIN policy p ON p.id=1
 LEFT JOIN node_policies o ON o.node_id=n.id WHERE n.revoked=0
 ) WHERE json_extract(effective,'$.mode')='paused'
 AND COALESCE(json_extract(effective,'$.expires_at')>?,1)`, model.Epoch(now)).Scan(&result.PausedNodes); err != nil {
		return nil, err
	}
	rows, err := value.Store.DB.QueryContext(ctx, `SELECT c.node_id,COUNT(*) FROM ssh_lifecycle l
 JOIN ssh_connections c ON c.id=l.connection_id GROUP BY c.node_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts, total := map[string]int{}, 0
	for rows.Next() {
		var id string
		var count int
		if err := rows.Scan(&id, &count); err != nil {
			return nil, err
		}
		counts[id] = count
		total += count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	result.Lifecycle = capacity(total, value.Config.SSHLifecycleMaxEvents)
	result.ControlTraffic = value.controlTraffic.Snapshot()
	if len(result.ControlTraffic) == 1 {
		result.ControlTraffic[0].Rejected = value.authFailed.Load()
	}
	for _, item := range registered {
		id := item["id"].(string)
		node := nodeHealth{
			LifecycleRetained:  counts[id],
			LifecycleRemaining: min(result.Lifecycle.Remaining, max(0, value.Config.SSHLifecycleMaxEventsPerNode-counts[id])),
		}
		if !item["revoked"].(bool) {
			if !item["online"].(bool) {
				result.OfflineNodes++
			}
			node.Queues = value.collectorQueues(id, now, &result.Queues)
			node.ListenerTraffic = value.collectorTraffic(id, now)
			version, _ := item["version"].(int)
			if value.Config.PilotCounters {
				node.Registration = version
			}
			node.AgentDead = value.agentDeadHealth(id, version, now)
			node.ProtocolHealth = value.protocolHealth(id, version, now)
		} else {
			value.forgetCollectorTraffic(id)
		}
		result.Nodes[id] = node
	}
	return result, nil
}
