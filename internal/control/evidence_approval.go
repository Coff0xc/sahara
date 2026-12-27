package control

import (
	"errors"
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
)

func (s *Server) evidenceApprovalRoutes(mux *http.ServeMux) {
	// These grants belong to a named, short-lived session. An administrator
	// credential cannot create or approve one on someone else's behalf.
	mux.Handle("GET /api/v1/evidence-requests", s.namedOperator(http.HandlerFunc(s.evidenceRequests)))
	mux.Handle("POST /api/v1/evidence-requests", s.namedOperator(http.HandlerFunc(s.requestEvidence)))
	mux.Handle("GET /api/v1/approvals/evidence", s.namedOperator(http.HandlerFunc(s.evidenceRequests)))
	mux.Handle("POST /api/v1/approvals/evidence/{id}/{action}", s.namedOperator(http.HandlerFunc(s.decideEvidence)))
}
func (s *Server) evidenceRequests(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.EvidenceRequests(r.Context(), time.Now())
	if err != nil {
		s.operationsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	api.JSON(w, 200, map[string]any{"items": items})
}
func (s *Server) requestEvidence(w http.ResponseWriter, r *http.Request) {
	var input store.AccessInput
	if !api.DecodeJSON(w, r, &input, 1024) {
		return
	}
	if !input.Valid() {
		api.Error(w, 422, "validation_failed")
		return
	}
	item, err := s.Store.RequestEvidenceAccess(r.Context(), input, time.Now())
	if err != nil {
		s.operationsError(w, err)
		return
	}
	api.JSON(w, 200, item)
}
func (s *Server) decideEvidence(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Expected int `json:"expected_version"`
	}
	if !api.DecodeJSON(w, r, &body, 1024) {
		return
	}
	id, action := r.PathValue("id"), r.PathValue("action")
	if !casework.ValidID(id) || body.Expected < 1 || (action != "approve" && action != "reject" && action != "revoke") {
		api.Error(w, 422, "validation_failed")
		return
	}
	result, err := s.Store.DecideEvidence(r.Context(), id, action, body.Expected, time.Now())
	if err != nil {
		s.operationsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	api.JSON(w, 200, result)
}

func scopeForEvidence(r *http.Request) (string, string) {
	switch r.Pattern {
	case "POST /api/v1/sessions/{session_id}/source-identity":
		return "source", r.PathValue("session_id")
	case "POST /api/v1/sessions/{session_id}/evidence":
		return "session", r.PathValue("session_id")
	case "POST /api/v1/ssh-connections/{connection_id}/evidence":
		return "ssh", r.PathValue("connection_id")
	case "POST /api/v1/agent-events/{event_id}/evidence":
		return "agent", r.PathValue("event_id")
	case "POST /api/v1/ai-decoy/events/{event_id}/evidence":
		return "ai", r.PathValue("event_id")
	}
	return "", ""
}

func (s *Server) evidenceAllowed(w http.ResponseWriter, r *http.Request, who operator.Session) bool {
	if who.Account.Role != operator.Evidence {
		return true
	}
	resource, object := scopeForEvidence(r)
	if resource == "" {
		return true
	}
	if !casework.ValidID(object) {
		api.Error(w, 422, "validation_failed")
		return false
	}
	err := s.Store.CheckEvidenceAccess(r.Context(), resource, object)
	if errors.Is(err, store.ErrEvidenceApproval) {
		if err := s.operatorAudit(r.Context(), "operator_denied", r.Pattern); err != nil {
			s.storageError(w, err)
			return false
		}
		api.JSON(w, 403, map[string]any{"detail": map[string]string{
			"code": "evidence_approval_required", "resource": resource, "object_id": object,
		}})
		return false
	}
	if err != nil {
		s.storageError(w, err)
		return false
	}
	return true
}
