package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/operator"
)

type managedOperatorResponse struct {
	operator.ManagedOutcome
	AuditStatus string `json:"control_audit_status"`
}

func (s *Server) recordManagedOperator(ctx context.Context, action string, detail map[string]any) error {
	return s.Store.Write(ctx, func(tx *sql.Tx) error {
		valid, err := s.Store.VerifyAuditTransaction(ctx, tx)
		if err != nil {
			return err
		}
		if !valid {
			return operator.ErrIntegrity
		}
		return s.Store.Audit(ctx, tx, action, detail)
	})
}

func decodeManagedOperator(w http.ResponseWriter, r *http.Request) (operator.ManagedMutation, bool) {
	var fields map[string]json.RawMessage
	if !api.DecodeJSON(w, r, &fields, 1024) {
		return operator.ManagedMutation{}, false
	}
	request := operator.ManagedMutation{ID: r.PathValue("id")}
	read := func(name string, target any) bool {
		raw, ok := fields[name]
		return ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) && json.Unmarshal(raw, target) == nil
	}
	valid := read("action", &request.Action) && read("request_id", &request.RequestID) && read("expected_revision", &request.ExpectedRevision)
	if request.Action == "role" {
		valid = valid && len(fields) == 4 && read("role", &request.Role)
	} else {
		valid = valid && len(fields) == 3
	}
	if !valid || !request.Valid() {
		api.Error(w, 422, "validation_failed")
		return operator.ManagedMutation{}, false
	}
	return request, true
}

func (s *Server) managedOperatorChange(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		api.Error(w, 400, "unexpected_query")
		return
	}
	manager, ok := r.Context().Value(operatorSessionKey{}).(operator.Session)
	if !ok || manager.Account.Role != operator.Administrator || manager.Account.Login != operator.OIDC || s.Config.EnterprisePolicyFile != "" {
		api.Error(w, 403, "named_administrator_required")
		return
	}
	request, ok := decodeManagedOperator(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	detail := map[string]any{"request_id": request.RequestID, "operator_id": request.ID, "action": request.Action, "expected_revision": request.ExpectedRevision}
	if request.Role != "" {
		detail["requested_role"] = request.Role
	}
	// Intent must enter the verified control audit before a registry change
	// is attempted. It is explicitly an intent, not a claim of completion.
	if err := s.recordManagedOperator(ctx, "operator_management_requested", detail); err != nil {
		s.storageError(w, err)
		return
	}
	// A revoked login must not pass an earlier middleware admission simply
	// because the intent waited for the control writer. The independent
	// registry transaction also rechecks the administrator's current grant.
	key, ok := api.BearerToken(r)
	if !ok {
		s.operatorFailure(w, operator.ErrInvalid)
		return
	}
	current, err := s.operatorSessions.Verify(ctx, s.operatorRegistry(), key, time.Now())
	if err != nil {
		s.operatorFailure(w, err)
		return
	}
	if current.Account != manager.Account || current.Reference != manager.Reference {
		s.operatorFailure(w, operator.ErrInvalid)
		return
	}
	result, err := s.operatorRegistry().ApplyManaged(ctx, current, request, time.Now().UTC())
	// Audit the observed registry outcome, even if the browser closed. The
	// independently signed registry change is the authoritative commit and
	// remains available if the separate control writer is unavailable.
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err != nil {
		code, status, auditAction := "operator_registry_unavailable", http.StatusServiceUnavailable, "operator_management_unconfirmed"
		switch {
		case errors.Is(err, operator.ErrManagementDenied):
			code, status = "operator_management_denied", http.StatusForbidden
			auditAction = "operator_management_refused"
		case errors.Is(err, operator.ErrConflict):
			code, status = "operator_management_conflict", http.StatusConflict
			auditAction = "operator_management_refused"
		case errors.Is(err, operator.ErrLimit):
			code = "operator_capacity"
			auditAction = "operator_management_refused"
		}
		detail["reason"] = code
		if auditErr := s.recordManagedOperator(finish, auditAction, detail); auditErr != nil {
			s.storageError(w, auditErr)
			return
		}
		api.Error(w, status, code)
		return
	}
	detail["committed_revision"] = result.Change.Revision
	detail["committed_at"] = result.Change.Changed
	detail["replayed"] = result.Replayed
	detail["original_manager_reference"] = result.Change.Management.ManagerReference
	action := "operator_management_committed"
	if result.Replayed {
		action = "operator_management_confirmed"
	}
	response := managedOperatorResponse{ManagedOutcome: result, AuditStatus: "recorded"}
	status := http.StatusOK
	if err := s.recordManagedOperator(finish, action, detail); err != nil {
		// An exact retry remains available using the same operation ID and
		// unchanged authorized administrator grant. Never represent a changed
		// account as rolled back merely because another database's audit failed.
		response.AuditStatus = "registry_committed_control_pending"
		status = http.StatusAccepted
	}
	api.JSON(w, status, response)
}
