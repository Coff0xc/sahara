package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/traffic"
)

// The enclosing API rejects repeated JSON keys. Go also matches struct
// fields case-insensitively, so a differently cased alias could otherwise
// overwrite the optional snapshot. Keep the existing strict decoder for
// every other field and leave older heartbeat contracts unchanged.
func (input *heartbeatInput) UnmarshalJSON(raw []byte) error {
	type wire heartbeatInput
	var body wire
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&body); err != nil {
		return err
	}
	if body.Protocols != nil || body.PolicyReceipt != nil {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return err
		}
		for k := range fields {
			if k != "protocol_health" && strings.EqualFold(k, "protocol_health") || k != "policy_receipt" && strings.EqualFold(k, "policy_receipt") {
				return errors.New("invalid protocol health field")
			}
		}
	}
	*input = heartbeatInput(body)
	return nil
}

type protocolSample struct {
	version int
	seen    time.Time
	summary *model.ProtocolHealth
}

type protocolStatus struct {
	State      string                `json:"state"`
	ReportedAt int64                 `json:"reported_at,omitempty"`
	Summary    *model.ProtocolHealth `json:"summary,omitempty"`
}

// Independent optional extensions can be absent. When present, both sources
// must agree on the fixed set of bound services. Counts are sampled at
// different instants, so equality of connection totals is not required.
func matchingProtocols(h *model.ProtocolHealth, trafficRows traffic.Snapshot, workflow *model.WorkflowCapabilities) bool {
	if workflow != nil && workflow.MCP != h.MCP.Enabled {
		return false
	}
	if len(trafficRows) == 0 {
		return true
	}
	for _, s := range h.Services {
		bound := false
		for _, r := range trafficRows {
			if r.Protocol == s.Protocol {
				bound = true
				break
			}
		}
		if bound != s.Enabled {
			return false
		}
	}
	return true
}

// Called under terminalMu. Incoming decoded objects belong only to this
// sample. Keep a generation fence even when a legacy heartbeat retracts it.
func (s *Server) recordProtocolSample(node string, version int, summary *model.ProtocolHealth, now time.Time) {
	if version < 1 || s.protocolSamples[node].version > version {
		return
	}
	if s.protocolSamples == nil {
		s.protocolSamples = make(map[string]protocolSample)
	}
	sample := protocolSample{version: version}
	if summary != nil {
		sample.seen = now
		sample.summary = summary
	}
	s.protocolSamples[node] = sample
}

func (s *Server) protocolHealth(node string, version int, now time.Time) *protocolStatus {
	s.terminalMu.Lock()
	defer s.terminalMu.Unlock()
	current, ok := s.protocolSamples[node]
	out := &protocolStatus{State: "unknown"}
	if !ok || version < 1 {
		return out
	}
	if current.version < version {
		s.protocolSamples[node] = protocolSample{version: version}
	}
	if current.version != version || current.seen.IsZero() || now.Before(current.seen) {
		return out
	}
	out.ReportedAt = current.seen.Unix()
	if now.Sub(current.seen) >= capacityReportTTL || current.summary == nil {
		out.State = "stale"
		current.summary = nil
		s.protocolSamples[node] = current
		return out
	}
	copy := current.summary.Clone()
	out.State = "fresh"
	out.Summary = &copy
	return out
}

// The node is an existing registered-management label. All other labels
// come from the fixed v1 vocabulary, never from a claimed operation name.
// Process totals reset on restart and are sampled gauges.
func appendProtocolMetrics(lines []string, health *healthReadings) []string {
	for _, key := range []string{"report_fresh", "timestamp_seconds", "enabled", "feature", "value"} {
		lines = append(lines, "# TYPE sahara_protocol_"+key+" gauge")
	}
	nodes := make([]string, 0, len(health.Nodes))
	for node, status := range health.Nodes {
		if status.ProtocolHealth != nil {
			nodes = append(nodes, node)
		}
	}
	sort.Strings(nodes)
	for _, node := range nodes {
		status := health.Nodes[node].ProtocolHealth
		lines = append(lines, fmt.Sprintf(`sahara_protocol_report_fresh{node=%q} %d`, node, boolMetric(status.State == "fresh")))
		if status.ReportedAt != 0 {
			lines = append(lines, fmt.Sprintf(`sahara_protocol_timestamp_seconds{node=%q} %d`, node, status.ReportedAt))
		}
		if status.State != "fresh" || !status.Summary.Valid() {
			continue
		}
		expose := func(protocol string, enabled bool, features []string, visit func(func(string, uint64))) {
			lines = append(lines, fmt.Sprintf(`sahara_protocol_enabled{node=%q,protocol=%q} %d`, node, protocol, boolMetric(enabled)))
			if !enabled {
				return
			}
			for _, feature := range features {
				lines = append(lines, fmt.Sprintf(`sahara_protocol_feature{node=%q,protocol=%q,feature=%q} 1`, node, protocol, feature))
			}
			visit(func(name string, n uint64) {
				lines = append(lines, fmt.Sprintf(`sahara_protocol_value{node=%q,protocol=%q,field=%q} %d`, node, protocol, name, n))
			})
		}
		h := status.Summary
		expose("mcp", h.MCP.Enabled, []string{"resources", "prompts", "subscriptions", "tools", "readonly_endpoint"}, h.MCP.VisitCounts)
		for _, service := range h.Services {
			features := []string{"login_records"}
			if service.Catalog {
				features = []string{"catalog"}
				if service.Navigation {
					features = append(features, "navigation")
				}
			}
			expose(service.Protocol, service.Enabled, features, service.VisitCounts)
		}
		for _, local := range h.LocalModels {
			expose(local.Protocol, local.Enabled, []string{"loopback", "read_only"}, func(emit func(string, uint64)) {
				emit("served", local.Served)
				emit("rejected", local.Rejected)
			})
		}
	}
	return lines
}
