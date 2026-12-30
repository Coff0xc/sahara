package control

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// One reviewed site-wide snapshot. Each node receives only its own program.
// Visual coordinates are in logical canvas units and never control routing.
type swarmCard = store.ReleaseCard
type swarmPlan struct {
	Revision int         `json:"revision"`
	Cards    []swarmCard `json:"cards"`
}
type swarmObservation struct {
	swarm.Report
	At int64 `json:"at"`
}
type swarmManager struct {
	mu       sync.RWMutex
	current  swarmPlan
	previous *swarmPlan
	budgets  map[string]swarmBudget
	declared map[string]bool
	scopes   map[string]ledgerScopeObservation
	reports  map[string]swarmObservation
	trial    *swarmTrial
	auto     *swarmAutoReceipt
}

var errSwarmConflict = store.ErrReleaseConflict

func validCards(cards []swarmCard) bool {
	if cards == nil || len(cards) > enterprise.PlanNodeLimit {
		return false
	}
	seen := map[string]bool{}
	for _, c := range cards {
		if !config.ValidNodeID(c.Node) || seen[c.Node] || c.Generation < 1 || c.X < 0 || c.Y < 0 || c.X > 5000 || c.Y > 5000 || len(c.Services) == 0 || !swarm.ValidLanguage(c.Language) || !swarm.Valid(c.Services) {
			return false
		}
		seen[c.Node] = true
		if c.RequirePurchase && !slices.ContainsFunc(c.Services, swarm.IsPurchaseService) {
			return false
		}
		// A node has exactly one active business bundle.
		if c.RequireArtifact && (c.RequirePurchase || !slices.ContainsFunc(c.Services, swarm.IsArtifactService)) {
			return false
		}
	}
	return true
}

// The optional table is created transactionally on first publish. Reading an
// older control database must not initialize a deployment or require a write.
func (s *Server) loadSwarm(ctx context.Context) error {
	m := &s.swarm
	m.reports = make(map[string]swarmObservation)
	m.current.Cards = []swarmCard{}
	records, _, err := s.managementStore().ReleaseHistory(ctx, "", 2)
	if err != nil {
		return err
	}
	for i, item := range records {
		plan := swarmPlan{Revision: item.Revision}
		if plan.Revision < 1 || json.Unmarshal(item.Cards, &plan.Cards) != nil || !validCards(plan.Cards) {
			return errors.New("invalid stored swarm configuration")
		}
		if i == 0 {
			m.current = plan
			if item.Trial != nil {
				if err = m.loadReleaseState(item.Trial); err != nil {
					return err
				}
			}
		} else {
			m.previous = &plan
		}
	}
	if m.auto != nil && !m.auto.matches(m.current, m.previous) {
		return errors.New("invalid stored automatic release")
	}
	if t := m.trial; t != nil && (!validCards(t.Desired) || !validCards(t.Before) || !sameSwarm(t.firstBatch(), m.current.Cards)) {
		return errors.New("invalid stored swarm trial")
	}
	if m.current.Revision > 0 {
		s.confirmManagement(ctx, "swarm", 0, m.current.Revision)
	}
	return nil
}

