package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
)

const nodeLabelReadRoute = "GET /api/v1/nodes/{node_id}/label"
const nodeLabelWriteRoute = "POST /api/v1/nodes/{node_id}/label"

func (s *Server) nodeLabel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		api.Error(w, 400, "unexpected_query")
		return
	}
	manager, ok := r.Context().Value(operatorSessionKey{}).(operator.Session)
	if !ok || manager.Account.Role != operator.Administrator || manager.Account.Login != operator.OIDC {
		api.Error(w, 403, "named_administrator_required")
		return
	}
	id := r.PathValue("node_id")
	if !validNodeID(id) {
		api.Error(w, 422, "validation_failed")
		return
	}
	var home *enterprise.Binding
	if s.Config.EnterpriseSite != "" {
		b, err := enterprise.ParseBinding(s.Config.EnterpriseSite)
		if err != nil {
			s.rejectSiteGrant(w, r)
			return
		}
		home = &b
	}
	ctx := r.Context()
	if r.Method == http.MethodGet {
		out, err := s.Store.NodeLabel(ctx, home, id)
		if errors.Is(err, enterprise.ErrScope) {
			s.rejectSiteGrant(w, r)
			return
		}
		if err != nil {
			s.operationsError(w, err)
			return
		}
		api.JSON(w, 200, out)
		return
	}
	// Exact fields keep version zero, the legacy label and an absent
	// revision distinguishable, and reject implicit unversioned edits.
	var fields map[string]json.RawMessage
	if !api.DecodeJSON(w, r, &fields, 1024) {
		return
	}
	var request store.NodeLabelMutation
	read := func(key string, target any) bool {
		raw, ok := fields[key]
		return ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) && json.Unmarshal(raw, target) == nil
	}
	if len(fields) != 5 || !read("request_id", &request.RequestID) || !read("expected_generation", &request.ExpectedGeneration) || !read("expected_label_revision", &request.ExpectedRevision) || !read("expected_label", &request.ExpectedLabel) || !read("label", &request.Label) || !request.Valid() {
		api.Error(w, 422, "validation_failed")
		return
	}
	token, ok := api.BearerToken(r)
	if !ok {
		s.operatorFailure(w, operator.ErrInvalid)
		return
	}
	var out store.NodeLabelOutcome
	var admissionErr error
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		// The original route admission may have waited behind a writer.
		// Revalidate the named session and installed policy at the write boundary.
		current, err := s.operatorSessions.Verify(ctx, s.operatorRegistry(), token, time.Now())
		if err != nil {
			admissionErr = err
			return err
		}
		if current.Account != manager.Account || current.Reference != manager.Reference {
			admissionErr = operator.ErrInvalid
			return admissionErr
		}
		digest := ""
		if s.Config.EnterprisePolicyFile != "" {
			if home == nil {
				admissionErr = enterprise.ErrScope
				return admissionErr
			}
			policy, err := enterprise.LoadSitePolicy(s.Config.EnterprisePolicyFile)
			if err != nil {
				admissionErr = enterprise.ErrScope
				return admissionErr
			}
			digest, err = policy.Authorize(*home, current.Account, scopedPermission(r.Pattern), time.Now())
			if err != nil {
				admissionErr = enterprise.ErrScope
				return admissionErr
			}
		}
		out, err = s.Store.RenameNodeLabelTx(ctx, tx, home, id, request, current.Account.Revision, digest)
		return err
	})
	if errors.Is(admissionErr, enterprise.ErrScope) || errors.Is(err, enterprise.ErrScope) {
		s.rejectSiteGrant(w, r)
		return
	}
	if admissionErr != nil {
		s.operatorFailure(w, admissionErr)
		return
	}
	if err != nil {
		s.operationsError(w, err)
		return
	}
	api.JSON(w, 200, out)
}
