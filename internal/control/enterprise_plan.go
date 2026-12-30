package control

import (
	"errors"
	"net/http"
	"runtime"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/storage"
)

// The preview digest covers PlanPreview exactly as before. Runtime evidence
// is separate response metadata, never part of the approved plan material.
type enterprisePlanPreviewResponse struct {
	enterprise.PlanPreview
	VerificationAvailable bool   `json:"verification_available"`
	VerificationReason    string `json:"verification_reason"`
}

// A preview is based on the site's confirmed snapshot, never a directory or
// machine resource readings submitted by a client. There is no publish path.
func (s *Server) enterprisePlanPreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if _, err := enterprise.ParseBinding(s.Config.EnterpriseSite); err != nil {
		api.Error(w, 404, "enterprise_site_unassigned")
		return
	}
	if r.URL.RawQuery != "" {
		api.Error(w, 400, "invalid_plan_query")
		return
	}
	var req enterprise.PlanRequest
	if !api.DecodeJSON(w, r, &req, 1<<20) {
		return
	}
	if _, p, ok := s.compileEnterprisePlan(w, r, req); ok {
		api.JSON(w, 200, enterprisePlanPreviewResponse{PlanPreview: p, VerificationReason: "planning_constraints_only"})
	}
}

// false means an HTTP error has already been sent. Successful compilation
// may still describe gaps. Only a ValidFor result can be reviewed for release.
func (s *Server) compileEnterprisePlan(w http.ResponseWriter, r *http.Request, req enterprise.PlanRequest) (enterprise.Directory, enterprise.PlanPreview, bool) {
	b, err := enterprise.ParseBinding(s.Config.EnterpriseSite)
	if err != nil {
		api.Error(w, 404, "enterprise_site_unassigned")
		return enterprise.Directory{}, enterprise.PlanPreview{}, false
	}
	zones, err := enterprise.Zones(s.Config.EnterpriseZones)
	if err != nil || b != req.Binding {
		api.Error(w, 403, "plan_scope_denied")
		return enterprise.Directory{}, enterprise.PlanPreview{}, false
	}
	for _, x := range req.Profile.Positions {
		if !slices.Contains(zones, x.Zone) {
			api.Error(w, 403, "plan_scope_denied")
			return enterprise.Directory{}, enterprise.PlanPreview{}, false
		}
	}
	for _, x := range req.Targets {
		if !slices.Contains(zones, x.Zone) {
			api.Error(w, 403, "plan_scope_denied")
			return enterprise.Directory{}, enterprise.PlanPreview{}, false
		}
	}
	view, err := s.Store.Inventory(r.Context(), b, nil, false)
	switch {
	case errors.Is(err, enterprise.ErrScope):
		api.Error(w, 403, "plan_scope_denied")
		return enterprise.Directory{}, enterprise.PlanPreview{}, false
	case errors.Is(err, enterprise.ErrRevision):
		api.Error(w, 409, "plan_conflict")
		return enterprise.Directory{}, enterprise.PlanPreview{}, false
	case err != nil:
		s.storageError(w, err)
		return enterprise.Directory{}, enterprise.PlanPreview{}, false
	case view.Changed || view.Revision < 1:
		api.Error(w, 409, "plan_inventory_unconfirmed")
		return enterprise.Directory{}, enterprise.PlanPreview{}, false
	}
	for i, n := range view.Nodes {
		if n.Zone != "" && !slices.Contains(zones, n.Zone) {
			api.Error(w, 403, "plan_scope_denied")
			return enterprise.Directory{}, enterprise.PlanPreview{}, false
		}
		view.Nodes[i].Label = ""
	}
	available, err := storage.Available(s.Config.StateDir)
	if err != nil {
		available = 0
	}
	now := time.Now().UTC()
	limits := make(map[string]int, len(view.Nodes))
	s.swarm.mu.RLock()
	for _, n := range view.Nodes {
		limits[n.Node] = s.swarm.serviceLimit(n.Node, n.Generation, now)
	}
	s.swarm.mu.RUnlock()
	preview, err := enterprise.CompilePlan(req, view.Directory, enterprise.LocalResources{
		ServiceLimits: limits,
		CPUs:          runtime.NumCPU(), FreeMiB: available >> 20, DiskFloorMiB: int64(s.Config.MinimumDiskMB),
	}, now)
	switch {
	case errors.Is(err, enterprise.ErrRevision):
		api.Error(w, 409, "plan_conflict")
	case err != nil:
		api.Error(w, 422, "invalid_plan")
	default:
		return view.Directory, preview, true
	}
	return enterprise.Directory{}, enterprise.PlanPreview{}, false
}
