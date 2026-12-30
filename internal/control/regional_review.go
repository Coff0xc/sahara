package control

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/regional"
)

const regionalReviewRead = "GET /api/v1/enterprise/recovery-reviews/{review_id}"
const regionalReviewWrite = "PUT /api/v1/enterprise/recovery-reviews/{review_id}"

func (s *Server) openRegionalReview(ctx context.Context) error {
	if s.Config.RegionalReviewConfig == "" {
		return nil
	}
	config, err := regional.LoadReviewConfig(s.Config.RegionalReviewConfig)
	home, homeErr := enterprise.ParseBinding(s.Config.EnterpriseSite)
	if err != nil || homeErr != nil || config.Scope.Binding != home || s.Config.EnterprisePolicyFile == "" {
		return regional.ErrReviewAuthority
	}
	s.regionalReview, err = regional.OpenReviewAuthority(ctx, config, []byte(s.Config.AuditKey), false)
	return err
}

func regionalReviewError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, regional.ErrReviewMissing):
		api.Error(w, 404, "regional_review_missing")
	case errors.Is(err, regional.ErrConflict):
		api.Error(w, 409, "regional_review_conflict")
	case errors.Is(err, regional.ErrReviewDenied):
		api.Error(w, 422, "regional_review_unverified")
	case errors.Is(err, operator.ErrInvalid), errors.Is(err, enterprise.ErrPolicy):
		api.Error(w, 403, "regional_review_denied")
	default:
		api.Error(w, 503, "regional_review_unavailable")
	}
}

func (s *Server) reviewRegionalEvidence(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.regionalReview == nil {
		api.Error(w, 404, "regional_review_disabled")
		return
	}
	id := r.PathValue("review_id")
	if !validUUID(id) || r.URL.ForceQuery || r.URL.RawQuery != "" {
		api.Error(w, 400, "regional_review_request")
		return
	}
	grant, ok := r.Context().Value(policyContextKey{}).(policyContext)
	session, authenticated := r.Context().Value(operatorSessionKey{}).(operator.Session)
	if !ok || !authenticated || grant.permission != scopedPermission(r.Pattern) || session.Account.Role != operator.Approver {
		s.rejectSiteGrant(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	// The registry mutation lock spans the write callback. Policy is loaded
	// independently again just before the reviewed state is committed.
	authorize := func(now time.Time) error {
		if session.Account.At(now).Status != "active" || !now.Before(session.End) {
			return enterprise.ErrPolicy
		}
		policy, err := enterprise.LoadSitePolicy(s.Config.EnterprisePolicyFile)
		if err != nil {
			return enterprise.ErrPolicy
		}
		digest, err := policy.Authorize(grant.home, session.Account, grant.permission, now)
		if err != nil || digest != grant.digest {
			return enterprise.ErrPolicy
		}
		return nil
	}
	registry := s.operatorRegistry()
	var receipt regional.ReviewReceipt
	if r.Pattern == regionalReviewRead {
		var err error
		receipt, err = s.regionalReview.Read(ctx, id)
		if err != nil {
			regionalReviewError(w, err)
			return
		}
		now := time.Now()
		if authorize(now) != nil || registry.Current(ctx, session.Account, now) != nil {
			s.rejectSiteGrant(w, r)
			return
		}
	} else {
		var review regional.TakeoverReview
		if !api.DecodeJSON(w, r, &review, api.MaxAPIBody) {
			return
		}
		actor := regional.ReviewActor{Operator: session.Account.ID, Revision: session.Account.Revision, Policy: grant.digest}
		err := registry.WithCurrentReview(ctx, session.Account, func() error {
			var err error
			receipt, err = s.regionalReview.Record(ctx, id, review, actor, authorize)
			return err
		})
		if err != nil {
			regionalReviewError(w, err)
			return
		}
	}
	api.JSON(w, 200, receipt)
}
