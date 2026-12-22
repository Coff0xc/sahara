package control

import (
	"context"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
)

const workflowFreshFor = 30 * time.Second

type workflowSample struct {
	model.WorkflowCapabilities
	Seen time.Time `json:"last_report"`
}

type protocolHealth struct {
	Reported bool       `json:"reported"`
	Fresh    bool       `json:"fresh"`
	Enabled  bool       `json:"enabled"`
	Ready    bool       `json:"ready"`
	Version  string     `json:"version,omitempty"`
	Seen     *time.Time `json:"last_report,omitempty"`
}

func (value *Server) workflowHealth(node, protocol string, now time.Time) protocolHealth {
	suffix := protocol
	if protocol == "mcp" {
		suffix = "http"
	}
	value.terminalMu.Lock()
	sample, ok := value.workflows[node+"-"+suffix]
	value.terminalMu.Unlock()
	if !ok {
		return protocolHealth{}
	}
	enabled := sample.Workflow
	if protocol == "mcp" {
		enabled = sample.MCP
	}
	fresh := now.Before(sample.Seen.Add(workflowFreshFor))
	return protocolHealth{Reported: true, Fresh: fresh, Enabled: enabled && sample.Chain,
		Ready: fresh && sample.Listening && sample.Chain && enabled, Version: sample.Version, Seen: &sample.Seen}
}

func (value *Server) workflowHandoffFailure(node, protocol string) string {
	health := value.workflowHealth(node, protocol, time.Now())
	switch {
	case health.Ready:
		return ""
	case health.Fresh && !health.Enabled:
		return "capability_missing"
	default:
		return "service_unavailable"
	}
}

func validWorkflowCapabilities(sensor string, c model.WorkflowCapabilities) bool {
	return len(c.Version) > 0 && len(c.Version) <= 40 &&
		strings.IndexFunc(c.Version, func(r rune) bool {
			return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r == '.' || r == '-')
		}) < 0 &&
		(strings.HasSuffix(sensor, "-http") || (strings.HasSuffix(sensor, "-ssh") && !c.MCP))
}

func (value *Server) workflowStatus(ctx context.Context, node string) (map[string]any, error) {
	now := time.Now()
	var verifiedAt float64
	err := value.Store.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(events.created), 0)
		FROM workflow_handoffs JOIN events ON events.id=workflow_handoffs.redeemed_event
		WHERE node_id=? AND destination='mcp'`, node).Scan(&verifiedAt)
	return map[string]any{
		"http":             value.workflowHealth(node, "http", now),
		"ssh":              value.workflowHealth(node, "ssh", now),
		"mcp":              value.workflowHealth(node, "mcp", now),
		"last_verified_at": verifiedAt,
	}, err
}
