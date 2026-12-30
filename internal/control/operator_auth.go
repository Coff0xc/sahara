package control

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
)

// Use the matched ServeMux pattern, including the verb. New routes and
// actions are unavailable until explicitly granted. No role implies another.
func permits(role, method, pattern string) bool {
	if len(pattern) <= len(method) || pattern[:len(method)+1] != method+" " {
		return false
	}
	switch pattern {
	case assistantModelRoute, assistantReasonRoute:
		return role == operator.Administrator || role == operator.Analyst || role == operator.Auditor || role == operator.Evidence
	case activityClassificationRoute:
		return role == operator.Analyst
	case "GET /api/v1/enterprise/events/{event_id}":
		return role == operator.Analyst || role == operator.Administrator
	case summaryRoute, exportRoute, downloadRoute, overviewRoute:
		return operator.ValidRole(role)
	case dutyRead, dutyWrite:
		return role == operator.Administrator
	case holdRoute, reviewPlacementRoute, regionalReviewRead, regionalReviewWrite:
		return role == operator.Approver
	case publishPlacementRoute:
		return role == operator.Publisher
	}
	if role == operator.Administrator {
		return administratorRoute(pattern)
	}
	switch pattern {
	case "POST /api/v1/ai-trials/plan":
		return role == operator.Auditor
	case "POST /api/v1/training", "GET /api/v1/cases/{id}/sources", "POST /api/v1/cases/{id}/sources":
		return role == operator.Analyst
	case "POST /api/v1/external-observations/intelligence":
		return role == operator.Analyst
	case "GET /api/v1/external-observations/intelligence", "GET /api/v1/external-observations/sources", "GET /api/v1/external-observations/{source}/records", "GET /api/v1/external-observations/{source}/records/{event}":
		return role == operator.Analyst || role == operator.Auditor
	case "GET /api/v1/defense-regressions", "GET /api/v1/defense-regressions/{id}", "POST /api/v1/defense-regressions/{id}", "GET /api/v1/defense-regressions/{id}/analysis":
		return role == operator.Analyst || role == operator.Approver || role == operator.Auditor
	case "POST /api/v1/defense-regressions", "POST /api/v1/defense-regressions/check":
		return role == operator.Analyst
	case "POST /api/v1/ai-trials/holdout", "GET /api/v1/ai-trials/{trial_id}/labels", "POST /api/v1/ai-trials/{trial_id}/labels", "GET /api/v1/ai-trials/catalog", "GET /api/v1/ai-trials", "GET /api/v1/ai-trials/{trial_id}", "GET /api/v1/model-audit", "POST /api/v1/ai-trials/{trial_id}/verify", "POST /api/v1/ai-trials/fact-review", "POST /api/v1/ai-trials/fact-benchmark", "POST /api/v1/ai-trials/score":
		return role == operator.Auditor
	case "GET /api/v1/operator/session", "GET /api/v1/operator/sessions", "POST /api/v1/operator/sessions/revoke":
		return operator.ValidRole(role)
	case "GET /api/v1/health":
		return role == operator.Auditor
	case "GET /api/v1/approvals",
		"GET /api/v1/approvals/evidence", "POST /api/v1/approvals/evidence/{id}/{action}",
		"POST /api/v1/approvals/connectors/{id}/{action}",
		"POST /api/v1/approvals/deliveries/{id}/{action}":
		return role == operator.Approver
	case "GET /api/v1/audit", "GET /api/v1/operators", "GET /api/v1/operators/{id}/history", "GET /api/v1/operators/{id}/sessions",
		"GET /api/v1/reports/operations":
		return role == operator.Auditor
	case simulationRoute, "GET /api/v1/scenario-deployments", "GET /api/v1/scenario-templates", "POST /api/v1/scenario-workflow-releases",
		"GET /api/v1/scenario-workflow-releases", "POST /api/v1/scenario-workflow-preview",
		"PUT /api/v1/scenarios/{scenario_id}/nodes/{node_id}/deployment",
		"POST /api/v1/scenarios/{scenario_id}/nodes/{node_id}/revoke",
		"POST /api/v1/scenarios/{scenario_id}/nodes/{node_id}/cleanup":
		return role == operator.Publisher
	case "GET /api/v1/nodes":
		return role == operator.Analyst || role == operator.Evidence || role == operator.Publisher
	case "GET /api/v1/sessions", "GET /api/v1/sessions/{session_id}", sessionPathRoute,
		"GET /api/v1/sessions/{session_id}/analysis", "GET /api/v1/activity-groups",
		"GET /api/v1/ssh-connections", "GET /api/v1/workflow-timeline", workflowReplayRoute:
		return role == operator.Analyst || role == operator.Evidence
	case "GET /api/v1/alerts", "PATCH /api/v1/alerts/{alert_id}",
		"POST /api/v1/event-search",
		"GET /api/v1/case-queue", "GET /api/v1/cases/{id}/assignments", "POST /api/v1/cases/{id}/assignments",
		"GET /api/v1/cases", "GET /api/v1/cases/{id}", "GET /api/v1/cases/{id}/coverage", "POST /api/v1/cases",
		"POST /api/v1/cases/{id}/reviews", "GET /api/v1/cases/{id}/advisories",
		"GET /api/v1/cases/{id}/advisories/{sample}/history",
		"POST /api/v1/cases/{id}/advisories/{sample}/reviews":
		return role == operator.Analyst
	case "POST /api/v1/sessions/{session_id}/source-identity",
		"GET /api/v1/evidence-requests", "POST /api/v1/evidence-requests",
		"POST /api/v1/sessions/{session_id}/evidence",
		"POST /api/v1/ssh-connections/{connection_id}/evidence",
		"GET /api/v1/agent-events", "GET /api/v1/agent-baselines",
		"POST /api/v1/agent-events/{event_id}/evidence", "GET /api/v1/ai-decoy",
		"POST /api/v1/ai-decoy/events/{event_id}/evidence":
		return role == operator.Evidence
	}
	return false
}

