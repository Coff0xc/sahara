package control

import (
	"errors"
	"net/http"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/store"
)

func (value *Server) caseAdvisoryReviewRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/cases/{id}/advisories/{sample}/history", value.admin(http.HandlerFunc(value.caseAdvisoryHistory)))
	mux.Handle("POST /api/v1/cases/{id}/advisories/{sample}/reviews", value.admin(http.HandlerFunc(value.reviewCaseAdvisory)))
}

func (value *Server) caseAdvisoryHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, sample := r.PathValue("id"), r.PathValue("sample")
	if !casework.ValidID(id) || !casework.ValidSampleID(sample) {
		api.Error(w, 422, "validation_failed")
		return
	}
	history, err := value.Store.CaseAdvisoryHistory(r.Context(), id, sample)
	if errors.Is(err, store.ErrAdvisoryHistoryIntegrity) {
		api.Error(w, 409, "advisory_history_unverified")
		return
	}
	if err != nil {
		value.operationsError(w, err)
		return
	}
	api.JSON(w, 200, history)
}

func (value *Server) reviewCaseAdvisory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input casework.AdvisoryReviewInput
	if !api.DecodeJSON(w, r, &input, api.MaxDocumentBody) {
		return
	}
	id, sample := r.PathValue("id"), r.PathValue("sample")
	if !casework.ValidID(id) || !casework.ValidSampleID(sample) || !input.Valid() {
		api.Error(w, 422, "validation_failed")
		return
	}
	review, err := value.Store.ReviewCaseAdvisory(r.Context(), id, sample, input)
	if errors.Is(err, store.ErrAdvisoryHistoryIntegrity) {
		api.Error(w, 409, "advisory_history_unverified")
		return
	}
	if errors.Is(err, casework.ErrAdvisoryInput) {
		api.Error(w, 422, "validation_failed")
		return
	}
	if err != nil {
		value.operationsError(w, err)
		return
	}
	api.JSON(w, 200, review)
}
