package store

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/Coff0xc/sahara/internal/workflow"
)

// The revision is transactional, so rollbacks, maintenance and other writers
// cannot leave readers with a newer result than their SQLite read snapshot.
// The summary, the timeline projection and its pages share this revision.
// Full task details are always reconstructed from the requested snapshot.
func migrateWorkflowSummary(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS workflow_revision(
 id INTEGER PRIMARY KEY CHECK(id=1), generation INTEGER NOT NULL);
 INSERT OR IGNORE INTO workflow_revision VALUES(1,0);`); err != nil {
		return err
	}
	bump := func(table, op, when string) error {
		timing := "AFTER"
		if table == "events" && op == "INSERT" {
			// REPLACE may silently delete both an ID and a (session,seq)
			// conflict without running DELETE triggers. Look at the previous
			// candidate set before either disappears. A rolled-back insert
			// also rolls back this revision, including for external writers.
			timing = "BEFORE"
			when += " OR " + workflowEventIDConflict
		} else if table == "event_risk" && op == "INSERT" {
			// Explicit rowid replacement can move a risk from a workflow
			// event to a noncandidate without firing a DELETE trigger.
			timing = "BEFORE"
			when += " OR NEW.rowid IN (SELECT rowid FROM event_risk)"
		}
		stmt := fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS refresh_%s_%s %s %s ON %s %s
 BEGIN UPDATE workflow_revision SET generation=generation+1 WHERE id=1; END`, table, strings.Fields(op)[0], timing, op, table, when)
		_, err := tx.ExecContext(ctx, stmt)
		return err
	}
	// Replace the old event triggers when migrating databases that only
	// cached summary counts. Even an ordinary event can change a gap.
	if _, err := tx.ExecContext(ctx, `DROP TRIGGER IF EXISTS refresh_events_INSERT;
 DROP TRIGGER IF EXISTS refresh_events_DELETE;
 DROP TRIGGER IF EXISTS refresh_event_risk_INSERT;`); err != nil {
		return err
	}
	inTimeline := func(session string) string {
		return "EXISTS(SELECT 1 FROM events INDEXED BY events_workflow_candidates WHERE session_id=" + session + " AND (" + workflowEvidenceCandidates + "))"
	}
	for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
		for _, table := range []string{"alerts", "workflow_handoffs", "workflow_handoff_revocations", "ssh_lifecycle", "ssh_connections"} {
			if err := bump(table, op, ""); err != nil {
				return err
			}
		}
		when, riskWhen := "", ""
		if op != "UPDATE" {
			prefix := "NEW."
			if op == "DELETE" {
				prefix = "OLD."
			}
			when = "WHEN " + qualifiedWorkflowPredicate(workflowEvidenceCandidates, prefix) + " OR " + inTimeline(prefix+"session_id")
			riskWhen = "WHEN EXISTS(SELECT 1 FROM events WHERE id=" + prefix + "event_id AND (" + workflowEvidenceCandidates + "))"
		}
		if err := bump("event_risk", op, riskWhen); err != nil {
			return err
		}
		if err := bump("events", op, when); err != nil {
			return err
		}
	}
	if err := bump("sessions", "UPDATE OF transport,sensor_id,session_key,id", ""); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "CREATE TRIGGER IF NOT EXISTS refresh_timeline_steps AFTER UPDATE OF steps ON sessions WHEN NEW.steps<>OLD.steps AND "+inTimeline("NEW.id")+
		" BEGIN UPDATE workflow_revision SET generation=generation+1 WHERE id=1; END")
	return err
}

type summaryCache struct {
	timeline workflowTimelineCache
	init     sync.Once
	refresh  chan struct{}
	current  atomic.Pointer[summarySnapshot]
}
type summarySnapshot struct {
	generation int64
	value      workflow.Summary
}

func (cached *summarySnapshot) clone() workflow.Summary {
	result := cached.value
	result.Entries = maps.Clone(result.Entries)
	result.ObservedStages = maps.Clone(result.ObservedStages)
	for k, v := range result.ObservedStages {
		result.ObservedStages[k] = maps.Clone(v)
	}
	return result
}

func (s *Store) WorkflowSummary(ctx context.Context) (workflow.Summary, error) {
	const revision = "SELECT generation FROM workflow_revision WHERE id=1"
	cache := &s.summary
	var generation int64
	if err := s.DB.QueryRowContext(ctx, revision).Scan(&generation); err != nil {
		return workflow.Summary{}, err
	}
	if cached := cache.current.Load(); cached != nil && cached.generation == generation {
		return cached.clone(), nil
	}
	if idx := cache.timeline.current.Load(); idx != nil && idx.generation == generation {
		value, err := idx.summary(ctx)
		if err != nil {
			return workflow.Summary{}, err
		}
		selected := &summarySnapshot{generation: generation, value: value}
		cache.current.Store(selected)
		return selected.clone(), nil
	}

	cache.init.Do(func() { cache.refresh = make(chan struct{}, 1) })
	select {
	case cache.refresh <- struct{}{}:
		defer func() { <-cache.refresh }()
	case <-ctx.Done():
		return workflow.Summary{}, ctx.Err()
	}

	var selected *summarySnapshot
	var rows *workflowRows
	err := s.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, revision).Scan(&generation); err != nil {
			return err
		}
		if cached := cache.current.Load(); cached != nil && cached.generation == generation {
			selected = cached
			return nil
		}
		var err error
		rows, err = readWorkflowRows(ctx, tx, "", false, false, s)
		return err
	})
	if err != nil {
		return workflow.Summary{}, err
	}
	if selected == nil {
		// The graph owns the captured data. Interpret it without keeping the
		// database reader open, as the timeline projection does.
		if err := ctx.Err(); err != nil {
			return workflow.Summary{}, err
		}
		tasks := workflow.Build(rows.events, rows.edges, rows.missing)
		selected = &summarySnapshot{generation: generation, value: workflow.Summarize(tasks)}
		if err := ctx.Err(); err != nil {
			return workflow.Summary{}, err
		}
	}
	cache.current.Store(selected)
	return selected.clone(), nil
}
