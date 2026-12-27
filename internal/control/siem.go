package control

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func (value *Server) exportSIEM(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit, err := queryInt(query.Get("limit"), 200, 1, 500)
	stream := query.Get("stream_id")
	rawAfter := query.Get("after")
	var after int64
	if err == nil && rawAfter != "" {
		after, err = strconv.ParseInt(rawAfter, 10, 64)
	}
	if err != nil || after < 0 || (after > 0 && stream == "") || (stream != "" && uuid.Validate(stream) != nil) {
		api.Error(w, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	page, err := value.Store.SIEMPage(r.Context(), stream, after, limit)
	if errors.Is(err, store.ErrSIEMCursor) {
		api.Error(w, http.StatusConflict, "siem_cursor_mismatch")
		return
	}
	if err != nil {
		value.storageError(w, err)
		return
	}
	if len(page.Events) > 0 || page.Missing > 0 {
		if err := value.Store.Write(r.Context(), func(tx *sql.Tx) error {
			detail := map[string]any{
				"after": after, "through": page.NextCursor, "count": len(page.Events), "unavailable": page.Missing,
			}
			if id, ok := r.Context().Value(integrationAccountKey{}).(string); ok {
				detail["service_account"] = id
			}
			return value.Store.Audit(r.Context(), tx, "siem_events_exported", detail)
		}); err != nil {
			value.storageError(w, err)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	api.JSON(w, http.StatusOK, page)
}
