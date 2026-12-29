package control

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/store"
)

func (s *Server) eventSearchRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/event-search", s.admin(http.HandlerFunc(s.eventSearch)))
}

func (s *Server) eventSearch(w http.ResponseWriter, r *http.Request) {
	s.flow.reading.Add(1)
	defer s.flow.reading.Add(-1)
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		api.Error(w, 422, "validation_failed")
		return
	}
	var query *store.EventSearch
	if !api.DecodeJSON(w, r, &query, 4096) {
		return
	}
	if query == nil {
		api.Error(w, 422, "validation_failed")
		return
	}
	page, err := s.Store.SearchEvents(r.Context(), *query)
	switch {
	case errors.Is(err, store.ErrEventFilter):
		api.Error(w, 422, "validation_failed")
		return
	case errors.Is(err, store.ErrSIEMCursor):
		api.Error(w, 409, "search_cursor_mismatch")
		return
	case err != nil:
		s.storageError(w, err)
		return
	}
	if err = s.Store.Write(r.Context(), func(tx *sql.Tx) error {
		return s.Store.Audit(r.Context(), tx, "events_searched", map[string]any{"filters": query.FilterNames(), "count": len(page.Items)})
	}); err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, page)
}