func (s *Server) swarmStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.URL.Query().Get("view") {
	case "auto":
		s.swarmAuto(w, r, nil)
		return
	case "investigations":
		s.swarmInvestigations(w, r)
		return
	case "read-history":
		s.swarmReadHistory(w, r)
		return
	case "preflight":
		s.swarmPreflight(w, r, nil)
		return
	case "catalog":
		s.swarmCatalog(w, r)
		return
	case "purchase":
		s.swarmPurchase(w, r)
		return
	case "history":
		s.swarmHistory(w, r)
		return
	case "value":
		s.swarmValue(w, r)
		return
	case "validation":
		s.swarmValidation(w, r)
		return
	}
	now := time.Now()
	nodes, _, err := s.topologyNodes(r.Context(), now)
	if err != nil {
		s.storageError(w, err)
		return
	}
	m := &s.swarm
	m.mu.RLock()
	current, previous, trial := m.current, m.previous, m.trial
	reports := make(map[string]swarmObservation)
	limits := m.limits(nodes, now)
	for _, n := range nodes {
		if a, ok := m.reports[n.ID]; ok && a.Generation == n.RegistrationVersion && n.Registration == "active" && a.Revision == current.Revision {
			reports[n.ID] = a
		}
	}
	status := map[string]any{"plan": current, "previous": previous, "nodes": nodes, "reports": reports, "now": now.Unix(), "max_services": swarm.MaxServices, "max_nodes": s.Config.MaxNodes}
	m.addLedgerScopes(status, r, nodes, now)
	m.mu.RUnlock()
	status["service_limits"] = limits
	status["trial"] = trial
	if trial != nil {
		status["rollback"] = trial.rollback(nodes, limits)
	} else {
		status["rollback"] = nil
	}
	status["ready"] = swarmReadiness(current, nodes, reports, now)
	if r.URL.Query().Get("light") != "1" {
		status["catalog"] = swarm.Capabilities()
		status["groups"] = swarm.GroupNames()
		status["business_routes"] = swarmBusinessRoutes()
		status["business_profiles"] = swarmBusinessProfiles()
	}
	api.JSON(w, 200, status)
}

func (s *Server) publishSwarm(w http.ResponseWriter, r *http.Request) {
	var input swarmAutoRequest
	if !api.DecodeJSON(w, r, &input, 256<<10) {
		return
	}
	request := input.swarmChange
	if request.Action == "auto" || request.Action == "auto_rollback" {
		s.swarmAuto(w, r, &input)
		return
	}
	if input.Digest != "" || input.swarmAutoOptions != (swarmAutoOptions{}) {
		api.Error(w, 422, "invalid_swarm")
		return
	}
	if request.Action == "preflight" {
		s.swarmPreflight(w, r, &request)
		return
	}
	if request.Action == "validate" {
		s.recordSwarmValidation(w, r, request)
		return
	}
	if request.Action == "effort" {
		s.recordSwarmEffort(w, r, request)
		return
	}
	if !request.Confirm || request.Expected < 0 || !validCards(request.Cards) || !slices.Contains([]string{"", "trial", "promote", "rollback", "draft"}, request.Action) || (request.Action == "trial") != (request.Node != "") {
		api.Error(w, 422, "invalid_swarm")
		return
	}
	if request.Action == "draft" {
		s.saveSwarmDraft(w, r, request)
		return
	}
	err := s.commitSwarm(r.Context(), request)
	if errors.Is(err, errSwarmConflict) {
		api.Error(w, 409, "swarm_conflict")
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, map[string]any{"revision": request.Expected + 1})
}

func (s *Server) commitSwarm(ctx context.Context, change swarmChange) error {
	m := &s.swarm
	m.mu.Lock()
	defer m.mu.Unlock()
	return s.commitSwarmLocked(ctx, change, nil)
}

