package control

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

type placementAction struct {
	Confirm bool                    `json:"confirm"`
	Action  string                  `json:"action"`
	Review  string                  `json:"review_id,omitempty"`
	Digest  string                  `json:"plan_sha256"`
	Request *enterprise.PlanRequest `json:"request,omitempty"`
}

func placementInputHash(p *enterprise.PlanRequest) string {
	raw, err := json.Marshal(p)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// The permission file and operator registry are independent of the control
// database. Recheck both while holding the release write transaction. Never
// call checkSiteGrant here: it would recursively acquire the same DB.
func (s *Server) placementGuard(r *http.Request, g policyContext, a store.PlacementReview, rollback bool) store.PlacementGuard {
	return store.PlacementGuard{Review: a, Recheck: func(saved store.PlacementReview) error {
		ctx := r.Context()
		session, ok := ctx.Value(operatorSessionKey{}).(operator.Session)
		now := time.Now()
		registry := s.operatorRegistry()
		if !ok || saved.Home != g.home || registry.Current(ctx, session.Account, now) != nil {
			return enterprise.ErrPolicy
		}
		policy, err := enterprise.LoadSitePolicy(s.Config.EnterprisePolicyFile)
		if err != nil {
			return enterprise.ErrPolicy
		}
		active, err := policy.Authorize(g.home, session.Account, g.permission, now)
		if err != nil || active != g.digest {
			return enterprise.ErrPolicy
		}
		// The current authorized publisher can still stop a trial after expiry.
		// Promotion and trial both require the original approval to remain valid.
		if rollback {
			return nil
		}
		if active != saved.Policy || saved.Zones != s.Config.EnterpriseZones {
			return enterprise.ErrPolicy
		}
		reviewer, err := registry.Active(ctx, saved.Reviewer, now)
		if err != nil || reviewer.Revision != saved.AccountRevision {
			return enterprise.ErrPolicy
		}
		digest, err := policy.Authorize(g.home, reviewer, scopedPermission(reviewPlacementRoute), now)
		if err != nil || digest != active {
			return enterprise.ErrPolicy
		}
		return nil
	}}
}

func (s *Server) placementError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, enterprise.ErrPolicy), errors.Is(err, enterprise.ErrScope):
		api.Error(w, 403, "placement_denied")
	case errors.Is(err, store.ErrReleaseConflict), errors.Is(err, enterprise.ErrRevision):
		api.Error(w, 409, "placement_conflict")
	default:
		s.storageError(w, err)
	}
}

func (s *Server) placementRelease(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	grant, ok := r.Context().Value(policyContextKey{}).(policyContext)
	session, identified := r.Context().Value(operatorSessionKey{}).(operator.Session)
	if !ok || !identified || grant.permission.Class != "placement" || grant.permission != scopedPermission(r.Pattern) {
		api.Error(w, 403, "placement_denied")
		return
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		api.Error(w, 400, "invalid_placement_query")
		return
	}
	var c placementAction
	if !api.DecodeJSON(w, r, &c, 1<<20) {
		return
	}
	if c.Action == "preview" && c.Request != nil && !c.Confirm && c.Review == "" && c.Digest == "" {
		if d, p, ok := s.compileEnterprisePlan(w, r, *c.Request); ok {
			result := struct {
				enterprise.PlanPreview
				Canary string `json:"canary"`
			}{PlanPreview: p}
			s.swarm.mu.RLock()
			current, trial := s.swarm.current, s.swarm.trial
			s.swarm.mu.RUnlock()
			if trial == nil && current.Revision == d.Plan {
				if _, node, err := mergeEnterprisePlan(current.Cards, d, p); err == nil {
					result.Canary = node
				}
			}
			api.JSON(w, 200, result)
		}
		return
	}
	review := r.Pattern == reviewPlacementRoute
	if !c.Confirm || len(c.Digest) != 64 || review != (c.Action == "review") || review != (c.Review == "") ||
		(!review && c.Action != "trial" && c.Action != "promote" && c.Action != "rollback") ||
		(c.Request != nil) != (review || c.Action == "trial") {
		api.Error(w, 422, "invalid_placement_action")
		return
	}
	ctx := r.Context()
	var prev store.PlacementReceipt
	var err error
	if !review {
		prev, err = s.Store.Placement(ctx, grant.home, c.Review)
		if err != nil {
			s.placementError(w, err)
			return
		}
		if prev.Plan != c.Digest || prev.Reviewer == session.Account.ID || c.Request != nil && placementInputHash(c.Request) != prev.Input {
			api.Error(w, 409, "placement_conflict")
			return
		}
		if prev.Stage == c.Action {
			// A lost response or a restart must not issue the same revision twice.
			api.JSON(w, 200, prev)
			return
		}
		if (c.Action == "trial" && prev.Stage != "review") || (c.Action != "trial" && prev.Stage != "trial") {
			api.Error(w, 409, "placement_conflict")
			return
		}
	}
	m := &s.swarm
	m.mu.RLock()
	current, trial := m.current, m.trial
	m.mu.RUnlock()
	change := swarmChange{Expected: current.Revision, Action: c.Action, Confirm: true}
	if c.Request != nil {
		d, p, ok := s.compileEnterprisePlan(w, r, *c.Request)
		if !ok {
			return
		}
		if trial != nil || d.Plan != current.Revision || c.Digest != p.PlanDigest {
			api.Error(w, 409, "placement_conflict")
			return
		}
		cards, canary, err := mergeEnterprisePlan(current.Cards, d, p)
		if err != nil {
			s.placementError(w, err)
			return
		}
		material := store.PlacementMaterial(current.Cards, cards, canary)
		if review {
			// An original profile may shorten the approval window, never extend it.
			a := store.PlacementReview{
				ID: uuid.NewString(), Home: d.Binding, Zones: s.Config.EnterpriseZones,
				Reviewer: session.Account.ID, AccountRevision: session.Account.Revision, Policy: grant.digest,
				Directory: d.Revision, Base: d.Plan, Canary: canary, Plan: p.PlanDigest,
				Input: placementInputHash(c.Request), Material: material,
				Expires: min(time.Now().Add(15*time.Minute).Unix(), c.Request.Profile.Until.Unix()),
			}
			if err = s.Store.ApprovePlacement(ctx, s.placementGuard(r, grant, a, false)); err != nil {
				s.placementError(w, err)
				return
			}
			api.JSON(w, 201, store.PlacementReceipt{PlacementReview: a, Stage: "review", Revision: d.Plan})
			return
		}
		if prev.Directory != d.Revision || prev.Base != d.Plan || prev.Material != material || prev.Canary != canary {
			api.Error(w, 409, "placement_conflict")
			return
		}
		change.Node, change.Cards = canary, cards
	} else {
		if trial == nil || trial.Review != prev.ID || current.Revision != prev.Revision {
			api.Error(w, 409, "placement_conflict")
			return
		}
		if c.Action == "rollback" {
			nodes, _, err := s.topologyNodes(ctx, time.Now())
			if err != nil {
				s.storageError(w, err)
				return
			}
			m.mu.RLock()
			change.Cards = trial.rollback(nodes, m.limits(nodes, time.Now()))
			m.mu.RUnlock()
		} else {
			change.Cards = trial.Desired
		}
	}
	guard := s.placementGuard(r, grant, prev.PlacementReview, c.Action == "rollback")
	change.Placement = &guard
	if err = s.commitSwarm(ctx, change); err != nil {
		s.placementError(w, err)
		return
	}
	prev.Stage, prev.Revision = c.Action, current.Revision+1
	api.JSON(w, 200, prev)
}
