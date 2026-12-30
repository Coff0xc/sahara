package control

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

const swarmAdviceRoute = "POST /api/v1/swarm/advice"

type swarmAdviceRequest struct {
	RequestID   string `json:"request_id"`
	Revision    int    `json:"revision"`
	Industry    string `json:"industry"`
	Nodes       int    `json:"nodes"`
	Budget      int    `json:"budget"`
	Maintenance int    `json:"maintenance"`
}

type adviceTarget struct {
	id                string
	generation, slots int
}

// Snapshot grants under the release lock. Never hold it over model I/O.
func (s *Server) adviceTargets(ctx context.Context, req swarmAdviceRequest) ([]adviceTarget, []swarmCard, error) {
	nodes, _, err := s.topologyNodes(ctx, time.Now())
	if err != nil {
		return nil, nil, err
	}
	m := &s.swarm
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.trial != nil || m.current.Revision != req.Revision {
		return nil, nil, errSwarmConflict
	}
	limits := m.limits(nodes, time.Now())
	var targets []adviceTarget
	for _, n := range nodes {
		if limits[n.ID] > 0 && n.DesiredPolicy.Mode != "paused" {
			targets = append(targets, adviceTarget{n.ID, n.RegistrationVersion, limits[n.ID]})
		}
	}
	slices.SortFunc(targets, func(a, b adviceTarget) int {
		if a.slots != b.slots {
			return cmp.Compare(b.slots, a.slots)
		}
		return cmp.Compare(a.id, b.id)
	})
	return targets[:min(len(targets), req.Nodes)], m.current.Cards, nil
}

// A together bundle is indivisible. For spread, assign one service at a
// time. Prefer the least loaded eligible device, then existing placements.
func allocateSwarmAdvice(targets []adviceTarget, prior []swarmCard, groups []llm.SwarmGroup) ([]swarmCard, int, bool) {
	cards := make([]swarmCard, len(targets))
	before := make([][]string, len(targets))
	for i, t := range targets {
		cards[i] = swarmCard{Node: t.id, Generation: t.generation, Language: "auto"}
		for _, old := range prior {
			if old.Node == t.id && old.Generation == t.generation {
				before[i] = old.Services
			}
		}
	}
	changes := 0
	place := func(ids []string) bool {
		best, cost := -1, len(ids)+1
		for i, c := range cards {
			if len(c.Services)+len(ids) > targets[i].slots {
				continue
			}
			added := 0
			for _, id := range ids {
				if slices.Contains(c.Services, id) {
					added = -1
					break
				}
				if !slices.Contains(before[i], id) {
					added++
				}
			}
			if added >= 0 && (best < 0 || len(c.Services) < len(cards[best].Services) || len(c.Services) == len(cards[best].Services) && added < cost) {
				best, cost = i, added
			}
		}
		if best < 0 {
			return false
		}
		cards[best].Services = append(cards[best].Services, ids...)
		changes += cost
		return true
	}
	for _, g := range groups {
		for range g.Copies {
			if g.Placement == "together" {
				if !place(g.Services) {
					return nil, 0, false
				}
			} else {
				for _, id := range g.Services {
					if !place([]string{id}) {
						return nil, 0, false
					}
				}
			}
		}
	}
	return cards, changes, validCards(cards)
}

func (s *Server) swarmAdvice(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		api.Error(w, 400, "invalid_query")
		return
	}
	var req swarmAdviceRequest
	if !api.DecodeJSON(w, r, &req, 1024) {
		return
	}
	id, err := uuid.Parse(req.RequestID)
	if err != nil || id == uuid.Nil || id.String() != req.RequestID || req.Nodes < 1 || req.Nodes > s.Config.MaxNodes ||
		req.Revision < 0 || req.Budget < req.Nodes || req.Maintenance < 0 || req.Maintenance > req.Budget {
		api.Error(w, 422, "invalid_input")
		return
	}
	if !llm.ReviewConfigured(s.Config) {
		api.Error(w, 503, "model_unconfigured")
		return
	}
	targets, prior, err := s.adviceTargets(r.Context(), req)
	if err == errSwarmConflict {
		api.Error(w, 409, "swarm_conflict")
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	var slots []int
	total := 0
	for _, t := range targets {
		slots = append(slots, t.slots)
		total += t.slots
	}
	if len(targets) != req.Nodes || req.Budget > total {
		api.Error(w, 422, "capacity_exceeded")
		return
	}

	ctx := store.WithSwarmPlanRequest(r.Context(), swarmOwner(r.Context()), req.RequestID)
	var cards []swarmCard
	var changes int
	proposal, reason := llm.SwarmAdvice(ctx, s.reviewModelConfig(0, 0, s.Config.ReviewCallTimeout()), req.Industry, slots, req.Budget, req.Maintenance, func(groups []llm.SwarmGroup) bool {
		var ok bool
		cards, changes, ok = allocateSwarmAdvice(targets, prior, groups)
		return ok && changes <= req.Maintenance
	})
	if reason != "" {
		status := 503
		switch reason {
		case "invalid_input":
			status = 422
		case "invalid_response":
			status = 502
		case "timeout":
			status = 504
		case "duplicate_request":
			status = 409
		case "daily_limit", "budget_exceeded", "busy":
			status = 429
		}
		api.Error(w, status, reason)
		return
	}
	current, _, err := s.adviceTargets(r.Context(), req)
	if err != nil && err != errSwarmConflict {
		s.storageError(w, err)
		return
	}
	if err != nil || !slices.Equal(current, targets) {
		api.Error(w, 409, "swarm_conflict")
		return
	}
	api.JSON(w, 200, map[string]any{"revision": req.Revision, "model": proposal.Model, "call_id": proposal.CallID, "groups": proposal.Groups, "cards": cards, "changes": changes})
}
