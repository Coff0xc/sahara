package control

import (
	"net/http"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/store"
)

// Previews never change the plan or register an observation. GET checks the
// intended full plan during a trial, including nodes outside the first batch.
func (s *Server) swarmPreflight(w http.ResponseWriter, r *http.Request, request *swarmChange) {
	w.Header().Set("Cache-Control", "no-store")
	if request != nil && (request.Expected < 0 || !validCards(request.Cards) || request.Node != "" || request.Confirm) {
		api.Error(w, 422, "invalid_swarm")
		return
	}
	m := &s.swarm
	m.mu.RLock()
	plan := m.current
	if m.trial != nil {
		plan.Cards = m.trial.Desired
	}
	m.mu.RUnlock()
	if request != nil {
		if request.Expected != plan.Revision {
			api.Error(w, 409, "swarm_conflict")
			return
		}
		plan.Cards = request.Cards
	}
	checks, err := s.Store.PreflightRelease(r.Context(), plan.Cards, s.Config.EnterpriseSite)
	if err != nil {
		s.storageError(w, err)
		return
	}
	m.mu.RLock()
	changed := m.current.Revision != plan.Revision
	fits := m.fits(plan.Cards, s.Config.MaxNodes, time.Now())
	m.mu.RUnlock()
	if changed {
		api.Error(w, 409, "swarm_conflict")
		return
	}
	ok := fits && !slices.ContainsFunc(checks, func(check store.ReleaseBindingCheck) bool { return check.Reason != "ok" })
	api.JSON(w, 200, map[string]any{"revision": plan.Revision, "ok": ok, "capacity_ok": fits, "checks": checks})
}
