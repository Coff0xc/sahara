package control

import (
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/investigation"
	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/sourcecontext"
)

type sourceContextLookup interface {
	LookupAt(string, float64, time.Time) sourcecontext.Result
	Close()
}

func (value *Server) sourceIdentity(writer http.ResponseWriter, request *http.Request) {
	sessionID, ok := pathUUID(writer, request)
	if !ok {
		return
	}
	if request.URL.RawQuery != "" {
		if request.URL.RawQuery == "context=signals" {
			value.sourceSignals(writer, request, sessionID)
			return
		}
		if request.URL.RawQuery != "context=offline" {
			api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
			return
		}
		value.offlineSourceContext(writer, request, sessionID)
		return
	}
	result, err := value.Investigation.SourceIdentity(request.Context(), sessionID)
	if err != nil {
		value.investigationError(writer, err)
		return
	}
	if value.sourceContext == nil {
		api.JSON(writer, http.StatusOK, result)
		return
	}
	api.JSON(writer, http.StatusOK, struct {
		investigation.SourceIdentityResult
		Enabled    bool `json:"offline_context_enabled"`
		Indicators bool `json:"offline_indicators_enabled,omitempty"`
	}{result, true, value.Config.SourceIndicatorsFile != ""})
}

func (value *Server) offlineSourceContext(writer http.ResponseWriter, request *http.Request, sessionID string) {
	if value.sourceContext == nil {
		api.JSON(writer, http.StatusOK, sourcecontext.Result{Status: "disabled"})
		return
	}
	var input map[string]string
	if !api.DecodeJSON(writer, request, &input, 160) {
		return
	}
	if len(input) != 1 || !validUUID(input["event_id"]) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	result, err := value.Investigation.SingleSourceForContext(request.Context(), sessionID, input["event_id"])
	if err != nil {
		value.investigationError(writer, err)
		return
	}
	if result.Status != "available" || len(result.Items) != 1 {
		api.JSON(writer, http.StatusOK, sourcecontext.Result{Status: result.Status})
		return
	}
	source := result.Items[0]
	if privacy.Digest(value.Config.PrivacyKey, "source-v1:"+source.PeerIP, 32) != source.SourceRef {
		api.Error(writer, http.StatusServiceUnavailable, "evidence_integrity_failed")
		return
	}
	api.JSON(writer, http.StatusOK, value.sourceContext.LookupAt(source.PeerIP, source.ObservedAt, time.Now().UTC()))
}
