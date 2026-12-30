package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
)

var errEnterprisePolicyOmitted = errors.New("enterprise policy required: restore the registered TRAP_ENTERPRISE_SITE and TRAP_ENTERPRISE_POLICY_FILE before restarting")

// Activation is a one-way production safety check like the existing OIDC
// policy. An unconfigured legacy database receives no marker. The audit chain
// records the site, never the policy path, grant list, or bearer.
func (s *Server) applyEnterprisePolicy(ctx context.Context) error {
	const action = "enterprise_policy_enabled"
	var raw string
	err := s.Store.DB.QueryRowContext(ctx, "SELECT detail FROM audit WHERE action=? ORDER BY id DESC LIMIT 1", action).Scan(&raw)
	newSite := errors.Is(err, sql.ErrNoRows)
	if newSite && s.Config.EnterprisePolicyFile == "" {
		return nil
	}
	if err != nil && !newSite {
		return errLoginPolicy
	}
	home, err := enterprise.ParseBinding(s.Config.EnterpriseSite)
	if err != nil || s.Config.EnterprisePolicyFile == "" {
		return errEnterprisePolicyOmitted
	}
	if ok, err := s.Store.VerifyAudit(ctx); err != nil || !ok {
		return errLoginPolicy
	}
	if !newSite {
		var prior struct {
			Home string `json:"binding"`
		}
		if json.Unmarshal([]byte(raw), &prior) != nil || prior.Home != home.Key() {
			return errEnterprisePolicyOmitted
		}
		return nil
	}
	if err = s.Store.RequireEnterpriseHome(ctx, home, true); err != nil {
		return errEnterprisePolicyOmitted
	}
	return s.Store.Write(ctx, func(tx *sql.Tx) error { return s.Store.Audit(ctx, tx, action, map[string]any{"binding": home.Key()}) })
}

const (
	summaryRoute          = "GET /api/v1/enterprise/summary"
	exportRoute           = "POST /api/v1/enterprise/summary/exports"
	downloadRoute         = "GET /api/v1/enterprise/summary/exports/{id}"
	holdRoute             = "PUT /api/v1/enterprise/evidence-holds"
	reviewPlacementRoute  = "POST /api/v1/enterprise/releases/review"
	publishPlacementRoute = "POST /api/v1/enterprise/releases"
)

func (s *Server) enterprisePolicyRoutes(mux *http.ServeMux) {
	exports := &summaryExports{server: s, items: map[string]*summaryJob{}}
	mux.Handle(summaryRoute, s.namedOperator(http.HandlerFunc(s.enterpriseSummary)))
	mux.Handle(activityClassificationRoute, s.namedOperator(http.HandlerFunc(s.activityClassification)))
	mux.Handle(exportRoute, s.namedOperator(http.HandlerFunc(exports.queue)))
	mux.Handle(downloadRoute, s.namedOperator(http.HandlerFunc(exports.download)))
	mux.Handle(holdRoute, s.namedOperator(http.HandlerFunc(s.enterpriseHold)))
	mux.Handle(regionalReviewRead, s.namedOperator(http.HandlerFunc(s.reviewRegionalEvidence)))
	mux.Handle(regionalReviewWrite, s.namedOperator(http.HandlerFunc(s.reviewRegionalEvidence)))
}

