package control

import (
	"fmt"
	"sort"
	"time"

	"github.com/Coff0xc/sahara/internal/delivery"
)

type agentDeadSample struct {
	version int
	seen    time.Time
	summary delivery.AgentDeadSummary
}

type agentDeadStatus struct {
	State      string                     `json:"state"`
	ReportedAt int64                      `json:"reported_at,omitempty"`
	Summary    *delivery.AgentDeadSummary `json:"summary,omitempty"`
}

// Caller holds terminalMu. Only the most recent registered gateway heartbeat
// may supply these totals. An omitted report retracts the previous sample.
func (s *Server) recordAgentDeadSample(node string, version int, summary *delivery.AgentDeadSummary, now time.Time) {
	if summary == nil || version < 1 {
		delete(s.agentDeadSamples, node)
		return
	}
	if s.agentDeadSamples == nil {
		s.agentDeadSamples = make(map[string]agentDeadSample)
	}
	s.agentDeadSamples[node] = agentDeadSample{version: version, seen: now, summary: *summary}
}

func (s *Server) agentDeadHealth(node string, version int, now time.Time) *agentDeadStatus {
	s.terminalMu.Lock()
	defer s.terminalMu.Unlock()
	x, ok := s.agentDeadSamples[node]
	if !ok || version < 1 || x.version != version {
		if ok && x.version < version {
			delete(s.agentDeadSamples, node)
		}
		return &agentDeadStatus{State: "unknown"}
	}
	out := &agentDeadStatus{State: "stale", ReportedAt: x.seen.Unix()}
	age := now.Sub(x.seen)
	if age < 0 {
		// A concurrent arrival after the beginning of this diagnostic read
		// belongs to the next snapshot.
		return &agentDeadStatus{State: "unknown"}
	}
	if age >= capacityReportTTL || x.summary.Limit == 0 {
		x.summary = delivery.AgentDeadSummary{}
		s.agentDeadSamples[node] = x
		return out
	}
	out.State, out.Summary = "fresh", &x.summary
	return out
}

// These are snapshots, not counters. Suppress data when a node is revoked,
// an optional gateway is absent, or a report has exceeded its useful life.
func appendAgentDeadMetrics(lines []string, health *healthReadings) []string {
	for _, key := range []string{"report_fresh", "timestamp_seconds", "depth", "limit", "by_reason", "by_age"} {
		lines = append(lines, "# TYPE sahara_agent_deadletter_"+key+" gauge")
	}
	nodes := make([]string, 0, len(health.Nodes))
	for node, status := range health.Nodes {
		if status.AgentDead != nil {
			nodes = append(nodes, node)
		}
	}
	sort.Strings(nodes)
	for _, node := range nodes {
		r := health.Nodes[node].AgentDead
		lines = append(lines, fmt.Sprintf(`sahara_agent_deadletter_report_fresh{node=%q} %d`, node, boolMetric(r.State == "fresh")))
		if r.ReportedAt != 0 {
			lines = append(lines, fmt.Sprintf(`sahara_agent_deadletter_timestamp_seconds{node=%q} %d`, node, r.ReportedAt))
		}
		if r.State != "fresh" || r.Summary == nil {
			continue
		}
		x := r.Summary
		lines = append(lines,
			fmt.Sprintf(`sahara_agent_deadletter_depth{node=%q} %d`, node, x.Total),
			fmt.Sprintf(`sahara_agent_deadletter_limit{node=%q} %d`, node, x.Limit))
		for i, label := range [...]string{"invalid", "control_400", "control_409", "control_422", "other"} {
			n := [...]int{x.Invalid, x.Control400, x.Control409, x.Control422, x.Other}[i]
			lines = append(lines, fmt.Sprintf(`sahara_agent_deadletter_by_reason{node=%q,reason=%q} %d`, node, label, n))
		}
		for i, label := range [...]string{"under_hour", "under_day", "older", "unknown_age"} {
			n := [...]int{x.UnderHour, x.UnderDay, x.Older, x.UnknownAge}[i]
			lines = append(lines, fmt.Sprintf(`sahara_agent_deadletter_by_age{node=%q,age=%q} %d`, node, label, n))
		}
	}
	return lines
}
