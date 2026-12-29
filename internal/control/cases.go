package control

import (
	"errors"
	"net/http"
	"slices"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
)

func (value *Server) caseRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/cases", value.admin(http.HandlerFunc(value.listCases)))
	mux.Handle("POST /api/v1/cases", value.admin(http.HandlerFunc(value.openCase)))
	mux.Handle("GET /api/v1/cases/{id}", value.admin(http.HandlerFunc(value.getCase)))
	mux.Handle("GET /api/v1/cases/{id}/coverage", value.admin(http.HandlerFunc(value.getCase)))
	mux.Handle("GET /api/v1/cases/{id}/sources", value.admin(http.HandlerFunc(value.caseSources)))
	mux.Handle("POST /api/v1/cases/{id}/sources", value.namedOperator(http.HandlerFunc(value.caseSources)))
	mux.Handle("POST /api/v1/cases/{id}/reviews", value.admin(http.HandlerFunc(value.reviewCase)))
	mux.Handle("POST /api/v1/cases/{id}/export", value.admin(http.HandlerFunc(value.exportCase)))
	mux.Handle("POST /api/v1/case-shadow", value.admin(http.HandlerFunc(value.shadowCases)))
	mux.Handle("GET /api/v1/cases/{id}/advisories", value.admin(http.HandlerFunc(value.listCaseAdvisories)))
	mux.Handle("POST /api/v1/cases/{id}/advisories", value.admin(http.HandlerFunc(value.observeCaseAdvisory)))
	value.caseAdvisoryReviewRoutes(mux)
	mux.Handle("POST /api/v1/case-advisories", value.admin(http.HandlerFunc(value.matchCaseAdvisories)))
}

func (value *Server) listCases(w http.ResponseWriter, r *http.Request) {
	anchor := r.URL.Query().Get("event_id")
	if anchor != "" && !casework.ValidID(anchor) {
		api.Error(w, 422, "validation_failed")
		return
	}
	items, err := value.Store.Cases(r.Context(), anchor)
	if err != nil {
		value.operationsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	api.JSON(w, 200, map[string]any{"items": items})
}

func (value *Server) openCase(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Event string `json:"event_id"`
	}
	if !api.DecodeJSON(w, r, &input, api.MaxDocumentBody) {
		return
	}
	if !casework.ValidID(input.Event) {
		api.Error(w, 422, "validation_failed")
		return
	}
	record, err := value.Store.OpenCase(r.Context(), input.Event)
	if err != nil {
		value.operationsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	api.JSON(w, 200, record)
}

func (value *Server) getCase(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !casework.ValidID(id) {
		api.Error(w, 422, "validation_failed")
		return
	}
	snapshot, err := value.Store.ReadCase(r.Context(), id)
	if err != nil {
		value.operationsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Pattern == "GET /api/v1/cases/{id}/coverage" {
		api.JSON(w, 200, casework.Coverage(snapshot))
		return
	}
	if r.URL.Query().Get("findings") == "1" {
		api.JSON(w, 200, struct {
			casework.Snapshot
			Summary []caseSentence `json:"summary"`
		}{snapshot, caseSummary(snapshot)})
		return
	}
	api.JSON(w, 200, snapshot)
}

func (value *Server) reviewCase(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("group") == "1" {
		var change store.GroupReview
		if !api.DecodeJSON(w, r, &change, 2048) {
			return
		}
		id := r.PathValue("id")
		if !change.Valid(id) {
			api.Error(w, 422, "validation_failed")
			return
		}
		preview, err := value.Store.ReviewCaseGroup(r.Context(), id, change)
		if err != nil {
			value.operationsError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		api.JSON(w, 200, preview)
		return
	}
	var input store.CaseReviewInput
	if !api.DecodeJSON(w, r, &input, api.MaxDocumentBody) {
		return
	}
	id := r.PathValue("id")
	if !casework.ValidID(id) || !input.Valid() {
		api.Error(w, 422, "validation_failed")
		return
	}
	// Human review and operational changes share the legacy request
	// type. A named analyst may only associate or withdraw case facts.
	if session, named := r.Context().Value(operatorSessionKey{}).(operator.Session); named &&
		session.Account.Role != operator.Administrator && input.Action != "associate" && input.Action != "withdraw" {
		if err := value.operatorAudit(r.Context(), "operator_denied", r.Pattern); err != nil {
			value.storageError(w, err)
			return
		}
		api.Error(w, http.StatusForbidden, "role_forbidden")
		return
	}
	receipt, err := value.Store.ReviewCase(r.Context(), id, input)
	if err != nil {
		value.operationsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	api.JSON(w, 200, receipt)
}

func (value *Server) exportCase(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !casework.ValidID(id) {
		api.Error(w, 422, "validation_failed")
		return
	}
	if value.caseSigningKey == nil {
		api.Error(w, 503, "case_signing_unavailable")
		return
	}
	bundle, err := value.Store.ExportCase(r.Context(), id, value.caseSigningKey)
	if err != nil {
		value.operationsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="sahara-case-`+id+`.json"`)
	api.JSON(w, 200, bundle)
}

func (value *Server) shadowCases(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Samples []casework.ShadowSample `json:"samples"`
	}
	if !api.DecodeJSON(w, r, &input, api.MaxDocumentBody) {
		return
	}
	if !casework.ValidShadowSamples(input.Samples) {
		api.Error(w, 422, "validation_failed")
		return
	}
	result, err := value.Store.ShadowCases(r.Context(), input.Samples)
	if err != nil {
		value.operationsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	api.JSON(w, 200, result)
}

func (value *Server) matchCaseAdvisories(w http.ResponseWriter, r *http.Request) {
	var input casework.AdvisoryInput
	if !api.DecodeJSON(w, r, &input, api.MaxDocumentBody) {
		return
	}
	result, err := casework.MatchAdvisories(input)
	if errors.Is(err, casework.ErrAdvisoryInput) {
		api.Error(w, 422, "validation_failed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	api.JSON(w, 200, result)
}

func (value *Server) observeCaseAdvisory(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Event     string                 `json:"event_id"`
		Inventory casework.AdvisoryInput `json:"inventory"`
	}
	if !api.DecodeJSON(w, r, &input, api.MaxDocumentBody) {
		return
	}
	id := r.PathValue("id")
	if !casework.ValidID(id) || !casework.ValidID(input.Event) {
		api.Error(w, 422, "validation_failed")
		return
	}
	sample, duplicate, err := value.Store.ObserveCaseAdvisory(r.Context(), id, input.Event, input.Inventory)
	if errors.Is(err, casework.ErrAdvisoryInput) {
		api.Error(w, 422, "validation_failed")
		return
	}
	if err != nil {
		value.operationsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	api.JSON(w, 200, map[string]any{"sample": sample, "duplicate": duplicate})
}

func (value *Server) listCaseAdvisories(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	classification := r.URL.Query().Get("classification")
	if !casework.ValidID(id) || !slices.Contains([]string{"", "unclassified", "insufficient_evidence", "known_advisory_candidate"}, classification) {
		api.Error(w, 422, "validation_failed")
		return
	}
	items, err := value.Store.CaseAdvisories(r.Context(), id, classification)
	if err != nil {
		value.operationsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	api.JSON(w, 200, map[string]any{"items": items})
}