func scopedPermission(pattern string) enterprise.Permission {
	switch pattern {
	case activityAuthorizationRoute:
		return enterprise.Permission{Action: "assign", Class: "inventory"}
	case dutyRead, dutyWrite:
		return enterprise.Permission{Action: "handoff", Class: "cases"}
	case overviewRoute:
		return enterprise.Permission{Action: "overview", Class: "summary"}
	case summaryRoute:
		return enterprise.Permission{Action: "read", Class: "summary"}
	case exportRoute, downloadRoute:
		return enterprise.Permission{Action: "export", Class: "summary"}
	case holdRoute:
		return enterprise.Permission{Action: "hold", Class: "evidence"}
	case reviewPlacementRoute:
		return enterprise.Permission{Action: "review", Class: "placement"}
	case regionalReviewRead, regionalReviewWrite:
		return enterprise.Permission{Action: "review", Class: "recovery"}
	case publishPlacementRoute:
		return enterprise.Permission{Action: "publish", Class: "placement"}
	case "GET /api/v1/enterprise/inventory", nodeLabelReadRoute:
		return enterprise.Permission{Action: "read", Class: "inventory"}
	case "POST /api/v1/enterprise/inventory/preview", "PUT /api/v1/enterprise/inventory", nodeLabelWriteRoute:
		return enterprise.Permission{Action: "assign", Class: "inventory"}
	case "POST /api/v1/enterprise/plan/preview":
		return enterprise.Permission{Action: "plan", Class: "inventory"}
	case activityClassificationRoute, workflowReplayRoute, "GET /api/v1/enterprise/events/{event_id}", "GET /api/v1/sessions", "GET /api/v1/sessions/{session_id}", sessionPathRoute, "GET /api/v1/sessions/{session_id}/analysis", "GET /api/v1/activity-groups", "GET /api/v1/ssh-connections", "GET /api/v1/workflow-timeline", "GET /api/v1/alerts", "POST /api/v1/event-search":
		return enterprise.Permission{Action: "investigate", Class: "observations"}
	case "GET /api/v1/evidence-requests", "POST /api/v1/evidence-requests":
		return enterprise.Permission{Action: "request", Class: "evidence"}
	case "GET /api/v1/approvals/evidence", "POST /api/v1/approvals/evidence/{id}/{action}":
		return enterprise.Permission{Action: "review", Class: "evidence"}
	case "POST /api/v1/sessions/{session_id}/source-identity", "POST /api/v1/sessions/{session_id}/evidence", "POST /api/v1/ssh-connections/{connection_id}/evidence", "POST /api/v1/agent-events/{event_id}/evidence", "POST /api/v1/ai-decoy/events/{event_id}/evidence":
		return enterprise.Permission{Action: "read", Class: "original"}
	case simulationRoute, "GET /api/v1/scenario-deployments", "GET /api/v1/scenario-templates", "POST /api/v1/scenario-workflow-releases", "GET /api/v1/scenario-workflow-releases", "POST /api/v1/scenario-workflow-preview", "PUT /api/v1/scenarios/{scenario_id}/nodes/{node_id}/deployment", "POST /api/v1/scenarios/{scenario_id}/nodes/{node_id}/revoke", "POST /api/v1/scenarios/{scenario_id}/nodes/{node_id}/cleanup":
		return enterprise.Permission{Action: "publish", Class: "scenario"}
	}
	return enterprise.Permission{}
}

// Login hints only affect navigation. Each request reopens the local policy
// and independently checks the current grant and the persisted home.
func (s *Server) enterpriseView(session operator.Session) map[string]bool {
	view := map[string]bool{}
	home, err := enterprise.ParseBinding(s.Config.EnterpriseSite)
	if err != nil {
		return view
	}
	p, err := enterprise.LoadSitePolicy(s.Config.EnterprisePolicyFile)
	if err != nil {
		return view
	}
	for key, route := range map[string]string{
		"duty": dutyRead, "overview": overviewRoute, "read": summaryRoute, "export": exportRoute, "hold": holdRoute,
		"review": "GET /api/v1/approvals/evidence", "request": "GET /api/v1/evidence-requests",
		"investigate": "GET /api/v1/sessions", "inventory": "GET /api/v1/enterprise/inventory",
		"assign":           "PUT /api/v1/enterprise/inventory",
		"placement_review": reviewPlacementRoute, "placement_publish": publishPlacementRoute,
	} {
		if _, err := p.Authorize(home, session.Account, scopedPermission(route), time.Now()); err == nil {
			view[key] = true
		}
	}
	return view
}