func (s *Server) operatorRegistry() operator.Registry {
	return operator.Registry{StateDir: s.Config.StateDir, AuditKey: s.Config.AuditKey}
}
func (s *Server) operatorRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/operator/session", s.operatorLogin)
	mux.HandleFunc("DELETE /api/v1/operator/session", s.operatorLogout)
	mux.Handle("GET /api/v1/operator/session", s.namedOperator(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.JSON(w, 200, r.Context().Value(operatorSessionKey{}))
	})))
	mux.Handle("GET /api/v1/operators", s.admin(http.HandlerFunc(s.operatorList)))
	mux.Handle("GET /api/v1/operators/{id}/history", s.admin(http.HandlerFunc(s.operatorHistory)))
	mux.Handle("POST /api/v1/operators/{id}/change", s.namedOperator(http.HandlerFunc(s.managedOperatorChange)))
	mux.Handle("GET /api/v1/operator/sessions", s.namedOperator(http.HandlerFunc(s.operatorSessionList)))
	mux.Handle("POST /api/v1/operator/sessions/revoke", s.namedOperator(http.HandlerFunc(s.operatorSessionRevoke)))
	mux.Handle("GET /api/v1/operators/{id}/sessions", s.admin(http.HandlerFunc(s.operatorSessionList)))
	mux.Handle("POST /api/v1/operators/{id}/sessions/revoke", s.admin(http.HandlerFunc(s.operatorSessionRevoke)))
}

type operatorSessionKey struct{}

func withOperator(ctx context.Context, session operator.Session) context.Context {
	ctx = context.WithValue(ctx, operatorSessionKey{}, session)
	return store.WithActor(ctx, "operator:"+session.Account.ID, session.Account.Role, session.Reference)
}

func (s *Server) operatorAudit(ctx context.Context, action, pattern string) error {
	return s.Store.Write(ctx, func(tx *sql.Tx) error {
		return s.Store.Audit(ctx, tx, action, map[string]any{"route": pattern})
	})
}

func (s *Server) operatorKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if s.Config.RequireOperatorOIDC && !s.oidcOrigin(r) {
		api.Error(w, 403, "organization_login_required")
		return "", false
	}
	if !api.SecureTransport(r) {
		api.Error(w, 403, "secure_transport_required")
		return "", false
	}
	key, ok := api.BearerToken(r)
	if !ok || len(r.Header.Values("Authorization")) != 1 || s.Config.RequireOperatorOIDC && !operator.IsSession(key) {
		s.operatorFailure(w, operator.ErrInvalid)
		return "", false
	}
	return key, true
}

func (s *Server) operatorFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, operator.ErrInvalid):
		s.authFailed.Add(1)
		w.Header().Set("WWW-Authenticate", "Bearer")
		api.Error(w, 401, "unauthorized")
	case errors.Is(err, operator.ErrLimit):
		w.Header().Set("Retry-After", "60")
		api.Error(w, 503, "operator_capacity")
	case errors.Is(err, store.ErrWriteQueueFull):
		s.storageError(w, err)
	default:
		slog.Warn("operator_registry_unavailable", "component", "control")
		api.Error(w, 503, "operator_registry_unavailable")
	}
}

