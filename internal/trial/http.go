package trial

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

const maxTrialRequestBytes = 64 << 10

// NewHandler exposes the narrow adapter protocol. It intentionally has no
// administration routes: create, inspect, seal, export, and abort are operator
// CLI operations against the durable ledger.
func NewHandler(controller *Controller) http.Handler {
	handler := &protocolHandler{
		controller: controller, gate: api.NewGate(64), limiter: delivery.NewRateLimiter(600),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handler.health)
	mux.HandleFunc("POST /v1/enroll", handler.enroll)
	mux.HandleFunc("GET /v1/session", handler.session)
	mux.HandleFunc("POST /v1/events", handler.event)
	return api.SecureHeaders(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/healthz" && !handler.limiter.Allow(api.Peer(request)+":"+request.URL.Path) {
			writer.Header().Set("Retry-After", "60")
			api.Error(writer, http.StatusTooManyRequests, "rate_limited")
			return
		}
		handler.gate.Wrap(mux).ServeHTTP(writer, request)
	}))
}

type protocolHandler struct {
	controller *Controller
	gate       *api.Gate
	limiter    *delivery.RateLimiter
}

func (value *protocolHandler) health(writer http.ResponseWriter, _ *http.Request) {
	api.JSON(writer, http.StatusOK, map[string]string{"status": "ok", "protocol": trialprotocol.Protocol})
}

func (value *protocolHandler) enroll(writer http.ResponseWriter, request *http.Request) {
	token, ok := capabilityToken(writer, request)
	if !ok {
		return
	}
	var input trialprotocol.EnrollRequest
	if !api.DecodeJSON(writer, request, &input, maxTrialRequestBytes) {
		return
	}
	enrollment, err := value.controller.Enroll(request.Context(), token, input)
	if err != nil {
		value.writeError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, enrollment)
}

func (value *protocolHandler) session(writer http.ResponseWriter, request *http.Request) {
	token, ok := capabilityToken(writer, request)
	if !ok {
		return
	}
	session, err := value.controller.Session(request.Context(), token)
	if err != nil {
		value.writeError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, session)
}

func (value *protocolHandler) event(writer http.ResponseWriter, request *http.Request) {
	token, ok := capabilityToken(writer, request)
	if !ok {
		return
	}
	var event Event
	if !api.DecodeJSON(writer, request, &event, maxTrialRequestBytes) {
		return
	}
	if event.ControllerReceipt != nil {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	submission, err := value.controller.RecordEvent(request.Context(), token, event)
	if err != nil {
		value.writeError(writer, err)
		return
	}
	status := http.StatusCreated
	if submission.Duplicate {
		status = http.StatusOK
	}
	api.JSON(writer, status, submission)
}

func capabilityToken(writer http.ResponseWriter, request *http.Request) (string, bool) {
	token, ok := api.BearerToken(request)
	if !ok {
		writer.Header().Set("WWW-Authenticate", "Bearer")
		api.Error(writer, http.StatusUnauthorized, "unauthorized")
		return "", false
	}
	return token, true
}

func (value *protocolHandler) writeError(writer http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrUnauthorized):
		writer.Header().Set("WWW-Authenticate", "Bearer")
		api.Error(writer, http.StatusUnauthorized, "unauthorized")
	case errors.Is(err, ErrInvalid):
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, ErrConflict):
		api.Error(writer, http.StatusConflict, "trial_state_conflict")
	case errors.Is(err, ErrNotFound):
		api.Error(writer, http.StatusNotFound, "not_found")
	case errors.Is(err, ErrCapacity):
		api.Error(writer, http.StatusTooManyRequests, "trial_capacity_reached")
	default:
		slog.Error("trial_storage_failed", "component", "trial", "error_class", "storage")
		api.Error(writer, http.StatusServiceUnavailable, "storage_unavailable")
	}
}
