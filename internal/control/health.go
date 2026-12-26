package control

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/workflow"

	"github.com/google/uuid"
)

type TerminalMetrics struct {
	Connections int64 `json:"connections"`
	Commands    int64 `json:"commands"`
	Rejected    int64 `json:"rejected"`
	Errors      int64 `json:"errors"`
}

func (value TerminalMetrics) valid() bool {
	return value.Connections >= 0 && value.Connections <= 1024 && value.Commands >= 0 &&
		value.Rejected >= 0 && value.Errors >= 0
}

func (value *Server) health(writer http.ResponseWriter, _ *http.Request) {
	api.JSON(writer, http.StatusOK, map[string]string{"status": "ok"})
}

func (value *Server) ready(writer http.ResponseWriter, request *http.Request) {
	ctx, cancel := context.WithTimeout(request.Context(), 2*time.Second)
	defer cancel()
	if !value.Store.ReplicaReady() {
		writeReplicaUnavailable(writer)
		return
	}
	var one int
	if err := value.Store.DB.QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
		api.Error(writer, http.StatusServiceUnavailable, "storage_unavailable")
		return
	}
	free, err := diskFreeBytes(value.Config.StateDir)
	if err != nil {
		api.Error(writer, http.StatusServiceUnavailable, "storage_unavailable")
		return
	}
	if value.Config.RecoveryReplica != "" {
		replicaFree, err := diskFreeBytes(filepath.Dir(value.Config.RecoveryReplica))
		if err != nil {
			writeReplicaUnavailable(writer)
			return
		}
		free = min(free, replicaFree)
	}
	if free < int64(value.Config.MinimumDiskMB)*1024*1024 {
		api.Error(writer, http.StatusServiceUnavailable, "disk_pressure")
		return
	}
	api.JSON(writer, http.StatusOK, map[string]string{"status": "ready"})
}

func writeReplicaUnavailable(writer http.ResponseWriter) {
	writer.Header().Set("Retry-After", "5")
	api.Error(writer, http.StatusServiceUnavailable, "replica_unavailable")
}

