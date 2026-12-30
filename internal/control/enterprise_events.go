package control

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/enterprise"
)

// The binding and lineage belong to the installed site, never to URL input.
// As with event search, an audit failure suppresses the response.
func (s *Server) enterpriseEvent(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	b, err := enterprise.ParseBinding(s.Config.EnterpriseSite)
	if err != nil {
		api.Error(w, 404, "enterprise_site_unassigned")
		return
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		api.Error(w, 400, "invalid_event_query")
		return
	}
	ctx := r.Context()
	if err = s.Store.RequireEnterpriseHome(ctx, b, false); err != nil {
		if errors.Is(err, enterprise.ErrScope) {
			api.Error(w, 403, "event_scope_denied")
			return
		}
		s.storageError(w, err)
		return
	}
	s.flow.reading.Add(1)
	defer s.flow.reading.Add(-1)
	item, err := s.enterpriseEventFromAuthority(ctx, b, r.PathValue("event_id"))
	switch {
	case errors.Is(err, enterprise.ErrScope):
		api.Error(w, 403, "event_scope_denied")
	case errors.Is(err, enterprise.ErrEvent):
		api.Error(w, 422, "invalid_enterprise_event")
	case errors.Is(err, sql.ErrNoRows):
		api.Error(w, 404, "event_not_found")
	case err != nil:
		s.storageError(w, err)
	default:
		if err = s.Store.Write(ctx, func(tx *sql.Tx) error {
			return s.Store.Audit(ctx, tx, "enterprise_event_read", map[string]any{"version": item.Version, "count": 1})
		}); err != nil {
			s.storageError(w, err)
			return
		}
		api.JSON(w, 200, item)
	}
}