func (s *Server) operatorLogin(w http.ResponseWriter, r *http.Request) {
	if s.Config.RequireOperatorOIDC {
		w.Header().Set("Cache-Control", "no-store")
		s.authFailed.Add(1)
		api.Error(w, 403, "organization_login_required")
		return
	}
	key, ok := s.operatorKey(w, r)
	if !ok {
		return
	}
	if !s.operatorLogins.Allow(api.Peer(r)) || !s.operatorGlobal.Allow("all") {
		s.throttled.Add(1)
		w.Header().Set("Retry-After", "60")
		api.Error(w, 429, "rate_limited")
		return
	}
	var input struct {
		Password string `json:"password"`
	}
	if !api.DecodeJSON(w, r, &input, 1024) {
		return
	}
	select {
	case s.operatorChecks <- struct{}{}:
		defer func() { <-s.operatorChecks }()
	default:
		s.throttled.Add(1)
		w.Header().Set("Retry-After", "2")
		api.Error(w, 429, "rate_limited")
		return
	}
	registry := s.operatorRegistry()
	account, err := registry.Authenticate(r.Context(), key, []byte(input.Password), time.Now())
	if err != nil {
		s.operatorFailure(w, err)
		return
	}
	now := time.Now().UTC()
	if err = registry.Current(r.Context(), account, now); err != nil {
		s.operatorFailure(w, err)
		return
	}
	session, token, err := s.operatorSessions.Start(account, now)
	if err != nil {
		s.operatorFailure(w, err)
		return
	}
	s.sendOperatorSession(w, r, session, token, "operator_login")
}

func (s *Server) sendOperatorSession(w http.ResponseWriter, r *http.Request, session operator.Session, token, action string) {
	ctx := withOperator(r.Context(), session)
	detail := map[string]any{"route": r.Pattern}
	if session.Account.Login == operator.OIDC {
		binding, err := s.operatorRegistry().LoginBinding(ctx, session.Account, s.sso.LoginProfile(), time.Now())
		if err != nil {
			s.operatorSessions.End(token)
			s.operatorFailure(w, err)
			return
		}
		detail["login_grant"] = binding
	}
	if err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		return s.Store.Audit(ctx, tx, action, detail)
	}); err != nil {
		s.operatorSessions.End(token)
		s.storageError(w, err)
		return
	}
	response := map[string]any{"session": session, "token": token, "idle_seconds": int(operator.IdleLifetime.Seconds())}
	if s.Config.EnterprisePolicyFile != "" {
		response["enterprise"] = s.enterpriseView(session)
	}
	api.JSON(w, 201, response)
}
func (s *Server) operatorLogout(w http.ResponseWriter, r *http.Request) {
	key, ok := s.operatorKey(w, r)
	if !ok {
		return
	}
	session, ok := s.operatorSessions.End(key)
	if !ok || s.Config.RequireOperatorOIDC && session.Account.Login != operator.OIDC {
		s.operatorFailure(w, operator.ErrInvalid)
		return
	}
	// The server has already ended this login. Record that completed action
	// even if a browser tab goes away while waiting for confirmation.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
	defer cancel()
	if err := s.operatorAudit(withOperator(ctx, session), "operator_logout", r.Pattern); err != nil {
		s.storageError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) namedOperator(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, ok := s.operatorKey(w, r)
		if !ok {
			return
		}
		session, err := s.operatorSessions.Verify(r.Context(), s.operatorRegistry(), key, time.Now())
		if err == nil && (s.Config.RequireOperatorOIDC || session.Account.Role == operator.Administrator) &&
			(session.Account.Login != operator.OIDC || !s.oidcOrigin(r)) {
			err = operator.ErrInvalid
		}
		if err != nil {
			s.operatorFailure(w, err)
			return
		}
		ctx := withOperator(r.Context(), session)
		if !permits(session.Account.Role, r.Method, r.Pattern) {
			if err := s.operatorAudit(ctx, "operator_denied", r.Pattern); err != nil {
				s.storageError(w, err)
				return
			}
			api.Error(w, 403, "role_forbidden")
			return
		}
		// The existing business transactions record their own audit events.
		// Persist access to an individual session before disclosing it.
		r = r.WithContext(ctx)
		if !s.enterpriseOperatorAllowed(w, r, session) {
			return
		}
		if (r.Pattern == "GET /api/v1/sessions/{session_id}" || r.Pattern == sessionPathRoute) && validUUID(r.PathValue("session_id")) {
			if err := s.Store.Write(ctx, func(tx *sql.Tx) error {
				return s.Store.Audit(ctx, tx, "operator_session_requested", map[string]any{"session_id": r.PathValue("session_id")})
			}); err != nil {
				s.storageError(w, err)
				return
			}
		}
		if !s.evidenceAllowed(w, r, session) {
			return
		}
		next.ServeHTTP(w, r)
	})
}
func (s *Server) operatorList(w http.ResponseWriter, r *http.Request) {
	items, err := s.operatorRegistry().List(r.Context(), time.Now())
	if err != nil {
		s.operatorFailure(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	api.JSON(w, 200, map[string]any{"items": items, "limit": operator.MaxUsers})
}
func (s *Server) operatorHistory(w http.ResponseWriter, r *http.Request) {
	items, err := s.operatorRegistry().History(r.Context(), r.PathValue("id"))
	if errors.Is(err, operator.ErrInvalid) || errors.Is(err, sql.ErrNoRows) {
		api.Error(w, 404, "operator_not_found")
		return
	}
	if err != nil {
		s.operatorFailure(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	api.JSON(w, 200, map[string]any{"items": items})
}
