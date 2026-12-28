package control

import (
	"context"
	"net/http"
	"reflect"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
	"github.com/Coff0xc/sahara/internal/store"
)

const topologyFreshFor = 90 * time.Second
const topologyPolicyFreshFor = 30 * time.Second

type topologySample struct {
	Version  int
	Seen     time.Time
	Workflow *model.WorkflowCapabilities
	Policy   *model.PolicyReceipt
}

type topologyService struct {
	Name         string               `json:"name"`
	Required     bool                 `json:"required"`
	State        string               `json:"state"`
	Reason       string               `json:"reason"`
	ReportedAt   int64                `json:"reported_at,omitempty"`
	Capabilities any                  `json:"capabilities,omitempty"`
	Policy       *model.PolicyReceipt `json:"policy_receipt,omitempty"`
	PolicyStatus string               `json:"policy_status,omitempty"`
}

type topologyNode struct {
	Lifecycle           []deviceChange             `json:"lifecycle"`
	LifecycleStatus     string                     `json:"lifecycle_status"`
	ID                  string                     `json:"id"`
	Label               string                     `json:"label"`
	RegistrationVersion int                        `json:"registration_version"`
	Registration        string                     `json:"registration"`
	State               string                     `json:"state"`
	DesiredPolicy       model.Policy               `json:"desired_policy"`
	PolicySource        string                     `json:"policy_source"`
	PolicyReport        string                     `json:"policy_report"`
	Services            []topologyService          `json:"services"`
	Scenarios           []store.ScenarioAssignment `json:"scenarios"`
}

// Only authenticated heartbeats for the current registration generation can
// establish service readiness. Reports are intentionally lost on hub restart.
func (s *Server) recordTopologySample(sensor string, version int, workflow *model.WorkflowCapabilities, policy *model.PolicyReceipt, now time.Time) {
	if s.topologySamples == nil {
		s.topologySamples = make(map[string]topologySample)
	}
	if previous := s.topologySamples[sensor]; previous.Version <= version {
		s.topologySamples[sensor] = topologySample{Version: version, Seen: now, Workflow: workflow, Policy: policy}
	}
}

func (s *Server) topologyService(nodeID, name string, version int, revoked bool, now time.Time) topologyService {
	result := topologyService{Name: name, Required: name != "agent", State: "unknown", Reason: "awaiting_current_registration_heartbeat"}
	if revoked {
		result.State, result.Reason = "revoked", "registration_revoked"
		return result
	}
	s.terminalMu.Lock()
	sample := s.topologySamples[nodeID+"-"+name]
	s.terminalMu.Unlock()
	if sample.Version != version || sample.Seen.IsZero() || now.Before(sample.Seen) {
		return result
	}
	result.ReportedAt = sample.Seen.Unix()
	if now.Sub(sample.Seen) >= topologyFreshFor {
		result.State, result.Reason = "stale", "heartbeat_expired"
		return result
	}
	result.State, result.Reason = "reported", "authenticated_heartbeat"
	result.Policy = sample.Policy
	if sample.Policy != nil && now.Sub(sample.Seen) >= topologyPolicyFreshFor {
		result.PolicyStatus = "stale"
	}
	if sample.Workflow != nil {
		result.Capabilities = *sample.Workflow
		if sample.Workflow.Listening {
			result.State, result.Reason = "ready", "reported_listener_ready"
		} else {
			result.State, result.Reason = "degraded", "reported_listener_unavailable"
		}
	}
	return result
}

func (s *Server) siteTopology(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		api.Error(w, http.StatusBadRequest, "unexpected_query")
		return
	}
	now := time.Now()
	siteNodes, byState, err := s.topologyNodes(r.Context(), now)
	if err != nil {
		s.storageError(w, err)
		return
	}
	registry := serviceaccount.Registry{StateDir: s.Config.StateDir, AuditKey: s.Config.AuditKey}
	accounts, err := registry.List(now)
	if err != nil {
		api.Error(w, http.StatusServiceUnavailable, "service_account_registry_unavailable")
		return
	}
	receipts, auditVerified, err := s.fleetAudit(r.Context(), now, siteNodes)
	if err != nil {
		s.storageError(w, err)
		return
	}
	state := "empty"
	if byState["ready"] > 0 {
		state = "ready"
	}
	if byState["reported"] > 0 {
		state = "reported"
	}
	if byState["degraded"] > 0 {
		state = "degraded"
	}
	if len(siteNodes) > 0 && byState["revoked"] == len(siteNodes) {
		state = "revoked"
	}
	api.JSON(w, http.StatusOK, map[string]any{
		"generated_at": now.Unix(), "observation_scope": "current_control_center",
		"sites":            []map[string]any{{"id": "current", "state": state, "node_counts": byState, "nodes": siteNodes}},
		"service_accounts": accounts, "fleet_enrollments": receipts, "fleet_enrollments_audit_verified": auditVerified, "operator_sso_required": s.Config.RequireOperatorOIDC,
	})
}

