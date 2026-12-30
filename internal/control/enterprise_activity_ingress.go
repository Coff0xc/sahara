package control

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
)

const activityAuthorizationRoute = "POST /api/v1/enterprise/activity-authorizations"

func (s *Server) authorizeEnterpriseActivity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	binding, err := enterprise.ParseBinding(s.Config.EnterpriseSite)
	if err != nil {
		api.Error(w, 404, "enterprise_site_unassigned")
		return
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		api.Error(w, 400, "invalid_activity_query")
		return
	}
	var input store.ActivityAuthorizationInput
	if !api.DecodeJSON(w, r, &input, 2048) {
		return
	}
	manager, named := r.Context().Value(operatorSessionKey{}).(operator.Session)
	token, bearer := api.BearerToken(r)
	if !named || !bearer || manager.Account.Role != operator.Administrator || manager.Account.Login != operator.OIDC {
		api.Error(w, 403, "named_administrator_required")
		return
	}
	approve := func(now time.Time) (store.ActivityIssuer, error) {
		current, err := s.operatorSessions.Verify(r.Context(), s.operatorRegistry(), token, now)
		if err != nil || current.Account != manager.Account || current.Reference != manager.Reference {
			return store.ActivityIssuer{}, store.ErrActivityAuthorization
		}
		digest, err := s.activityPolicy(binding, current.Account, now)
		if err != nil {
			return store.ActivityIssuer{}, err
		}
		return store.ActivityIssuer{Account: current.Account, Session: current.Reference, Policy: digest, Expires: current.End.Unix()}, nil
	}
	var grant store.ActivityAuthorization
	if s.regionalActivity != nil {
		grant, err = s.authorizeRegionalActivity(r.Context(), binding, input, approve)
	} else {
		grant, err = s.Store.AuthorizeEnterpriseActivity(r.Context(), binding, input, approve)
	}
	if err != nil {
		s.enterpriseActivityError(w, err)
		return
	}
	api.JSON(w, 200, grant)
}

func (s *Server) ingestEnterpriseActivity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	identity, registered := identityFrom(r.Context())
	if !registered {
		api.Error(w, 403, "registered_node_required")
		return
	}
	binding, err := enterprise.ParseBinding(s.Config.EnterpriseSite)
	if err != nil {
		api.Error(w, 404, "enterprise_site_unassigned")
		return
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		api.Error(w, 400, "invalid_activity_query")
		return
	}
	var input store.ActivitySubmission
	if !api.DecodeJSON(w, r, &input, 8<<10) {
		return
	}
	if !identity.Owns(input.Observation.SensorID, input.Observation.Transport) {
		api.Error(w, 403, "node_identity_mismatch")
		return
	}
	validate := func(issuer store.ActivityIssuer, now time.Time) error {
		return s.validateActivityIssuer(r.Context(), binding, issuer, now)
	}
	var receipt enterprise.EventReceipt
	if s.regionalActivity != nil {
		receipt, err = s.admitRegionalActivity(r.Context(), binding, identity.ID, identity.Version, input, validate)
	} else {
		receipt, err = s.Store.AdmitEnterpriseActivity(r.Context(), binding, identity.ID, identity.Version, input, validate)
	}
	if err != nil {
		s.enterpriseActivityError(w, err)
		return
	}
	if receipt.Status == "quarantined" {
		if receipt.Event.ID == "" {
			api.Error(w, 409, "activity_identity_conflict")
			return
		}
		api.JSON(w, 409, receipt)
		return
	}
	api.JSON(w, 200, receipt)
}

func (s *Server) activityPolicy(binding enterprise.Binding, account operator.Account, now time.Time) (string, error) {
	if s.Config.EnterprisePolicyFile == "" {
		return "", enterprise.ErrScope
	}
	policy, err := enterprise.LoadSitePolicy(s.Config.EnterprisePolicyFile)
	if err != nil {
		return "", enterprise.ErrScope
	}
	digest, err := policy.Authorize(binding, account, scopedPermission(activityAuthorizationRoute), now)
	if err != nil {
		return "", enterprise.ErrScope
	}
	return digest, nil
}

func (s *Server) validateActivityIssuer(ctx context.Context, binding enterprise.Binding, issuer store.ActivityIssuer, now time.Time) error {
	if issuer.Account.Role != operator.Administrator || issuer.Account.Login != operator.OIDC || now.Unix() >= issuer.Expires ||
		s.operatorRegistry().Current(ctx, issuer.Account, now) != nil {
		return store.ErrActivityAuthorization
	}
	for _, session := range s.operatorSessions.Active(issuer.Account, now) {
		if session.Reference == issuer.Session {
			digest, err := s.activityPolicy(binding, issuer.Account, now)
			if err == nil && digest == issuer.Policy {
				return nil
			}
			break
		}
	}
	return store.ErrActivityAuthorization
}

func (s *Server) enterpriseActivityError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrActivityAuthorization):
		api.Error(w, 403, "activity_authorization_required")
	case errors.Is(err, enterprise.ErrScope):
		api.Error(w, 403, "activity_scope_denied")
	case errors.Is(err, store.ErrActivityConflict):
		api.Error(w, 409, "activity_identity_conflict")
	case errors.Is(err, enterprise.ErrEvent):
		api.Error(w, 422, "invalid_enterprise_activity")
	case errors.Is(err, enterprise.ErrEventLimit):
		api.Error(w, 503, "activity_capacity")
	default:
		s.storageError(w, err)
	}
}
