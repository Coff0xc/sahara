package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/world"
)

// HandoffHistoryPage is a page in a single snapshot stream. The last page
// carries Complete even for an empty site; an interrupted stream is incomplete.
type HandoffHistoryPage struct {
	DirectoryRevision int                   `json:"directory_revision"`
	Page              int                   `json:"page"`
	Observations      []enterprise.Relation `json:"observations"`
	Retained          int                   `json:"retained_so_far"`
	Complete          bool                  `json:"complete"`
}

// InventoryHandoffHistory keeps one read transaction for all pages. Pinning
// only the largest rowid would allow later redemptions or evidence pruning to
// change the population mid-export. No raw ID or handoff proof leaves storage.
func (s *Store) InventoryHandoffHistory(ctx context.Context, b enterprise.Binding, emit func(HandoffHistoryPage) error) error {
	return s.Read(ctx, func(tx *sql.Tx) error {
		prior, _, _, err := readDirectory(ctx, tx, b)
		if err != nil {
			return err
		}
		if prior.Revision == 0 {
			return enterprise.ErrScope
		}
		rows, err := tx.QueryContext(ctx, `SELECT h.origin_event,h.redeemed_event,h.node_id
 FROM workflow_handoffs h
 JOIN event_evidence a ON a.event_id=h.origin_event AND a.node_id=h.node_id AND a.sealed<>''
 JOIN event_evidence z ON z.event_id=h.redeemed_event AND z.node_id=h.node_id AND z.sealed<>''
 WHERE h.origin_event<>'' AND h.redeemed_event<>'' AND h.origin_event<>h.redeemed_event
 ORDER BY h.rowid DESC`)
		if err != nil {
			return err
		}
		defer rows.Close()
		const size = 128
		candidates := make([]handoffInvestigationCandidate, 0, size)
		page := HandoffHistoryPage{DirectoryRevision: prior.Revision}
		send := func(final bool) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			supported, err := s.currentHandoffSupport(ctx, tx, candidates)
			if err != nil {
				return err
			}
			g := enterprise.Graphs{Observations: make([]enterprise.Relation, 0, len(candidates))}
			for _, c := range candidates {
				if supported[c.origin] {
					g.AddHandoff(b, c.origin, c.destination)
				}
			}
			page.Page++
			page.Complete = final
			page.Observations = g.Observations
			page.Retained += len(g.Observations)
			return emit(page)
		}
		for rows.Next() {
			var c handoffInvestigationCandidate
			if err = rows.Scan(&c.origin, &c.destination, &c.node); err != nil {
				return err
			}
			if len(candidates) == size {
				if err = send(false); err != nil {
					return err
				}
				candidates = candidates[:0]
			}
			candidates = append(candidates, c)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		return send(true)
	})
}

// InventoryGraphs reads registration, approved placement, applied world and
// retained evidence in one transaction. GET never creates an optional table.
func (s *Store) InventoryGraphs(ctx context.Context, b enterprise.Binding, zones []string, observations bool) (enterprise.Inventory, error) {
	var v enterprise.Inventory
	err := s.Read(ctx, func(tx *sql.Tx) error {
		prior, _, _, err := readDirectory(ctx, tx, b)
		if err != nil {
			return err
		}
		plan, live, err := liveDirectory(ctx, tx)
		if err != nil {
			return err
		}
		v, err = enterprise.Project(b, prior, plan, live, nil)
		if err != nil {
			return err
		}
		g := enterprise.SiteGraphs(v, prior, zones)
		v.Graphs = &g
		if prior.Revision == 0 {
			return nil
		}
		// A release is immutable within this read transaction. Keep node
		// receipts separate, but decode each shared definition only once.
		type releaseKey struct {
			id       string
			revision int
		}
		inventories := make(map[releaseKey]*world.Frozen)
		now := time.Now()
		for _, node := range v.Nodes {
			if node.Revoked || !slices.Contains(zones, node.Zone) {
				continue
			}
			var id string
			var revision int
			// Require an explicit, current applied receipt and no withdrawal.
			err = tx.QueryRowContext(ctx, `SELECT a.scenario_id,a.desired_revision
 FROM scenario_assignments a JOIN scenario_workflow_releases r
 ON r.scenario_id=a.scenario_id AND r.revision=a.desired_revision AND r.bundle_sha256=a.desired_sha256
 WHERE a.node_id=? AND a.applied_revision=a.desired_revision AND a.applied_sha256=a.desired_sha256
 AND NOT EXISTS(SELECT 1 FROM scenario_deployments d WHERE d.node_id=a.node_id AND d.scenario_id=a.scenario_id AND d.stage='cleanup')
 ORDER BY a.updated DESC,a.scenario_id LIMIT 1`, node.Node).Scan(&id, &revision)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			key := releaseKey{id, revision}
			frozen, cached := inventories[key]
			if !cached {
				_, definition, err := releaseProfile(ctx, tx, id, revision, now)
				if err != nil && !errors.Is(err, ErrScenarioAssignmentConflict) {
					return err
				}
				if err == nil && definition != nil && definition.Enterprise != nil {
					frozen = definition.Enterprise.Inventory
				}
				inventories[key] = frozen
			}
			if frozen == nil || frozen.ScenarioID != id || frozen.ScenarioRevision != revision {
				continue
			}
			if err = g.AddDependencies(b, node, *frozen); err != nil {
				continue
			}
		}
		if !observations {
			return nil
		}
		// Bounded by the newest 128 issued references, even when none are spent.
		// Only pairs whose two events and evidence rows still exist may be shown.
		rows, err := tx.QueryContext(ctx, `SELECT h.origin_event,h.redeemed_event,h.node_id,a.event_id IS NOT NULL AND z.event_id IS NOT NULL
 FROM (SELECT origin_event,redeemed_event,node_id,rowid n FROM workflow_handoffs ORDER BY rowid DESC LIMIT 129) h
 LEFT JOIN event_evidence a ON a.event_id=h.origin_event AND a.node_id=h.node_id AND a.sealed<>''
 LEFT JOIN event_evidence z ON z.event_id=h.redeemed_event AND z.node_id=h.node_id AND z.sealed<>'' ORDER BY h.n DESC`)
		if err != nil {
			return err
		}
		defer rows.Close()
		g.ObservationsAvailable = true
		count := 0
		var candidates []handoffInvestigationCandidate
		for rows.Next() {
			count++
			if count > 128 {
				g.SampleLimited = true
				break
			}
			var c handoffInvestigationCandidate
			var retained bool
			if err = rows.Scan(&c.origin, &c.destination, &c.node, &retained); err != nil {
				return err
			}
			if retained {
				candidates = append(candidates, c)
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		supported, err := s.currentHandoffSupport(ctx, tx, candidates)
		if err != nil {
			return err
		}
		for _, c := range candidates {
			if supported[c.origin] {
				g.AddHandoff(b, c.origin, c.destination)
			}
		}
		return nil
	})
	if err != nil {
		return enterprise.Inventory{}, err
	}
	return v, nil
}
