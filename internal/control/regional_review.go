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
	previous, err := s.Store.RegionalReviewAnchor(ctx)
	if err != nil {
		return regional.ErrReviewAuthority
	}
	if s.Config.RegionalReviewConfig == "" {
		if previous != nil {
			return regional.ErrReviewAuthority
		}
		return nil
	}
	config, err := regional.LoadReviewConfig(s.Config.RegionalReviewConfig)
	home, homeErr := enterprise.ParseBinding(s.Config.EnterpriseSite)
	if err != nil || homeErr != nil || config.Scope.Binding != home || s.Config.EnterprisePolicyFile == "" || previous != nil && previous.RegionalReviewIdentity != localReviewIdentity(config.ReviewIdentity) {
		return regional.ErrReviewAuthority
	}
	s.regionalReview, err = regional.OpenReviewAuthority(ctx, config, []byte(s.Config.AuditKey), false)
	if err != nil {
		return err
	}
	if err := s.bindRegionalReviewAnchor(ctx, previous); err != nil {
		return regional.ErrReviewAuthority
	}
	return nil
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
	var review regional.TakeoverReview
	if r.Pattern == regionalReviewWrite {
		if !api.DecodeJSON(w, r, &review, api.MaxAPIBody) {
			return
		}
	}
	registry := s.operatorRegistry()
	actor := regional.ReviewActor{Operator: session.Account.ID, Revision: session.Account.Revision, Policy: grant.digest}
	var receipt regional.ReviewReceipt
	err := registry.WithCurrentReview(ctx, session.Account, func() error {
		previous, err := s.regionalReviewPrevious(ctx)
		if err != nil {
			return err
		}
		prefix := regionalReviewPrefix(*previous)
		if r.Pattern == regionalReviewRead {
			if err := authorize(time.Now().UTC()); err != nil {
				return err
			}
			receipt, err = s.regionalReview.Read(ctx, id, prefix)
		} else {
			receipt, err = s.regionalReview.Record(ctx, id, review, actor, authorize, prefix)
		}
		if err != nil {
			return err
		}
		return s.confirmRegionalReviewReceipt(ctx, previous, receipt, authorize)
	})
	if err != nil {
		regionalReviewError(w, err)
		return
	}
	api.JSON(w, 200, receipt)
}
