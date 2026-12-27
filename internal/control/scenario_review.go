package control

import (
	"net/http"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/scenario"
)

func (s *Server) scenarioReviewStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	identity, registered := identityFrom(r.Context())
	if !registered {
		api.Error(w, 403, "registered_node_required")
		return
	}
	var q scenario.ReviewQuery
	if !api.DecodeJSON(w, r, &q, 1024) {
		return
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery || !validUUID(q.EventID) || !scenario.ValidID(q.ScenarioID) ||
		q.Revision < 1 || q.Revision > 1_000_000 || q.PolicyVersion < 1 || !scenario.ValidTokenHash(q.Bundle) || !scenario.ValidTokenHash(q.Workflow) {
		api.Error(w, 422, "validation_failed")
		return
	}
	status, err := s.Store.ReviewStatus(r.Context(), identity.ID, q)
	if err != nil {
		s.storageError(w, err)
		return
	}
	// Every unavailable state has the same response. No topology or deployment
	// metadata is returned, including on stale/revoked/missing assignments.
	api.JSON(w, 200, map[string]any{"review": status})
}