func (s *Server) commitSwarmLocked(ctx context.Context, change swarmChange, auto *swarmAutoReceipt) error {
	expected, cards := change.Expected, change.Cards
	m := &s.swarm
	if m.current.Revision != expected || !validCards(cards) || !m.fits(cards, s.Config.MaxNodes, time.Now()) {
		return errSwarmConflict
	}
	var trial *swarmTrial
	if m.trial != nil {
		if m.trial.Review != "" || change.Placement != nil {
			if change.Placement == nil || m.trial.Review != change.Placement.Review.ID || store.PlacementMaterial(m.trial.Before, m.trial.Desired, m.trial.Node) != change.Placement.Review.Material {
				return errSwarmConflict
			}
		}
		nodes, _, err := s.topologyNodes(ctx, time.Now())
		if err != nil {
			return err
		}
		switch change.Action {
		case "promote":
			if !sameSwarm(cards, m.trial.Desired) || !swarmReadiness(m.current, nodes, m.reports, time.Now())[m.trial.Node] {
				return errSwarmConflict
			}
		case "rollback":
			if !sameSwarm(cards, m.trial.rollback(nodes, m.limits(nodes, time.Now()))) {
				return errSwarmConflict
			}
		default:
			return errSwarmConflict
		}
	} else if change.Action == "trial" {
		trial = &swarmTrial{Node: change.Node, Before: m.current.Cards, Desired: cards}
		if change.Placement != nil {
			trial.Review = change.Placement.Review.ID
		}
		cards = trial.firstBatch()
		if !validCards(cards) || !m.fits(cards, s.Config.MaxNodes, time.Now()) || sameSwarm(cards, m.current.Cards) {
			return errSwarmConflict
		}
	} else if change.Action != "" {
		return errSwarmConflict
	}
	var state any = trial
	if auto != nil {
		state = auto
	}
	meta, err := json.Marshal(state)
	if err != nil {
		return err
	}
	revision := expected + 1
	command := store.ReleaseCommand{Placement: change.Placement, Expected: expected, Owner: swarmOwner(ctx), Action: change.Action, TrialNode: change.Node, Cards: cards, Trial: meta}
	command.EnterpriseSite = s.Config.EnterpriseSite
	if trial != nil {
		command.Desired = trial.Desired
	}
	if change.Action == "promote" {
		report := m.reports[m.trial.Node]
		if report.Purchase != "" {
			command.VerifyNode = m.trial.Node
			command.Verify = func(d store.WorkflowDeployment) error { return checkPurchaseCanary(d, report) }
		} else if report.Artifact != nil {
			command.VerifyNode = m.trial.Node
			command.Verify = func(d store.WorkflowDeployment) error {
				return checkArtifactCanary(d, *report.Artifact, time.Now().UTC())
			}
		}
	}
	if err = s.managementStore().CommitRelease(ctx, command); err != nil {
		return err
	}
	before := m.current
	m.previous = &before
	m.current = swarmPlan{revision, cards}
	m.trial = trial
	m.auto = auto
	clear(m.reports)
	s.confirmManagement(ctx, "swarm", 0, revision)
	return nil
}

func (m *swarmManager) exchange(id string, generation int, receipt *swarm.Report) swarm.Program {
	return m.exchangeCapacity(id, generation, receipt, nil)
}

func (m *swarmManager) exchangeCapacity(id string, generation int, receipt *swarm.Report, slots *int) swarm.Program {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := swarm.Program{ReadResultsVersion: 2, CheckVersion: 1, Revision: m.current.Revision, Generation: generation, Services: []string{}}
	now := time.Now()
	if prior, ok := m.budgets[id]; ok && prior.generation > generation {
		return p
	}
	if m.budgets == nil {
		m.budgets = make(map[string]swarmBudget)
	}
	if m.declared == nil {
		m.declared = make(map[string]bool)
	}
	m.declared[id] = slots != nil
	limit := swarm.LegacyServices
	if slots != nil {
		limit = *slots
	} else if prior := m.budgets[id]; prior.generation == generation {
		// A missed extension must never turn a disabled node back on.
		limit = min(prior.slots, limit)
	}
	m.budgets[id] = swarmBudget{generation, limit, now}
	for _, c := range m.current.Cards {
		if c.Node == id && c.Generation == generation {
			if len(c.Services) > limit {
				// Withdraw the entire program on shrink. An empty receipt
				// cannot stand in for a successful check of the desired plan.
				delete(m.reports, id)
				return p
			}
			p.Services = c.Services
			p.RequirePurchase = c.RequirePurchase
			p.RequireArtifact = c.RequireArtifact
			p.Language = c.Language
			break
		}
	}
	// A stale acknowledgement can never complete a newer revision.
	if last, ok := m.reports[id]; ok {
		if last.Generation > generation {
			return p
		}
		delete(m.reports, id)
	}
	if receipt != nil && receipt.Language == p.Language && receipt.Generation == generation && receipt.Revision == p.Revision && len(receipt.Counts) == len(p.Services) {
		for k := range receipt.Counts {
			if !slices.Contains(p.Services, k) {
				return p
			}
		}
		if m.reports == nil {
			m.reports = make(map[string]swarmObservation)
		}
		m.reports[id] = swarmObservation{*receipt, time.Now().Unix()}
	}
	return p
}
