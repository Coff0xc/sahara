package control

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
)

func (s *Server) caseAssignmentRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/case-queue", s.admin(http.HandlerFunc(s.caseQueue)))
	mux.Handle("GET /api/v1/cases/{id}/assignments", s.admin(http.HandlerFunc(s.assignmentHistory)))
	mux.Handle("POST /api/v1/cases/{id}/assignments", s.admin(http.HandlerFunc(s.changeAssignment)))
}

func queueQuery(r *http.Request, history bool) (store.QueueFilter, error) {
	var filter store.QueueFilter
	if len(r.URL.RawQuery) > 512 {
		return filter, store.ErrAssignmentInput
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return filter, store.ErrAssignmentInput
	}
	for name, values := range q {
		if len(values) != 1 || values[0] == "" {
			return filter, store.ErrAssignmentInput
		}
		switch name {
		case "offset", "limit":
		case "owner", "status", "scope", "reference", "anchor", "cursor", "watermark":
			if history {
				return filter, store.ErrAssignmentInput
			}
		default:
			return filter, store.ErrAssignmentInput
		}
	}
	if q.Has("cursor") && q.Has("offset") {
		return filter, store.ErrAssignmentInput
	}
	filter.Cursor, filter.Watermark, filter.Scope = q.Get("cursor"), q.Get("watermark"), q.Get("scope")
	if filter.Offset, err = queryInt(q.Get("offset"), 0, 0, 10000); err != nil {
		return filter, store.ErrAssignmentInput
	}
	if filter.Limit, err = queryInt(q.Get("limit"), 20, 1, 100); err != nil {
		return filter, store.ErrAssignmentInput
	}
	filter.Status, filter.Owner = q.Get("status"), q.Get("owner")
	filter.Reference, filter.Anchor = strings.ToLower(q.Get("reference")), q.Get("anchor")
	switch q.Get("scope") {
	case "":
	case "unassigned":
		filter.Unassigned = true
	case "mine":
		if filter.Owner != "" {
			return filter, store.ErrAssignmentInput
		}
		filter.Owner = store.LegacyCaseOwner
		if session, ok := r.Context().Value(operatorSessionKey{}).(operator.Session); ok {
			filter.Owner = session.Account.ID
		}
	default:
		return filter, store.ErrAssignmentInput
	}
	return filter, nil
}

func (s *Server) assignmentError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrQueueChanged):
		api.Error(w, http.StatusConflict, "case_queue_changed")
	case errors.Is(err, store.ErrAssignmentInput):
		api.Error(w, 422, "validation_failed")
	case errors.Is(err, store.ErrAssignmentActor):
		api.Error(w, 403, "role_forbidden")
	case errors.Is(err, errUnavailableAssignee):
		api.Error(w, 422, "assignee_unavailable")
	case errors.Is(err, operator.ErrInvalid), errors.Is(err, operator.ErrIntegrity), errors.Is(err, operator.ErrLimit):
		s.operatorFailure(w, err)
	default:
		s.operationsError(w, err)
	}
}

func (s *Server) activeAnalysts(ctx context.Context) ([]string, error) {
	accounts, err := s.operatorRegistry().List(ctx, time.Now())
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for _, account := range accounts {
		if account.Role == operator.Analyst && account.Status == "active" && (!s.Config.RequireOperatorOIDC || account.Login == operator.OIDC) {
			ids = append(ids, account.ID)
		}
	}
	return ids, nil
}

func (s *Server) caseQueue(w http.ResponseWriter, r *http.Request) {
	s.flow.reading.Add(1)
	defer s.flow.reading.Add(-1)
	w.Header().Set("Cache-Control", "no-store")
	filter, err := queueQuery(r, false)
	if err != nil {
		s.assignmentError(w, err)
		return
	}
	filter.Site = s.Config.EnterpriseSite
	page, err := s.Store.CaseQueue(r.Context(), filter)
	if err != nil {
		s.assignmentError(w, err)
		return
	}
	analysts, err := s.activeAnalysts(r.Context())
	if err != nil {
		s.operatorFailure(w, err)
		return
	}
	api.JSON(w, 200, struct {
		store.CaseQueuePage
		Analysts []string `json:"analysts"`
	}{page, analysts})
}

func (s *Server) assignmentHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	filter, err := queueQuery(r, true)
	if err != nil {
		s.assignmentError(w, err)
		return
	}
	page, err := s.Store.AssignmentHistory(r.Context(), r.PathValue("id"), filter.Offset, filter.Limit)
	if err != nil {
		s.assignmentError(w, err)
		return
	}
	api.JSON(w, 200, page)
}

var errUnavailableAssignee = errors.New("active analyst required")

func (s *Server) changeAssignment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		api.Error(w, 422, "validation_failed")
		return
	}
	var input store.AssignmentInput
	if !api.DecodeJSON(w, r, &input, 2048) {
		return
	}
	receipt, err := s.Store.ChangeAssignment(r.Context(), r.PathValue("id"), input, func(ctx context.Context, target string) error {
		if session, ok := ctx.Value(operatorSessionKey{}).(operator.Session); ok {
			now := time.Now()
			role := session.Account.Role
			if (role != operator.Analyst && role != operator.Administrator) || !now.Before(session.End) || !now.Before(session.Seen.Add(operator.IdleLifetime)) {
				return operator.ErrInvalid
			}
			if err := s.operatorRegistry().Current(ctx, session.Account, now); err != nil {
				return err
			}
		}
		if target != "" {
			active, err := s.activeAnalysts(ctx)
			if err != nil {
				return err
			}
			if !slices.Contains(active, target) {
				return errUnavailableAssignee
			}
		}
		return nil
	})
	if err != nil {
		s.assignmentError(w, err)
		return
	}
	api.JSON(w, 200, receipt)
}
