package control

import (
	"fmt"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
)

const capacityReportTTL = 90 * time.Second

type queueSample struct {
	seen  time.Time
	usage model.QueueUsage
}

func validQueueUsage(usage model.QueueUsage, pending int, now time.Time) bool {
	if usage.Capacity < 10 || usage.Capacity > 100000 {
		return false
	}
	for _, lane := range []model.QueueLane{usage.Ordinary, usage.Lifecycle} {
		// A lowered limit can leave a pre-existing backlog above capacity.
		if lane.Depth < 0 || lane.Depth > 100000 || lane.Oldest < 0 || lane.Oldest > now.Add(5*time.Minute).Unix() ||
			(lane.Depth == 0) != (lane.Oldest == 0) {
			return false
		}
	}
	return usage.Ordinary.Depth+usage.Lifecycle.Depth == pending
}

// Call with terminalMu held. Only registered identities may report, so the
// map is bounded by the node limit. Keep expired timestamps to distinguish
// stale data from collectors which have never provided a sample.
func (value *Server) recordQueueUsage(sensor string, input *model.QueueUsage, now time.Time) {
	if input == nil {
		delete(value.queues, sensor)
		return
	}
	if value.queues == nil {
		value.queues = make(map[string]queueSample)
	}
	value.queues[sensor] = queueSample{seen: now, usage: *input}
}

type queueSummary struct {
	Fresh     int `json:"fresh"`
	Stale     int `json:"stale"`
	Unknown   int `json:"unknown"`
	FullLanes int `json:"full_lanes"`
	Pending   int `json:"pending"`
}

type queueStatus struct {
	State      string            `json:"state"`
	ReportedAt int64             `json:"reported_at,omitempty"`
	Usage      *model.QueueUsage `json:"usage,omitempty"`
}

func (value *Server) collectorQueues(node string, now time.Time, summary *queueSummary) map[string]queueStatus {
	value.terminalMu.Lock()
	defer value.terminalMu.Unlock()
	reports := make(map[string]queueStatus, 2)
	for _, protocol := range []string{"http", "ssh"} {
		sample, found := value.queues[node+"-"+protocol]
		report := queueStatus{State: "unknown"}
		switch {
		case !found:
			summary.Unknown++
		case now.Sub(sample.seen) >= capacityReportTTL:
			summary.Stale++
			report.State, report.ReportedAt = "stale", sample.seen.Unix()
		default:
			summary.Fresh++
			report.State, report.ReportedAt, report.Usage = "fresh", sample.seen.Unix(), &sample.usage
			for _, lane := range []model.QueueLane{sample.usage.Ordinary, sample.usage.Lifecycle} {
				summary.Pending += lane.Depth
				if lane.Depth >= sample.usage.Capacity {
					summary.FullLanes++
				}
			}
		}
		reports[protocol] = report
	}
	return reports
}

