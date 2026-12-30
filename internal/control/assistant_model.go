package control

import (
	"net/http"
	"slices"
	"strconv"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/operator"
)

const (
	assistantModelRoute  = "GET /api/v1/assistant/model"
	assistantReasonRoute = "POST /api/v1/assistant/reason"
)

// Skills may only refer to existing read endpoints. This list is the
// intersection of the assistant workspace and the underlying operator grants.
func assistantAllowed(r *http.Request) []string {
	role := operator.Administrator // legacy admin has already been authenticated
	if session, ok := r.Context().Value(operatorSessionKey{}).(operator.Session); ok {
		role = session.Account.Role
	}
	var skills []string
	for _, s := range []struct{ id, method, path string }{
		{"site-health", "GET", "/health"},
		{"node-status", "GET", "/nodes"},
		{"alert-review", "GET", "/alerts"},
		{"case-queue", "GET", "/case-queue"},
		{"delivery-review", "GET", "/health"},
		{"audit-review", "GET", "/audit"},
		{"swarm-status", "GET", "/swarm"},
		{"operations-report", "GET", "/reports/operations"},
		{"session-review", "GET", "/sessions/{session_id}/analysis"},
		{"source-correlation", "GET", "/sessions/{session_id}/analysis"},
		{"event-search", "POST", "/event-search"},
	} {
		if role != operator.Administrator && (s.id == "node-status" || s.id == "site-health") {
			continue
		}
		if permits(role, s.method, s.method+" /api/v1"+s.path) {
			skills = append(skills, s.id)
		}
	}
	return skills
}

func (s *Server) assistantModel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	configured := llm.ReviewConfigured(s.Config)
	model := ""
	var service *llm.ReviewServiceStatus
	if configured {
		model = s.reviewModelConfig(0, 0, s.Config.ReviewCallTimeout()).Model
		status := s.reviewer.service.Status()
		service = &status
	}
	api.JSON(w, 200, map[string]any{"configured": configured, "model": model, "skills": assistantAllowed(r), "service": service})
}

func (s *Server) assistantReason(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		api.Error(w, 400, "invalid_query")
		return
	}
	var req llm.AssistantRequest
	if !api.DecodeJSON(w, r, &req, 8<<10) {
		return
	}
	allowed := assistantAllowed(r)
	for _, id := range req.Skills {
		if !slices.Contains(allowed, id) {
			api.Error(w, 403, "assistant_skill_forbidden")
			return
		}
	}
	if !llm.ReviewConfigured(s.Config) {
		api.Error(w, 503, "model_unconfigured")
		return
	}
	result, reason := llm.AssistantReason(r.Context(), s.reviewModelConfig(0, 0, s.Config.ReviewCallTimeout()), req, allowed)
	switch reason {
	case "":
		api.JSON(w, 200, result)
	case "invalid_input":
		api.Error(w, 422, reason)
	case "invalid_response", "provider_rejected":
		api.Error(w, 502, reason)
	case "circuit_open":
		if seconds := s.reviewer.service.Status().RetryAfter; seconds > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(seconds))
		}
		api.Error(w, 503, reason)
	case "timeout":
		api.Error(w, 504, reason)
	case "daily_limit", "budget_exceeded", "busy":
		api.Error(w, 429, reason)
	default:
		api.Error(w, 503, reason)
	}
}
