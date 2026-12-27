package control

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/operator"
)

// Self-service and administrator routes are authorized independently.
// Neither route accepts a target account in the body or the query string.
func (s *Server) operatorSessionScope(w http.ResponseWriter, r *http.Request) (operator.Account, string, []operator.Session, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		api.Error(w, 400, "unexpected_query")
		return operator.Account{}, "", nil, false
	}
	current, named := r.Context().Value(operatorSessionKey{}).(operator.Session)
	target := current.Account
	if id := r.PathValue("id"); id != "" {
		var err error
		target, err = s.operatorRegistry().Active(r.Context(), id, time.Now())
		if err != nil {
			if errors.Is(err, operator.ErrInvalid) {
				api.Error(w, 404, "active_operator_not_found")
			} else {
				s.operatorFailure(w, err)
			}
			return operator.Account{}, "", nil, false
		}
	} else if !named {
		api.Error(w, 403, "named_operator_required")
		return operator.Account{}, "", nil, false
	}
	items := s.operatorSessions.Active(target, time.Now())
	if named && target.ID == current.Account.ID {
		for _, item := range items {
			if item.Reference == current.Reference {
				return target, current.Reference, items, true
			}
		}
		s.operatorFailure(w, operator.ErrInvalid)
		return operator.Account{}, "", nil, false
	}
	return target, "", items, true
}

func (s *Server) operatorSessionList(w http.ResponseWriter, r *http.Request) {
	account, own, items, ok := s.operatorSessionScope(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		return s.Store.Audit(ctx, tx, "operator_sessions_read", map[string]any{
			"operator_id": account.ID, "revision": account.Revision, "count": len(items),
		})
	}); err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, map[string]any{
		"items": items, "current": own, "revision": account.Revision,
		"idle_seconds": int(operator.IdleLifetime.Seconds()),
	})
}

func (s *Server) operatorSessionRevoke(w http.ResponseWriter, r *http.Request) {
	account, own, items, ok := s.operatorSessionScope(w, r)
	if !ok {
		return
	}
	var req struct {
		Revision   int      `json:"revision"`
		References []string `json:"references"`
	}
	if !api.DecodeJSON(w, r, &req, 1024) {
		return
	}
	if req.Revision != account.Revision || len(req.References) == 0 || len(req.References) > len(items) {
		api.Error(w, 409, "operator_sessions_changed")
		return
	}
	available := make(map[string]bool, len(items))
	for _, item := range items {
		available[item.Reference] = item.Reference != own
	}
	for _, ref := range req.References {
		if !available[ref] {
			api.Error(w, 409, "operator_sessions_changed")
			return
		}
		delete(available, ref)
	}
	// Record exactly the approved scope first. A concurrent logout can reduce
	// the actual count. Neither this action nor its audit can cover a new login.
	ctx := r.Context()
	if err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		return s.Store.Audit(ctx, tx, "operator_termination_requested", map[string]any{
			"operator_id": account.ID, "revision": account.Revision, "references": req.References,
		})
	}); err != nil {
		s.storageError(w, err)
		return
	}
	count := s.operatorSessions.EndReferences(account, req.References, own)
	api.JSON(w, 200, map[string]int{"ended": count, "requested": len(req.References)})
}