func (value *Server) capacityMetricLines(status healthSnapshot, registered []map[string]any, now time.Time) []string {
	report := status.Readings
	usage := report.usage
	lines := []string{
		"# TYPE sahara_control_ready gauge",
		fmt.Sprintf("sahara_control_ready %d", boolMetric(status.Storage.Ready)),
		"# TYPE sahara_control_primary_readable gauge",
		fmt.Sprintf("sahara_control_primary_readable %d", boolMetric(status.Storage.PrimaryReadable)),
		"# TYPE sahara_control_disk_minimum_bytes gauge",
		fmt.Sprintf("sahara_control_disk_minimum_bytes %d", status.Storage.MinimumFreeBytes),
		"# TYPE sahara_control_disk_free_bytes gauge",
		"# TYPE sahara_control_tls_not_after_seconds gauge",
		"# TYPE sahara_control_tls_not_before_seconds gauge",
		"# TYPE sahara_nodes_offline gauge",
		fmt.Sprintf("sahara_nodes_offline %d", report.OfflineNodes),
		"# TYPE sahara_nodes_paused gauge",
		fmt.Sprintf("sahara_nodes_paused %d", report.PausedNodes),
		"# TYPE sahara_agent_events_remaining gauge",
		fmt.Sprintf("sahara_agent_events_remaining %d", report.Agent.Remaining),
		"# TYPE sahara_events_retained gauge",
		fmt.Sprintf("sahara_events_retained %d", usage.Events),
		"# TYPE sahara_events_capacity gauge",
		fmt.Sprintf("sahara_events_capacity %d", value.Config.MaxEvents),
		"# TYPE sahara_events_remaining gauge",
		fmt.Sprintf("sahara_events_remaining %d", report.Ordinary.Remaining),
		"# TYPE sahara_events_capacity_refusals_total counter",
		fmt.Sprintf("sahara_events_capacity_refusals_total %d", value.eventCapacity.Load()),
		"# TYPE sahara_events_risk_assessed gauge",
		fmt.Sprintf("sahara_events_risk_assessed %d", usage.Assessed),
		"# HELP sahara_events_exhaustion_seconds Time to fill at the retained arrival rate over 5 minutes, ignoring pruning. Absent without an observed rate unless already full.",
		"# TYPE sahara_events_exhaustion_seconds gauge",
	}
	if report.ExhaustionSeconds != nil {
		lines = append(lines, fmt.Sprintf("sahara_events_exhaustion_seconds %.3f", *report.ExhaustionSeconds))
	}
	if status.Storage.PrimaryFreeBytes != nil {
		lines = append(lines, fmt.Sprintf(`sahara_control_disk_free_bytes{volume="primary"} %d`, *status.Storage.PrimaryFreeBytes))
	}
	if status.Storage.ReplicaFreeBytes != nil {
		lines = append(lines, fmt.Sprintf(`sahara_control_disk_free_bytes{volume="replica"} %d`, *status.Storage.ReplicaFreeBytes))
	}
	if status.TLS.NotAfter != 0 {
		lines = append(lines, fmt.Sprintf("sahara_control_tls_not_after_seconds %d", status.TLS.NotAfter),
			fmt.Sprintf("sahara_control_tls_not_before_seconds %d", status.TLS.NotBefore))
	}
	lines = append(lines,
		"# TYPE sahara_collector_queue_depth gauge",
		"# TYPE sahara_collector_queue_remaining gauge",
		"# TYPE sahara_collector_queue_oldest_seconds gauge",
		"# TYPE sahara_collector_queue_refusals_total counter",
		"# TYPE sahara_collector_replay_failures_total counter",
		"# TYPE sahara_collector_queue_reporting gauge",
		"# TYPE sahara_collector_queue_fresh gauge",
		"# TYPE sahara_collector_queue_last_report_seconds gauge",
		"# TYPE sahara_collector_queue_full_lanes gauge",
		fmt.Sprintf("sahara_collector_queue_full_lanes %d", report.Queues.FullLanes),
	)
	for _, item := range registered {
		if revoked, _ := item["revoked"].(bool); revoked {
			continue
		}
		id, _ := item["id"].(string)
		for _, protocol := range []string{"http", "ssh"} {
			sample := report.Nodes[id].Queues[protocol]
			labels := fmt.Sprintf("node=%q,protocol=%q", id, protocol)
			lines = append(lines, fmt.Sprintf("sahara_collector_queue_fresh{%s} %d", labels, boolMetric(sample.Usage != nil)))
			if sample.ReportedAt != 0 {
				lines = append(lines, fmt.Sprintf("sahara_collector_queue_last_report_seconds{%s} %d", labels, sample.ReportedAt))
			}
			if sample.Usage == nil {
				continue
			}
			lines = append(lines,
				fmt.Sprintf("sahara_collector_queue_refusals_total{%s} %d", labels, sample.Usage.Refused),
				fmt.Sprintf("sahara_collector_replay_failures_total{%s} %d", labels, sample.Usage.ReplayFailure))
			for _, lane := range []struct {
				name  string
				usage model.QueueLane
			}{{"ordinary", sample.Usage.Ordinary}, {"lifecycle", sample.Usage.Lifecycle}} {
				key := labels + fmt.Sprintf(",lane=%q", lane.name)
				age := int64(0)
				if lane.usage.Oldest > 0 {
					age = max(0, now.Unix()-lane.usage.Oldest)
				}
				lines = append(lines,
					fmt.Sprintf("sahara_collector_queue_depth{%s} %d", key, lane.usage.Depth),
					fmt.Sprintf("sahara_collector_queue_remaining{%s} %d", key, max(0, sample.Usage.Capacity-lane.usage.Depth)),
					fmt.Sprintf("sahara_collector_queue_oldest_seconds{%s} %d", key, age))
			}
		}
	}
	return append(lines, fmt.Sprintf("sahara_collector_queue_reporting %d", report.Queues.Fresh))
}
