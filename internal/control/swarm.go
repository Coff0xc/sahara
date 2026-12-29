package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// One reviewed site-wide snapshot. Each node receives only its own program.
// Visual coordinates are in logical canvas units and never control routing.
type swarmCard struct {
	Language   string   `json:"language"`
	Node       string   `json:"node"`
	Generation int      `json:"generation"`
	X          int      `json:"x"`
	Y          int      `json:"y"`
	Services   []string `json:"services"`
}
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
	reports  map[string]swarmObservation
}

var errSwarmConflict = errors.New("swarm configuration changed")

func validCards(cards []swarmCard) bool {
	if cards == nil || len(cards) > 20 {
		return false
	}
	seen := map[string]bool{}
	for _, c := range cards {
		if !config.ValidNodeID(c.Node) || seen[c.Node] || c.Generation < 1 || c.X < 0 || c.Y < 0 || c.X > 5000 || c.Y > 5000 || len(c.Services) == 0 || !swarm.ValidLanguage(c.Language) || !swarm.Valid(c.Services) {
			return false
		}
		seen[c.Node] = true
	}
	return true
}

// The optional table is created transactionally on first publish. Reading an
// older control database must not initialize a deployment or require a write.
func (s *Server) loadSwarm(ctx context.Context) error {
	m := &s.swarm
	m.reports = make(map[string]swarmObservation)
	m.current.Cards = []swarmCard{}
	var present bool
	if err := s.Store.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='swarm_plans')").Scan(&present); err != nil || !present {
		return err
	}
	rows, err := s.Store.DB.QueryContext(ctx, "SELECT revision, cards FROM swarm_plans ORDER BY revision DESC LIMIT 2")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var plan swarmPlan
		var raw []byte
		if err := rows.Scan(&plan.Revision, &raw); err != nil {
			return err
		}
		if plan.Revision < 1 || json.Unmarshal(raw, &plan.Cards) != nil || !validCards(plan.Cards) {
			return errors.New("invalid stored swarm configuration")
		}
		if m.current.Revision == 0 {
			m.current = plan
		} else {
			m.previous = &plan
		}
	}
	return rows.Err()
}

func (s *Server) swarmStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	now := time.Now()
	nodes, _, err := s.topologyNodes(r.Context(), now)
	if err != nil {
		s.storageError(w, err)
		return
	}
	m := &s.swarm
	m.mu.RLock()
	current, previous := m.current, m.previous
	reports := make(map[string]swarmObservation)
	for _, n := range nodes {
		if a, ok := m.reports[n.ID]; ok && a.Generation == n.RegistrationVersion && n.Registration == "active" {
			reports[n.ID] = a
		}
	}
	m.mu.RUnlock()
	status := map[string]any{"plan": current, "previous": previous, "nodes": nodes, "reports": reports, "now": now.Unix(), "max_services": swarm.MaxServices, "max_nodes": s.Config.MaxNodes}
	if r.URL.Query().Get("light") != "1" {
		status["catalog"] = swarm.Catalog
		status["groups"] = swarm.GroupNames()
	}
	api.JSON(w, 200, status)
}

func (s *Server) publishSwarm(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Expected int         `json:"expected"`
		Cards    []swarmCard `json:"cards"`
		Confirm  bool        `json:"confirm"`
	}
	if !api.DecodeJSON(w, r, &request, 32768) {
		return
	}
	if !request.Confirm || request.Expected < 0 || !validCards(request.Cards) {
		api.Error(w, 422, "invalid_swarm")
		return
	}
	err := s.commitSwarm(r.Context(), request.Expected, request.Cards)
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

func (s *Server) commitSwarm(ctx context.Context, expected int, cards []swarmCard) error {
	m := &s.swarm
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current.Revision != expected {
		return errSwarmConflict
	}
	raw, err := json.Marshal(cards)
	if err != nil {
		return err
	}
	revision := expected + 1
	err = s.Store.Write(ctx, func(tx *sql.Tx) error {
		for _, c := range cards {
			var ok bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM nodes WHERE id=? AND version=? AND revoked=0)", c.Node, c.Generation).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return errSwarmConflict
			}
		}
		if _, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS swarm_plans (revision INTEGER PRIMARY KEY, cards BLOB NOT NULL)"); err != nil {
			return err
		}
		var head int
		if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(revision),0) FROM swarm_plans").Scan(&head); err != nil {
			return err
		}
		if head != expected {
			return errSwarmConflict
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO swarm_plans(revision,cards) VALUES(?,?)", revision, raw); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM swarm_plans WHERE revision < ?", revision-1); err != nil {
			return err
		}
		return s.Store.Audit(ctx, tx, "swarm_published", map[string]any{"revision": revision, "nodes": len(cards), "plan": string(raw)})
	})
	if err != nil {
		return err
	}
	before := m.current
	m.previous = &before
	m.current = swarmPlan{revision, cards}
	return nil
}

func (m *swarmManager) exchange(id string, generation int, receipt *swarm.Report) swarm.Program {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := swarm.Program{Revision: m.current.Revision, Generation: generation, Services: []string{}}
	for _, c := range m.current.Cards {
		if c.Node == id && c.Generation == generation {
			p.Services = c.Services
			p.Language = c.Language
			break
		}
	}
	// A stale acknowledgement can never complete a newer revision.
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
