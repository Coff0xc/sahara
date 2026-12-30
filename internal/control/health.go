package control

import (
	"fmt"
	"net/http"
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
	status := value.storageStatus(request.Context())
	if !status.Ready {
		if status.Reason == "replica_unavailable" {
			writeReplicaUnavailable(writer)
		} else {
			api.Error(writer, http.StatusServiceUnavailable, status.Reason)
		}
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
	health, registered, notificationCounts, err := value.readHealth(request.Context(), now)
	if err != nil {
		value.storageError(writer, err)
		return
	}
	usage := health.Readings.usage
	lifecycleTotal := health.Readings.Lifecycle.Retained
	lifecycleRemaining := health.Readings.Lifecycle.Remaining
	wal := value.Store.ReplicaCheckpoint()
	storage, investigation, preparation := value.storageFailures.Load(), value.investigationFailures.Load(), value.narrativeFailures.Load()
	narrative := value.Broker.Counters()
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
		"sahara_control_replica_ready " + strconv.Itoa(boolMetric(health.Storage.ReplicaReady)),
		"# TYPE sahara_control_replica_refusals_total counter",
		"sahara_control_replica_refusals_total " + strconv.FormatUint(value.replicaRefusals.Load(), 10),
		"# HELP sahara_storage_failures_total Legacy total across storage, investigation and narrative preparation.",
		"# TYPE sahara_storage_failures_total counter",
		"sahara_storage_failures_total " + strconv.FormatUint(storage+investigation+preparation, 10),
		"# HELP sahara_control_operation_failures_total Control errors by operation, excluding isolated cancellation and timeout.",
		"# TYPE sahara_control_operation_failures_total counter",
		`sahara_control_operation_failures_total{operation="storage"} ` + strconv.FormatUint(storage, 10),
		`sahara_control_operation_failures_total{operation="investigation"} ` + strconv.FormatUint(investigation, 10),
		`sahara_control_operation_failures_total{operation="narrative_preparation"} ` + strconv.FormatUint(preparation, 10),
		"# HELP sahara_storage_interruptions_total Storage operations interrupted by a single cancellation or deadline error. Write result unknown.",
		"# TYPE sahara_storage_interruptions_total counter",
		`sahara_storage_interruptions_total{reason="canceled"} ` + strconv.FormatUint(value.storageCanceled.Load(), 10),
		`sahara_storage_interruptions_total{reason="deadline"} ` + strconv.FormatUint(value.storageTimedOut.Load(), 10),
		"# TYPE sahara_requests_total counter",
		"sahara_requests_total " + strconv.FormatUint(value.requests.Load(), 10),
		"# TYPE sahara_rate_limited_total counter",
		"sahara_rate_limited_total " + strconv.FormatUint(value.throttled.Load(), 10),
		"# HELP sahara_control_correlation_bindings_total Correlation bindings of newly committed registered observations.",
		"# TYPE sahara_control_correlation_bindings_total counter",
		`sahara_control_correlation_bindings_total{status="current"} ` + strconv.FormatUint(value.correlationVerified.Load(), 10),
		`sahara_control_correlation_bindings_total{status="fallback"} ` + strconv.FormatUint(value.correlationFallback.Load(), 10),
		`sahara_control_correlation_bindings_total{status="not_current"} ` + strconv.FormatUint(value.correlationMismatch.Load(), 10),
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
		"# HELP sahara_narrative_results_total Optional broker outcomes, excluding preparation errors and cached replies.",
		"# TYPE sahara_narrative_results_total counter",
		`sahara_narrative_results_total{outcome="accepted"} ` + strconv.FormatUint(narrative.Successes, 10),
		`sahara_narrative_results_total{outcome="failed"} ` + strconv.FormatUint(narrative.Failures, 10),
		`sahara_narrative_results_total{outcome="skipped"} ` + strconv.FormatUint(narrative.Skipped, 10),
		"# TYPE sahara_retention_archive_required gauge",
		fmt.Sprintf("sahara_retention_archive_required %d", boolMetric(health.ArchiveRequired)),
		"# TYPE sahara_retention_days gauge",
		"sahara_retention_days " + strconv.Itoa(health.RetentionDays),
		"# TYPE sahara_control_retention_prune_runs_total counter",
		"sahara_control_retention_prune_runs_total " + strconv.FormatUint(value.retentionPruneRuns.Load(), 10),
		"# TYPE sahara_control_retention_prune_errors_total counter",
		"sahara_control_retention_prune_errors_total " + strconv.FormatUint(value.retentionPruneErrors.Load(), 10),
		"# TYPE sahara_control_retention_prune_nanoseconds_total counter",
		"sahara_control_retention_prune_nanoseconds_total " + strconv.FormatUint(value.retentionPruneNanos.Load(), 10),
		"# TYPE sahara_control_retention_prune_batches_total counter",
		"sahara_control_retention_prune_batches_total " + strconv.FormatUint(value.retentionPruneBatches.Load(), 10),
		"# TYPE sahara_control_retention_prune_logical_rows_total counter",
		"sahara_control_retention_prune_logical_rows_total " + strconv.FormatUint(value.retentionPruneRows.Load(), 10),
		"# TYPE sahara_control_retention_reconciled_total counter",
		"sahara_control_retention_reconciled_total " + strconv.FormatUint(value.retentionReconciled.Load(), 10),
		"# TYPE sahara_control_retention_budget_stops_total counter",
		"sahara_control_retention_budget_stops_total " + strconv.FormatUint(value.retentionBudgetStops.Load(), 10),
		"# TYPE sahara_nodes_registered gauge",
		"sahara_nodes_registered " + strconv.Itoa(len(registered)),
		"# TYPE sahara_node_online gauge",
		"# TYPE sahara_node_pending gauge",
	}
	if health.ControlBackup.State == "recorded" {
		lines = append(lines, "# TYPE sahara_control_backup_rehearsal_timestamp_seconds gauge",
			"sahara_control_backup_rehearsal_timestamp_seconds "+strconv.FormatInt(health.ControlBackup.VerifiedAt, 10))
	}
	lines = appendWriteMetrics(lines, value.Store.WriteWait(), value.Store.WriteLatencies(), wal, value.Store.DB.Stats())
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
	lines = append(lines, value.capacityMetricLines(health, registered, now)...)
	lines = appendListenerMetrics(lines, health.Readings)
	lines = appendProtocolMetrics(lines, health.Readings)
	lines = appendAgentDeadMetrics(lines, health.Readings)
	for _, item := range registered {
		nodeID, _ := item["id"].(string)
		online, _ := item["online"].(bool)
		pending, _ := item["pending"].(int)
		lines = append(lines,
			fmt.Sprintf("sahara_node_online{node=%q} %d", nodeID, boolMetric(online)),
			fmt.Sprintf("sahara_node_pending{node=%q} %d", nodeID, pending),
			fmt.Sprintf("sahara_node_ssh_lifecycle_capacity{node=%q} %d", nodeID, value.Config.SSHLifecycleMaxEventsPerNode),
			fmt.Sprintf("sahara_node_ssh_lifecycle_retained{node=%q} %d", nodeID, health.Readings.Nodes[nodeID].LifecycleRetained),
			fmt.Sprintf("sahara_node_ssh_lifecycle_remaining{node=%q} %d", nodeID,
				health.Readings.Nodes[nodeID].LifecycleRemaining))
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
