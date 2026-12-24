package control

import (
	"errors"
	"net/http"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/store"
)

// credentialChain answers: given one login event, which planted lure was used,
// where was it planted, and where was the same token used again.
func (value *Server) credentialChain(writer http.ResponseWriter, request *http.Request) {
	eventID := request.PathValue("event_id")
	if !validUUID(eventID) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	chain, err := value.Store.TraceCredential(request.Context(), eventID, request.URL.Query().Get("credential_id"))
	if errors.Is(err, store.ErrBindingMissing) {
		api.Error(writer, http.StatusNotFound, "credential_binding_not_found")
		return
	}
	if errors.Is(err, store.ErrTraceMissing) {
		api.Error(writer, http.StatusNotFound, "event_not_found")
		return
	}
	if err != nil {
		value.storageError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, chain)
}
