package control

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
)

const dutyRead = "GET /api/v1/enterprise/duty"
const dutyWrite = "POST /api/v1/enterprise/duty"

func (s *Server) enterpriseDuty(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	g, ok := ctx.Value(policyContextKey{}).(policyContext)
	session, identified := ctx.Value(operatorSessionKey{}).(operator.Session)
	if !ok || !identified || g.permission != scopedPermission(dutyRead) {
		s.rejectSiteGrant(w, r)
		return
	}
	// The assignee must also be a current, authorized local analyst.
	eligible := func(ctx context.Context) ([]string, error) {
		policy, err := enterprise.LoadSitePolicy(s.Config.EnterprisePolicyFile)
		if err != nil {
			return nil, store.ErrAssignmentActor
		}
		now := time.Now()
		digest, err := policy.Authorize(g.home, session.Account, g.permission, now)
		if err != nil || digest != g.digest || s.operatorRegistry().Current(ctx, session.Account, now) != nil {
			return nil, store.ErrAssignmentActor
		}
		accounts, err := s.operatorRegistry().List(ctx, now)
		if err != nil {
			return nil, err
		}
		ids := []string{}
		for _, a := range accounts {
			if a.Role != operator.Analyst || s.Config.RequireOperatorOIDC && a.Login != operator.OIDC {
				continue
			}
			if _, err := policy.Authorize(g.home, a, enterprise.Permission{Action: "investigate", Class: "observations"}, now); err == nil {
				ids = append(ids, a.ID)
			}
		}
		return ids, nil
	}
	if r.Method == http.MethodGet {
		f, err := queueQuery(r, true)
		if err != nil || f.Limit != 20 {
			s.assignmentError(w, store.ErrAssignmentInput)
			return
		}
		items, total, err := s.Store.OpenDuties(ctx, g.home, f.Offset)
		if err != nil {
			s.assignmentError(w, err)
			return
		}
		ids, err := eligible(ctx)
		if err != nil {
			s.assignmentError(w, err)
			return
		}
		api.JSON(w, 200, map[string]any{"items": items, "total": total, "analysts": ids})
		return
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		api.Error(w, 400, "invalid_duty_query")
		return
	}
	var in store.DutyChange
	if !api.DecodeJSON(w, r, &in, 2048) {
		return
	}
	receipt, err := s.Store.AssignDuty(ctx, g.home, in, func(ctx context.Context, target string) error {
		ids, err := eligible(ctx)
		if err != nil {
			return err
		}
		if target != "" && !slices.Contains(ids, target) {
			return errUnavailableAssignee
		}
		return nil
	})
	if err != nil {
		s.assignmentError(w, err)
		return
	}
	api.JSON(w, 200, receipt)
}
