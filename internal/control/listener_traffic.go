package control

import (
	"fmt"
	"sort"
	"time"

	"github.com/Coff0xc/sahara/internal/traffic"
)

type listenerSample struct {
	seen   time.Time
	values traffic.Snapshot
}

type listenerStatus struct {
	State      string           `json:"state"`
	ReportedAt int64            `json:"reported_at,omitempty"`
	Listeners  traffic.Snapshot `json:"listeners,omitempty"`
}

// terminalMu is held by the caller. A legacy heartbeat must not prolong
// an earlier report from a different process. Samples never enter storage.
func (s *Server) recordListenerSample(sensorID string, readings traffic.Snapshot, now time.Time) {
	if len(readings) == 0 {
		delete(s.listenerSamples, sensorID)
		return
	}
	if s.listenerSamples == nil {
		s.listenerSamples = make(map[string]listenerSample)
	}
	s.listenerSamples[sensorID] = listenerSample{seen: now, values: readings}
}

func (s *Server) forgetCollectorTraffic(node string) {
	s.terminalMu.Lock()
	defer s.terminalMu.Unlock()
	delete(s.listenerSamples, node+"-http")
	delete(s.listenerSamples, node+"-ssh")
	delete(s.protocolSamples, node)
	delete(s.agentDeadSamples, node)
}

func (s *Server) collectorTraffic(node string, now time.Time) map[string]listenerStatus {
	s.terminalMu.Lock()
	defer s.terminalMu.Unlock()
	result := make(map[string]listenerStatus, 2)
	for _, role := range []string{"http", "ssh"} {
		key := node + "-" + role
		sample, ok := s.listenerSamples[key]
		status := listenerStatus{State: "unknown"}
		if ok {
			status.ReportedAt = sample.seen.Unix()
			if now.Sub(sample.seen) >= capacityReportTTL || len(sample.values) == 0 {
				status.State = "stale"
				// Keep only the timestamp after expiry. Old totals cannot
				// be resurrected by a wall clock adjustment.
				s.listenerSamples[key] = listenerSample{seen: sample.seen}
			} else {
				status.State = "fresh"
				status.Listeners = sample.values
			}
		}
		result[role] = status
	}
	return result
}

// Collector values are latest samples of process totals. They may reset on
// restart or disappear at expiry, so expose gauges, never invented deltas.
func appendListenerMetrics(lines []string, health *healthReadings) []string {
	names := [...]string{"accepted", "active", "closed", "received_bytes", "sent_bytes", "closed_duration_seconds", "rejected", "limited", "tls12", "tls13", "tls_other"}
	for _, name := range names {
		lines = append(lines, "# TYPE sahara_listener_"+name+" gauge")
	}
	lines = append(lines, "# TYPE sahara_listener_report_fresh gauge", "# TYPE sahara_listener_report_timestamp_seconds gauge")
	add := func(node, role string, rows traffic.Snapshot) {
		for _, r := range rows {
			labels := fmt.Sprintf(`{node=%q,role=%q,protocol=%q}`, node, role, r.Protocol)
			values := [...]uint64{r.Accepted, r.Active, r.Closed, r.Received, r.Sent, r.DurationMS, r.Rejected, r.Limited, r.TLS12, r.TLS13, r.TLSOther}
			for i, n := range values {
				name := "sahara_listener_" + names[i] + labels
				if names[i] == "closed_duration_seconds" {
					lines = append(lines, fmt.Sprintf("%s %d.%03d", name, n/1000, n%1000))
				} else {
					lines = append(lines, fmt.Sprintf("%s %d", name, n))
				}
			}
		}
	}
	add("", "control", health.ControlTraffic)
	nodes := make([]string, 0, len(health.Nodes))
	for node := range health.Nodes {
		nodes = append(nodes, node)
	}
	sort.Strings(nodes)
	for _, node := range nodes {
		for _, role := range []string{"http", "ssh"} {
			sample, ok := health.Nodes[node].ListenerTraffic[role]
			if !ok {
				continue
			}
			lines = append(lines, fmt.Sprintf(`sahara_listener_report_fresh{node=%q,role=%q} %d`, node, role, boolMetric(sample.State == "fresh")))
			if sample.ReportedAt != 0 {
				lines = append(lines, fmt.Sprintf(`sahara_listener_report_timestamp_seconds{node=%q,role=%q} %d`, node, role, sample.ReportedAt))
			}
			if sample.State == "fresh" {
				add(node, role, sample.Listeners)
			}
		}
	}
	return lines
}
