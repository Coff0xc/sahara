package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/workflow"
)

// The snapshot keeps the prior immutable list and the affected sessions only.
// Core graph interpretation and the ordered merge run after the read closes.
type timelineRead struct {
	prior    *WorkflowTimelineIndex
	affected map[string]bool
	singles  []workflowListRow
	graph    *workflowRows
}

// Stage and origin membership are sufficient for the public summary. Do not
// retain event-level details, nor re-fetch them after a matching list read.
func (idx *WorkflowTimelineIndex) summary(ctx context.Context) (workflow.Summary, error) {
	summary := workflow.Summarize(nil)
	for i := range idx.rows {
		if i%256 == 0 && ctx.Err() != nil {
			return workflow.Summary{}, ctx.Err()
		}
		row := &idx.rows[i]
		entry := row.item.Entry
		if entry == "unknown" {
			summary.UnknownFragments++
			continue
		}
		summary.Entries[entry]++
		counts := summary.ObservedStages[entry]
		if counts == nil {
			counts = map[string]int{}
			summary.ObservedStages[entry] = counts
		}
		for bit, name := range listStages {
			if row.observed&(1<<bit) != 0 {
				counts[name]++
			}
		}
	}
	return summary, nil
}

func (c *workflowTimelineCache) readProjection(ctx context.Context, tx *sql.Tx, generation int64, authority *Store) (timelineRead, error) {
	prior := c.current.Load()
	if prior != nil {
		ids := c.changes.between(prior.generation, generation)
		if len(ids) > 0 {
			// Include the old connected task before resolving the current graph.
			// A deleted handoff can otherwise strand a retained destination.
			for i := range prior.rows {
				members := prior.rows[i].members
				if slices.ContainsFunc(members, func(id string) bool { return ids[id] }) {
					for _, id := range members {
						ids[id] = true
					}
				}
			}
			if len(ids) <= timelineMaxChanges {
				data, err := readAffected(ctx, tx, ids, authority)
				if err != nil {
					return timelineRead{}, err
				}
				for id := range data.missing {
					ids[id] = true
				}
				if len(ids) <= timelineMaxChanges && coveredTimelineComponents(prior, ids) {
					return timelineRead{prior: prior, affected: ids, graph: data}, nil
				}
			}
		}
	}
	return coldTimeline(ctx, tx, authority)
}

func coveredTimelineComponents(prior *WorkflowTimelineIndex, ids map[string]bool) bool {
	for i := range prior.rows {
		members := prior.rows[i].members
		if len(members) < 2 {
			continue
		}
		selected := ids[members[0]]
		for _, id := range members[1:] {
			if ids[id] != selected {
				return false
			}
		}
	}
	return true
}

func readAffected(ctx context.Context, tx *sql.Tx, ids map[string]bool, authority *Store) (*workflowRows, error) {
	encoded, err := json.Marshal(slices.Collect(maps.Keys(ids)))
	if err != nil {
		return nil, err
	}
	return readWorkflowRows(ctx, tx, string(encoded), false, true, authority)
}

func (r timelineRead) project(ctx context.Context, generation int64) (*WorkflowTimelineIndex, error) {
	rows := r.graph
	result, err := projectTimeline(ctx, workflow.BuildForTimeline(rows.events, rows.edges, rows.missing), generation)
	if err != nil {
		return nil, err
	}
	switch {
	case r.prior != nil:
		patch := result.rows
		result.incremental = true
		result.rows = make([]workflowListRow, 0, len(r.prior.rows)+len(patch))
		for i := range r.prior.rows {
			if i%256 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			row := &r.prior.rows[i]
			if r.affected[row.item.Session] {
				continue
			}
			for len(patch) > 0 && timelineLess(patch[0], *row) < 0 {
				result.rows = append(result.rows, patch[0])
				patch = patch[1:]
			}
			result.rows = append(result.rows, *row)
		}
		result.rows = append(result.rows, patch...)
	case len(r.singles) > 0:
		result.rows = append(r.singles, result.rows...)
		result.reprojected = len(result.rows)
		slices.SortFunc(result.rows, timelineLess)
	default:
		return result, nil
	}
	result.rebuildVersions()
	return result, ctx.Err()
}

// Simple standalone opens need no evidence aggregation. Any relation,
// alert, non-entry action, duplicate candidate or possible retention
// gap is handled by the same graph interpreter used for investigations.
func coldTimeline(ctx context.Context, tx *sql.Tx, authority *Store) (timelineRead, error) {
	singles, complex, err := timelineSingles(ctx, tx)
	if err != nil {
		return timelineRead{}, err
	}
	var data *workflowRows
	switch {
	case len(complex) > timelineMaxChanges:
		singles = nil
		data, err = readWorkflowRows(ctx, tx, "", false, true, authority)
	case len(complex) > 0:
		data, err = readAffected(ctx, tx, complex, authority)
	default:
		data = &workflowRows{}
	}
	return timelineRead{singles: singles, graph: data}, err
}

