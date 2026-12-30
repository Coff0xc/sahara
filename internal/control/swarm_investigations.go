package control

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

// An administrator can inspect an earlier decision but can never use that
// decision to redeem an expired exchange or read the underlying evidence.
func (s *Server) swarmInvestigations(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	deny := func() { api.Error(w, http.StatusForbidden, "investigation_scope_denied") }
	invalid := func() { api.Error(w, http.StatusUnprocessableEntity, "invalid_investigation_query") }
	if s.Config.EnterprisePolicyFile != "" {
		deny()
		return
	}
	if s.Config.EnterpriseSite != "" {
		b, err := enterprise.ParseBinding(s.Config.EnterpriseSite)
		if err != nil {
			deny()
			return
		}
		if err := s.Store.RequireEnterpriseHome(ctx, b, false); err != nil {
			if errors.Is(err, enterprise.ErrScope) {
				deny()
			} else {
				s.storageError(w, err)
			}
			return
		}
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(r.URL.RawQuery) > 512 {
		invalid()
		return
	}
	for key, values := range q {
		switch key {
		case "view", "origin", "generation", "watermark", "effective_at", "before", "limit":
		default:
			invalid()
			return
		}
		if len(values) != 1 || values[0] == "" {
			invalid()
			return
		}
	}
	positive := func(key string) (int64, bool) {
		if !q.Has(key) {
			return 0, true
		}
		v, err := strconv.ParseInt(q.Get(key), 10, 64)
		return v, err == nil && v > 0 && strconv.FormatInt(v, 10) == q.Get(key)
	}
	var rows []store.WorkflowInvestigationRevision
	var next int64
	if q.Has("origin") {
		id, errID := uuid.Parse(q.Get("origin"))
		watermark, valid := positive("watermark")
		gen, ok := positive("generation")
		if errID != nil || id == uuid.Nil || id.String() != q.Get("origin") || !valid || !ok || gen == 0 || gen > 1<<31-1 || q.Has("before") || q.Has("limit") {
			invalid()
			return
		}
		if q.Has("effective_at") {
			at, parseErr := strconv.ParseFloat(q.Get("effective_at"), 64)
			if parseErr != nil {
				invalid()
				return
			}
			point, err := s.Store.WorkflowInvestigationAt(ctx, id.String(), int(gen), watermark, at)
			switch {
			case errors.Is(err, store.ErrWorkflowInvestigationPoint):
				invalid()
			case errors.Is(err, store.ErrWorkflowInvestigationAuthority):
				api.Error(w, http.StatusConflict, "investigation_authority_conflict")
			case err != nil:
				s.storageError(w, err)
			default:
				api.JSON(w, http.StatusOK, map[string]any{"as_of": point})
			}
			return
		}
		rows, err = s.Store.WorkflowInvestigation(ctx, id.String(), int(gen), watermark)
		if errors.Is(err, sql.ErrNoRows) || err == nil && len(rows) == 0 {
			api.Error(w, 404, "investigation_missing")
			return
		}
	} else {
		limit, errLimit := queryInt(q.Get("limit"), 30, 1, 100)
		before, ok := positive("before")
		if errLimit != nil || !ok || q.Has("watermark") || q.Has("generation") || q.Has("effective_at") {
			invalid()
			return
		}
		rows, err = s.Store.WorkflowInvestigationPage(ctx, before, limit+1)
		if len(rows) > limit {
			rows = rows[:limit]
			next = rows[limit-1].Watermark
		}
	}
	if err != nil {
		if errors.Is(err, store.ErrWorkflowInvestigationAuthority) {
			api.Error(w, http.StatusConflict, "investigation_authority_conflict")
			return
		}
		s.storageError(w, err)
		return
	}
	if rows == nil {
		rows = []store.WorkflowInvestigationRevision{}
	}
	api.JSON(w, 200, map[string]any{"items": rows, "next_before": next})
}
