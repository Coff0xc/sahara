package control

import (
	"errors"
	"net/http"
	"strings"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privacy"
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
	// Retain historical chains with their original keys. Warn even when
	// the selected binding has no other events with which to compare.
	for _, binding := range chain.Bindings {
		if binding.CredentialID == chain.CredentialID && binding.CorrelationKey == chain.Correlation &&
			binding.Scheme == model.KeySchemeDerived &&
			binding.CorrelationKey != privacy.CredentialRef(value.Registry.SharedCorrelationKey(), binding.CredentialID) {
			chain.Gaps = append(chain.Gaps, "correlation_key_not_current")
			chain.Complete = false
			chain.Warning = strings.Join(chain.Gaps, ", ")
			break
		}
	}
	api.JSON(writer, http.StatusOK, chain)
}

// Observe key consistency for committed registered events without rejecting or
// rewriting queued observations produced before a deliberate key migration.
// Metrics never identify individual nodes, credentials or correlation values.
func (value *Server) recordCorrelationBindings(observation model.Observation) {
	current := value.Registry.SharedCorrelationKey()
	check := func(id, key, scheme string) {
		if id == "" || key == "" {
			return
		}
		switch scheme {
		case model.KeySchemeFallback:
			value.correlationFallback.Add(1)
		case model.KeySchemeDerived:
			if key == privacy.CredentialRef(current, id) {
				value.correlationVerified.Add(1)
			} else {
				value.correlationMismatch.Add(1)
			}
		}
	}
	check(observation.CredentialID, observation.CorrelationKey, observation.KeyScheme)
	for _, disclosure := range observation.Disclosures {
		if disclosure.CredentialID != observation.CredentialID {
			check(disclosure.CredentialID, disclosure.CorrelationKey, disclosure.KeyScheme)
		}
	}
}