func timelineSingles(ctx context.Context, tx *sql.Tx) ([]workflowListRow, map[string]bool, error) {
	complex := map[string]bool{}
	risks := map[string]string{}
	links, err := tx.QueryContext(ctx, `SELECT a.session_id,'' FROM alerts a
 WHERE EXISTS(SELECT 1 FROM events INDEXED BY events_workflow_candidates WHERE session_id=a.session_id AND (`+workflowEvidenceCandidates+`))
 UNION ALL SELECT e.session_id,'' FROM workflow_handoffs h CROSS JOIN events e ON e.id IN (h.origin_event,h.redeemed_event)
 UNION ALL SELECT s.id,'' FROM ssh_lifecycle l CROSS JOIN ssh_connections c ON c.id=l.connection_id
 CROSS JOIN sessions s ON s.sensor_id=c.sensor_id AND s.session_key=c.session_key WHERE l.stage='closed'
 UNION ALL SELECT e.session_id,r.decision FROM events e INDEXED BY events_workflow_candidates CROSS JOIN event_risk r ON r.event_id=e.id
 WHERE (`+qualifiedWorkflowPredicate(workflowEvidenceCandidates, "e.")+`)`)
	if err != nil {
		return nil, nil, err
	}
	defer links.Close()
	var id, decision string
	for links.Next() {
		if err := links.Scan(&id, &decision); err != nil {
			return nil, nil, err
		}
		// Keep only the scalar risk level for isolated opens. Duplicate
		// candidates take the graph path, including cross-session max risk.
		if decision != "" && len(risks) < 16384 {
			risk, err := DecodeRisk(decision)
			if err == nil && risk != nil && (risk.Level == "low" || risk.Level == "medium" || risk.Level == "high" || risk.Level == "unknown") {
				risks[id] = risk.Level
				continue
			}
		}
		complex[id] = true
		if len(complex) > timelineMaxChanges {
			return nil, complex, links.Close()
		}
	}
	if err := links.Err(); err != nil {
		return nil, nil, err
	}
	if err := links.Close(); err != nil {
		return nil, nil, err
	}
	// The existing transactional session counter is only an allocation hint.
	// Neither a sparse history nor a very large site should preallocate an
	// unbounded list. Defer the larger reservation until enough roots are seen.
	var capacity int
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE((SELECT total FROM center_counts WHERE kind='total' AND name='sessions'),0)").Scan(&capacity); err != nil {
		return nil, nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT e.session_id,e.created,
 CASE WHEN e.target=? AND s.steps<=1 AND s.transport IN ('http','ssh') THEN s.transport ELSE '' END,
 e.signals,`+timelineReplyVersion+` FROM events e INDEXED BY events_workflow_candidates
 JOIN sessions s ON s.id=e.session_id WHERE (`+qualifiedWorkflowPredicate(workflowEvidenceCandidates, "e.")+`)
 ORDER BY e.session_id`, job.Open)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var singles []workflowListRow
	known := map[string]uint32{}
	var stamp float64
	var transport, signals string
	var version sql.NullString
	for rows.Next() {
		if err := rows.Scan(&id, &stamp, &transport, &signals, &version); err != nil {
			return nil, nil, err
		}
		if complex[id] {
			continue
		}
		if len(singles) > 0 && singles[len(singles)-1].item.Session == id {
			singles = singles[:len(singles)-1]
			transport = ""
		}
		bits, ok := known[signals]
		if transport != "" && !ok {
			var tags []string
			if err := json.Unmarshal([]byte(signals), &tags); err != nil {
				return nil, nil, err
			}
			if !slices.Contains(tags, job.SSHJoined) && !slices.Contains(tags, job.MCPJoined) &&
				!slices.Contains(tags, job.EntryDisplay) && !slices.Contains(tags, job.EntryUnsampled) {
				for _, stage := range workflow.EventStages(workflow.Event{Action: job.Open, Signals: tags}) {
					if i := slices.Index(listStages, stage); i >= 0 {
						bits |= 1 << i
					}
				}
			}
			if len(known) < 128 {
				known[signals] = bits
			}
		}
		if transport == "" || bits == 0 {
			complex[id] = true
			if len(complex) > timelineMaxChanges {
				return nil, complex, rows.Close()
			}
			continue
		}
		v := version.String
		if !version.Valid {
			v = "unknown"
		} else if v == "" {
			v = "job-v1"
		}
		if len(singles) == 1024 && cap(singles) < min(16384, capacity) {
			singles = slices.Grow(singles, min(16384, capacity)-len(singles))
		}
		risk := risks[id]
		if risk == "" {
			risk = "unknown"
		}
		singles = append(singles, workflowListRow{item: WorkflowListItem{Session: id, Last: stamp, Entry: transport, Version: v, Risk: risk}, observed: bits})
	}
	return singles, complex, rows.Err()
}
