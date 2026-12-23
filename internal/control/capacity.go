package control

import (
	"fmt"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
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

// Call with terminalMu held. Expired sensor reports are discarded on writes.
func (value *Server) recordQueueUsage(sensor string, input *model.QueueUsage, now time.Time) {
	for id, sample := range value.queues {
		if now.Sub(sample.seen) >= capacityReportTTL {
			delete(value.queues, id)
		}
	}
	if input == nil {
		delete(value.queues, sensor)
		return
	}
	if value.queues == nil {
		value.queues = make(map[string]queueSample)
	}
	value.queues[sensor] = queueSample{seen: now, usage: *input}
}

func (value *Server) capacityMetricLines(usage store.CenterUsage, registered []map[string]any, now time.Time) []string {
	remaining := max(0, value.Config.MaxEvents-usage.Events)
	lines := []string{
		"# TYPE sahara_events_retained gauge",
		fmt.Sprintf("sahara_events_retained %d", usage.Events),
		"# TYPE sahara_events_capacity gauge",
		fmt.Sprintf("sahara_events_capacity %d", value.Config.MaxEvents),
		"# TYPE sahara_events_remaining gauge",
		fmt.Sprintf("sahara_events_remaining %d", remaining),
		"# TYPE sahara_events_capacity_refusals_total counter",
		fmt.Sprintf("sahara_events_capacity_refusals_total %d", value.eventCapacity.Load()),
		"# TYPE sahara_events_risk_assessed gauge",
		fmt.Sprintf("sahara_events_risk_assessed %d", usage.Assessed),
		"# HELP sahara_events_exhaustion_seconds Time to fill at the retained arrival rate over 5 minutes, ignoring pruning. Absent without an observed rate unless already full.",
		"# TYPE sahara_events_exhaustion_seconds gauge",
	}
	if remaining == 0 || usage.RecentEvents > 0 {
		seconds := 0.0
		if remaining > 0 {
			seconds = float64(remaining) * 300 / float64(usage.RecentEvents)
		}
		lines = append(lines, fmt.Sprintf("sahara_events_exhaustion_seconds %.3f", seconds))
	}
	lines = append(lines,
		"# TYPE sahara_collector_queue_depth gauge",
		"# TYPE sahara_collector_queue_remaining gauge",
		"# TYPE sahara_collector_queue_oldest_seconds gauge",
		"# TYPE sahara_collector_queue_refusals_total counter",
		"# TYPE sahara_collector_replay_failures_total counter",
		"# TYPE sahara_collector_queue_reporting gauge",
	)
	reporting := 0
	for _, item := range registered {
		if revoked, _ := item["revoked"].(bool); revoked {
			continue
		}
		id, _ := item["id"].(string)
		for _, protocol := range []string{"http", "ssh"} {
			value.terminalMu.Lock()
			sample, found := value.queues[id+"-"+protocol]
			value.terminalMu.Unlock()
			if !found || now.Sub(sample.seen) >= capacityReportTTL {
				continue
			}
			reporting++
			labels := fmt.Sprintf("node=%q,protocol=%q", id, protocol)
			lines = append(lines,
				fmt.Sprintf("sahara_collector_queue_refusals_total{%s} %d", labels, sample.usage.Refused),
				fmt.Sprintf("sahara_collector_replay_failures_total{%s} %d", labels, sample.usage.ReplayFailure))
			for _, lane := range []struct {
				name  string
				usage model.QueueLane
			}{{"ordinary", sample.usage.Ordinary}, {"lifecycle", sample.usage.Lifecycle}} {
				key := labels + fmt.Sprintf(",lane=%q", lane.name)
				age := int64(0)
				if lane.usage.Oldest > 0 {
					age = max(0, now.Unix()-lane.usage.Oldest)
				}
				lines = append(lines,
					fmt.Sprintf("sahara_collector_queue_depth{%s} %d", key, lane.usage.Depth),
					fmt.Sprintf("sahara_collector_queue_remaining{%s} %d", key, max(0, sample.usage.Capacity-lane.usage.Depth)),
					fmt.Sprintf("sahara_collector_queue_oldest_seconds{%s} %d", key, age))
			}
		}
	}
	return append(lines, fmt.Sprintf("sahara_collector_queue_reporting %d", reporting))
}