func (value *Server) metrics(writer http.ResponseWriter, request *http.Request) {
	now := time.Now()
	usage, err := value.Store.CenterUsage(request.Context(), now)
	if err != nil {
		value.storageError(writer, err)
		return
	}
	registered, err := value.Registry.ListHealth(request.Context())
	if err != nil {
		value.storageError(writer, err)
		return
	}
	lifecycleUsage := map[string]int{}
	lifecycleTotal := 0
	rows, err := value.Store.DB.QueryContext(request.Context(), `SELECT c.node_id,COUNT(*) FROM ssh_lifecycle l
 JOIN ssh_connections c ON c.id=l.connection_id GROUP BY c.node_id`)
	if err != nil {
		value.storageError(writer, err)
		return
	}
	for rows.Next() {
		var nodeID string
		var count int
		if err := rows.Scan(&nodeID, &count); err != nil {
			rows.Close()
			value.storageError(writer, err)
			return
		}
		lifecycleUsage[nodeID] = count
		lifecycleTotal += count
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		value.storageError(writer, err)
		return
	}
	if err := rows.Close(); err != nil {
		value.storageError(writer, err)
		return
	}
	lifecycleRemaining := max(0, value.Config.SSHLifecycleMaxEvents-lifecycleTotal)
	wal := value.Store.ReplicaCheckpoint()
	lines := []string{
		"# HELP sahara_interactions_retained Retained session interaction count.",
		"# TYPE sahara_interactions_retained gauge",
		"sahara_interactions_retained " + strconv.Itoa(usage.Interactions),
		"# TYPE sahara_sessions_retained gauge",
		"sahara_sessions_retained " + strconv.Itoa(usage.Sessions),
		"# HELP sahara_agent_events_retained Retained internal Agent event count.",
		"# TYPE sahara_agent_events_retained gauge",
		"sahara_agent_events_retained " + strconv.Itoa(usage.AgentEvents),
		"# TYPE sahara_auth_failures_total counter",
		"sahara_auth_failures_total " + strconv.FormatUint(value.authFailed.Load(), 10),
		"# TYPE sahara_control_replica_configured gauge",
		"sahara_control_replica_configured " + strconv.Itoa(boolMetric(value.Config.RecoveryReplica != "")),
		"# TYPE sahara_control_wal_frames gauge",
		fmt.Sprintf("sahara_control_wal_frames{volume=%q} %d", "primary", wal.PrimaryLog),
		fmt.Sprintf("sahara_control_wal_frames{volume=%q} %d", "replica", wal.ReplicaLog),
		"# TYPE sahara_control_checkpoint_pending_frames gauge",
		fmt.Sprintf("sahara_control_checkpoint_pending_frames{volume=%q} %d", "primary", wal.PrimaryPending),
		fmt.Sprintf("sahara_control_checkpoint_pending_frames{volume=%q} %d", "replica", wal.ReplicaPending),
		"# TYPE sahara_control_checkpoint_errors_total counter",
		"sahara_control_checkpoint_errors_total " + strconv.FormatUint(wal.Errors, 10),
		"# TYPE sahara_control_replica_ready gauge",
		"sahara_control_replica_ready " + strconv.Itoa(boolMetric(value.Config.RecoveryReplica != "" && value.Store.ReplicaReady())),
		"# TYPE sahara_control_replica_refusals_total counter",
		"sahara_control_replica_refusals_total " + strconv.FormatUint(value.replicaRefusals.Load(), 10),
		"# TYPE sahara_storage_failures_total counter",
		"sahara_storage_failures_total " + strconv.FormatUint(value.ingestFail.Load(), 10),
		"# TYPE sahara_requests_total counter",
		"sahara_requests_total " + strconv.FormatUint(value.requests.Load(), 10),
		"# TYPE sahara_rate_limited_total counter",
		"sahara_rate_limited_total " + strconv.FormatUint(value.throttled.Load(), 10),
		"# TYPE sahara_ssh_lifecycle_capacity_refusals_total counter",
		"sahara_ssh_lifecycle_capacity_refusals_total " + strconv.FormatUint(value.lifecycleCapacity.Load(), 10),
		"# HELP sahara_ssh_lifecycle_capacity Maximum retained lifecycle stage events, independent of ordinary events.",
		"# TYPE sahara_ssh_lifecycle_capacity gauge",
		"sahara_ssh_lifecycle_capacity " + strconv.Itoa(value.Config.SSHLifecycleMaxEvents),
		"# TYPE sahara_ssh_lifecycle_retained gauge",
		"sahara_ssh_lifecycle_retained " + strconv.Itoa(lifecycleTotal),
		"# TYPE sahara_ssh_lifecycle_remaining gauge",
		"sahara_ssh_lifecycle_remaining " + strconv.Itoa(lifecycleRemaining),
		"# TYPE sahara_node_ssh_lifecycle_capacity gauge",
		"# TYPE sahara_node_ssh_lifecycle_retained gauge",
		"# HELP sahara_node_ssh_lifecycle_remaining Available stage events limited by both the node and global capacities.",
		"# TYPE sahara_node_ssh_lifecycle_remaining gauge",
		"# TYPE sahara_llm_calls_today gauge",
		"sahara_llm_calls_today " + strconv.Itoa(usage.CallsToday),
		"# TYPE sahara_nodes_registered gauge",
		"sahara_nodes_registered " + strconv.Itoa(len(registered)),
		"# TYPE sahara_node_online gauge",
		"# TYPE sahara_node_pending gauge",
	}
	notificationCounts, err := value.Notifications.Metrics(request.Context())
	if err != nil {
		value.storageError(writer, err)
		return
	}
	lines = appendWriteMetrics(lines, value.Store.WriteWait(), wal)
	lines = append(lines, "# TYPE sahara_notification_deliveries gauge")
	for _, status := range []string{"pending", "sending", "delivered", "dead_letter", "canceled", "replay_approval", "retraction_pending", "retracted", "retraction_failed"} {
		lines = append(lines, fmt.Sprintf("sahara_notification_deliveries{status=%q} %d", status, notificationCounts[status]))
	}
	operations, err := value.Notifications.MetricLines(request.Context())
	if err != nil {
		value.storageError(writer, err)
		return
	}
	lines = append(lines, operations...)
	lines = append(lines, value.capacityMetricLines(usage, registered, now)...)
	for _, item := range registered {
		nodeID, _ := item["id"].(string)
		online, _ := item["online"].(bool)
		pending, _ := item["pending"].(int)
		lines = append(lines,
			fmt.Sprintf("sahara_node_online{node=%q} %d", nodeID, boolMetric(online)),
			fmt.Sprintf("sahara_node_pending{node=%q} %d", nodeID, pending),
			fmt.Sprintf("sahara_node_ssh_lifecycle_capacity{node=%q} %d", nodeID, value.Config.SSHLifecycleMaxEventsPerNode),
			fmt.Sprintf("sahara_node_ssh_lifecycle_retained{node=%q} %d", nodeID, lifecycleUsage[nodeID]),
			fmt.Sprintf("sahara_node_ssh_lifecycle_remaining{node=%q} %d", nodeID,
				min(lifecycleRemaining, max(0, value.Config.SSHLifecycleMaxEventsPerNode-lifecycleUsage[nodeID]))))
		value.terminalMu.Lock()
		sample, found := value.terminals[nodeID+"-ssh"]
		value.terminalMu.Unlock()
		if found && now.Sub(sample.seen) < 90*time.Second {
			lines = append(lines,
				fmt.Sprintf("sahara_ssh_connections_reported{node=%q} %d", nodeID, sample.metrics.Connections),
				fmt.Sprintf("sahara_ssh_commands_reported{node=%q} %d", nodeID, sample.metrics.Commands),
				fmt.Sprintf("sahara_ssh_rejected_reported{node=%q} %d", nodeID, sample.metrics.Rejected),
				fmt.Sprintf("sahara_ssh_errors_reported{node=%q} %d", nodeID, sample.metrics.Errors))
		}
	}
	tasks, err := value.Store.WorkflowSummary(request.Context())
	if err != nil {
		value.storageError(writer, err)
		return
	}
	lines = append(lines, workflow.MetricLines(tasks)...)
	writer.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	writer.WriteHeader(http.StatusOK)
	_, _ = writer.Write([]byte(strings.Join(lines, "\n") + "\n"))
}

func boolMetric(value bool) int {
	if value {
		return 1
	}
	return 0
}

func validUUID(raw string) bool {
	_, err := uuid.Parse(raw)
	return err == nil
}