func (s *Server) topologyNodes(ctx context.Context, now time.Time) ([]topologyNode, map[string]int, error) {
	items, err := s.Registry.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	assignments, err := s.Store.ScenarioAssignments(ctx, "")
	if err != nil {
		return nil, nil, err
	}

	siteNodes := make([]topologyNode, 0, len(items))
	byState := map[string]int{"ready": 0, "reported": 0, "degraded": 0, "revoked": 0}
	scenarios := make(map[string][]store.ScenarioAssignment)
	for _, assignment := range assignments {
		scenarios[assignment.NodeID] = append(scenarios[assignment.NodeID], assignment)
	}
	for _, item := range items {
		id, version := item["id"].(string), item["version"].(int)
		revoked := item["revoked"].(bool)
		n := topologyNode{Lifecycle: []deviceChange{}, LifecycleStatus: "unknown", ID: id, Label: item["label"].(string), RegistrationVersion: version, Registration: "active",
			State: "reported", DesiredPolicy: item["effective_policy"].(model.Policy),
			PolicySource: item["policy_source"].(string), PolicyReport: "not_reported", Scenarios: scenarios[id]}
		if n.Scenarios == nil {
			n.Scenarios = []store.ScenarioAssignment{}
		}
		if revoked {
			n.Registration, n.State = "revoked", "revoked"
		}
		for _, role := range []string{"http", "ssh", "agent"} {
			service := s.topologyService(id, role, version, revoked, now)
			if service.Required && service.PolicyStatus == "" {
				service.PolicyStatus = "not_reported"
				if service.Policy != nil {
					switch {
					case service.Policy.State != "live":
						service.PolicyStatus = service.Policy.State
					case service.Policy.Policy.ExpiresAt != nil && *service.Policy.Policy.ExpiresAt <= float64(now.Unix()):
						service.PolicyStatus = "expired"
					case reflect.DeepEqual(service.Policy.Policy, n.DesiredPolicy):
						service.PolicyStatus = "matched"
					default:
						service.PolicyStatus = "mismatched"
					}
				}
			}
			if service.Required && !revoked && (service.State != "reported" && service.State != "ready" || service.PolicyStatus != "matched" && service.PolicyStatus != "not_reported") {
				n.State = "degraded"
			}
			n.Services = append(n.Services, service)
		}
		if n.Services[0].PolicyStatus == "matched" && n.Services[1].PolicyStatus == "matched" {
			n.PolicyReport = "matched"
		} else if n.Services[0].Policy != nil || n.Services[1].Policy != nil {
			n.PolicyReport = "incomplete_or_mismatched"
		}
		if n.State != "degraded" && !revoked && n.PolicyReport == "matched" &&
			n.Services[0].State == "ready" && n.Services[1].State == "ready" {
			n.State = "ready"
		}
		var models []model.LocalModelHealth
		var modelsReported int64
		if n.Services[0].State == "reported" || n.Services[0].State == "ready" {
			protocol := s.protocolHealth(id, version, now)
			if protocol.State == "fresh" && protocol.Summary != nil {
				summary := protocol.Summary
				models, modelsReported = summary.LocalModels, protocol.ReportedAt
				n.Services[0].Capabilities = map[string]any{"listener": n.Services[0].Capabilities, "protocols": summary}
				for _, svc := range summary.Services {
					state, reason := "disabled", "reported_disabled"
					if svc.Enabled {
						state, reason = "reported", "reported_enabled"
					}
					n.Services = append(n.Services, topologyService{Name: svc.Protocol, State: state, Reason: reason, ReportedAt: protocol.ReportedAt, Capabilities: svc})
				}
				state, reason := "disabled", "reported_disabled"
				if summary.MCP.Enabled {
					state, reason = "reported", "reported_enabled"
				}
				n.Services = append(n.Services, topologyService{Name: "mcp", State: state, Reason: reason, ReportedAt: protocol.ReportedAt, Capabilities: summary.MCP})
			}
		}
		if len(n.Services) == 3 {
			for _, optional := range []string{"redis", "ftp", "mysql", "smtp", "telnet", "status", "mcp"} {
				state, reason := "unknown", "no_current_protocol_report"
				if revoked {
					state, reason = "revoked", "registration_revoked"
				}
				n.Services = append(n.Services, topologyService{Name: optional, State: state, Reason: reason})
			}
		}
		for i, name := range model.LocalModelNames() {
			svc := topologyService{Name: name, State: "unknown", Reason: "no_current_model_report"}
			if revoked {
				svc.State, svc.Reason = "revoked", "registration_revoked"
			} else if len(models) == model.LocalModelCount {
				svc.ReportedAt, svc.Capabilities = modelsReported, models[i]
				svc.State, svc.Reason = "disabled", "reported_disabled"
				if models[i].Enabled {
					svc.State, svc.Reason = "reported", "reported_enabled"
				}
			}
			n.Services = append(n.Services, svc)
		}
		byState[n.State]++
		siteNodes = append(siteNodes, n)
	}
	return siteNodes, byState, nil
}
