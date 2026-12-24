package control

import (
	"errors"
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func (value *Server) workflowHandoff(writer http.ResponseWriter, request *http.Request) {
	origin := request.PathValue("event_id")
	id, err := uuid.Parse(origin)
	if err != nil || id == uuid.Nil || id.String() != origin {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	revoke := request.Method == http.MethodPost
	state, err := value.Store.ChangeHandoff(request.Context(), origin, time.Now, revoke)
	switch {
	case errors.Is(err, store.ErrHandoffNotFound):
		api.Error(writer, http.StatusNotFound, "handoff_not_found")
	case err != nil:
		value.storageError(writer, err)
	default:
		writer.Header().Set("Cache-Control", "no-store")
		status := http.StatusOK
		if revoke && state.Status != "revoked" {
			status = http.StatusConflict
		}
		api.JSON(writer, status, state)
	}
}