type policyContextKey struct{}
type policyContext struct {
	home       enterprise.Binding
	permission enterprise.Permission
	digest     string
}

func (s *Server) checkSiteGrant(ctx context.Context, session operator.Session, want enterprise.Permission) (policyContext, error) {
	home, err := enterprise.ParseBinding(s.Config.EnterpriseSite)
	if err != nil || want.Action == "" || session.Reference == "" {
		return policyContext{}, enterprise.ErrPolicy
	}
	policy, err := enterprise.LoadSitePolicy(s.Config.EnterprisePolicyFile)
	if err != nil {
		return policyContext{}, err
	}
	hash, err := policy.Authorize(home, session.Account, want, time.Now())
	if err != nil {
		return policyContext{}, err
	}
	bootstrap := want.Class == "inventory" && (want.Action == "read" || want.Action == "assign")
	if err = s.Store.RequireEnterpriseHome(ctx, home, bootstrap); err != nil {
		return policyContext{}, err
	}
	return policyContext{home, want, hash}, nil
}

func (s *Server) rejectSiteGrant(w http.ResponseWriter, r *http.Request) bool {
	if err := s.operatorAudit(r.Context(), "enterprise_denied", r.Pattern); err != nil {
		s.storageError(w, err)
		return false
	}
	api.Error(w, http.StatusForbidden, "enterprise_scope_denied")
	return false
}

func (s *Server) enterpriseLegacyAllowed(w http.ResponseWriter, r *http.Request) bool {
	if s.Config.EnterprisePolicyFile == "" {
		return true
	}
	return s.rejectSiteGrant(w, r)
}

// Applied after normal role checks, never as an alternative to them. Only
// session introspection and termination survive a revoked data grant.
func (s *Server) enterpriseOperatorAllowed(w http.ResponseWriter, r *http.Request, session operator.Session) bool {
	if s.Config.EnterprisePolicyFile == "" {
		switch r.Pattern {
		case activityClassificationRoute, dutyRead, dutyWrite, overviewRoute, summaryRoute, exportRoute, downloadRoute, holdRoute, reviewPlacementRoute, publishPlacementRoute, regionalReviewRead, regionalReviewWrite:
			api.Error(w, http.StatusNotFound, "enterprise_policy_disabled")
			return false
		}
		return true
	}
	switch r.Pattern {
	case "GET /api/v1/operator/session", "GET /api/v1/operator/sessions", "POST /api/v1/operator/sessions/revoke":
		return true
	}
	grant, err := s.checkSiteGrant(r.Context(), session, scopedPermission(r.Pattern))
	if err != nil {
		return s.rejectSiteGrant(w, r)
	}
	if err = s.Store.Write(r.Context(), func(tx *sql.Tx) error {
		return s.Store.Audit(r.Context(), tx, "enterprise_authorized", map[string]any{"route": r.Pattern, "action": grant.permission.Action, "class": grant.permission.Class, "policy": grant.digest})
	}); err != nil {
		s.storageError(w, err)
		return false
	}
	*r = *r.WithContext(context.WithValue(r.Context(), policyContextKey{}, grant))
	return true
}

func (s *Server) enterpriseHold(w http.ResponseWriter, r *http.Request) {
	grant := r.Context().Value(policyContextKey{}).(policyContext)
	var input store.EnterpriseHold
	if r.URL.RawQuery != "" {
		api.Error(w, 400, "invalid_hold_query")
		return
	}
	if !api.DecodeJSON(w, r, &input, 1024) {
		return
	}
	now := time.Now()
	if !input.Valid(now) {
		api.Error(w, 422, "invalid_hold")
		return
	}
	if err := s.Store.SetEnterpriseHold(r.Context(), grant.home, input, now); err != nil {
		if errors.Is(err, store.ErrEvidenceApproval) || errors.Is(err, enterprise.ErrScope) {
			s.rejectSiteGrant(w, r)
			return
		}
		s.operationsError(w, err)
		return
	}
	w.WriteHeader(204)
}
