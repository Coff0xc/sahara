package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

// The directory enumerates planned catalog service instances and confirmed
// assignments. It does not enumerate eligible enterprise assets or contain
// independent business health receipts for those assets.
type directoryCoverage struct {
	AssignmentScope               string   `json:"assignment_scope"`
	ConfiguredServiceInstances    int      `json:"configured_service_instances"`
	ConfirmedServiceAssignments   int      `json:"confirmed_service_assignments"`
	UnconfirmedServiceAssignments int      `json:"unconfirmed_service_assignments"`
	State                         string   `json:"state"`
	Reason                        string   `json:"reason"`
	EligibleAssets                *int     `json:"eligible_assets"`
	IndependentlyVerifiedAssets   *int     `json:"independently_verified_assets"`
	ConfirmedAssetCoverageRatio   *float64 `json:"confirmed_asset_coverage_ratio"`
}

type directoryInventoryResponse struct {
	enterprise.Inventory
	Coverage *directoryCoverage `json:"coverage,omitempty"`
}

func directoryCoverageFor(graphs *enterprise.Graphs) *directoryCoverage {
	if graphs == nil {
		return nil
	}
	return &directoryCoverage{
		AssignmentScope:               "current_plan_service_instances",
		ConfiguredServiceInstances:    len(graphs.Placements) + graphs.Unassigned,
		ConfirmedServiceAssignments:   len(graphs.Placements),
		UnconfirmedServiceAssignments: graphs.Unassigned,
		State:                         "unknown",
		Reason:                        "eligible_asset_inventory_and_independent_business_verification_unavailable",
	}
}

// This route is site-local. The trusted control binding and the authenticated
// administrator establish the scope. Callers never select a tenant or a DB.
func (s *Server) enterpriseInventory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	b, err := enterprise.ParseBinding(s.Config.EnterpriseSite)
	if err != nil {
		api.Error(w, 404, "enterprise_site_unassigned")
		return
	}
	history := r.Method == http.MethodGet && r.URL.RawQuery == "view=handoff-history"
	if !history && r.URL.RawQuery != "" {
		api.Error(w, 400, "invalid_inventory_query")
		return
	}
	zones, err := enterprise.Zones(s.Config.EnterpriseZones)
	if err != nil {
		api.Error(w, 403, "inventory_zones_invalid")
		return
	}
	if history {
		s.inventoryHandoffHistory(w, r, b)
		return
	}
	var change *enterprise.DirectoryChange
	commit := r.Method == http.MethodPut
	if r.Method != http.MethodGet {
		change = new(enterprise.DirectoryChange)
		if !api.DecodeJSON(w, r, change, 32768) {
			return
		}
		change.AllowedZones = zones
		if commit != (change.Digest != "") {
			api.Error(w, 422, "inventory_preview_required")
			return
		}
	}
	var view enterprise.Inventory
	if change == nil {
		view, err = s.Store.InventoryGraphs(r.Context(), b, zones, s.Config.EnterprisePolicyFile == "")
	} else {
		view, err = s.Store.Inventory(r.Context(), b, change, commit)
	}
	switch {
	case errors.Is(err, enterprise.ErrScope):
		api.Error(w, 403, "inventory_scope_denied")
	case errors.Is(err, enterprise.ErrAssignment):
		api.Error(w, 422, "invalid_inventory_change")
	case errors.Is(err, enterprise.ErrRevision):
		api.Error(w, 409, "inventory_conflict")
	case err != nil:
		s.storageError(w, err)
	default:
		view.Zones = zones
		api.JSON(w, 200, directoryInventoryResponse{Inventory: view, Coverage: directoryCoverageFor(view.Graphs)})
	}
}

// Require the same administrator and site scope as the inventory graph.
// A directory-only policy does not authorize historical observations.
func (s *Server) inventoryHandoffHistory(w http.ResponseWriter, r *http.Request, b enterprise.Binding) {
	if s.Config.EnterprisePolicyFile != "" {
		api.Error(w, 403, "inventory_scope_denied")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.Store.RequireEnterpriseHome(ctx, b, false); err != nil {
		if errors.Is(err, enterprise.ErrScope) {
			api.Error(w, 403, "inventory_scope_denied")
		} else {
			s.storageError(w, err)
		}
		return
	}
	snapshot := uuid.NewString()
	if err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		return s.Store.Audit(ctx, tx, "inventory_history_requested", map[string]any{"snapshot": snapshot})
	}); err != nil {
		s.storageError(w, err)
		return
	}
	s.flow.reading.Add(1)
	defer s.flow.reading.Add(-1)
	encoder := json.NewEncoder(w)
	started := false
	err := s.Store.InventoryHandoffHistory(ctx, b, func(page store.HandoffHistoryPage) error {
		if !started {
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.Header().Set("Content-Disposition", `attachment; filename="sahara-handoff-history.jsonl"`)
			started = true
		}
		return encoder.Encode(struct {
			Snapshot string `json:"snapshot"`
			store.HandoffHistoryPage
		}{snapshot, page})
	})
	// Never append an error object or a completion marker after a partial page.
	if err != nil && !started {
		if errors.Is(err, enterprise.ErrScope) {
			api.Error(w, 403, "inventory_scope_denied")
		} else {
			s.storageError(w, err)
		}
	}
}
