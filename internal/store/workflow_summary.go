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
// Only Summary is cached. Retention gaps, identities, risk and full task
// details are always reconstructed from the requested snapshot.
func migrateWorkflowSummary(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS workflow_revision(
 id INTEGER PRIMARY KEY CHECK(id=1), generation INTEGER NOT NULL);
 INSERT OR IGNORE INTO workflow_revision VALUES(1,0);`); err != nil {
		return err
	}
	bump := func(table, op, when string) error {
		stmt := fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS refresh_%s_%s AFTER %s ON %s %s
 BEGIN UPDATE workflow_revision SET generation=generation+1 WHERE id=1; END`, table, strings.Fields(op)[0], op, table, when)
		_, err := tx.ExecContext(ctx, stmt)
		return err
	}
	for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
		for _, table := range []string{"alerts", "workflow_handoffs", "ssh_lifecycle", "ssh_connections"} {
			if err := bump(table, op, ""); err != nil {
				return err
			}
		}
		when := ""
		if op != "UPDATE" {
			prefix := "NEW."
			if op == "DELETE" {
				prefix = "OLD."
			}
			when = "WHEN " + qualifiedWorkflowPredicate(workflowEvidenceCandidates, prefix)
		}
		if err := bump("events", op, when); err != nil {
			return err
		}
	}
	return bump("sessions", "UPDATE OF transport,sensor_id,session_key,id", "")
}

type summaryCache struct {
	init    sync.Once
	refresh chan struct{}
	current atomic.Pointer[summarySnapshot]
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

	cache.init.Do(func() { cache.refresh = make(chan struct{}, 1) })
	select {
	case cache.refresh <- struct{}{}:
		defer func() { <-cache.refresh }()
	case <-ctx.Done():
		return workflow.Summary{}, ctx.Err()
	}

	var selected *summarySnapshot
	err := s.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, revision).Scan(&generation); err != nil {
			return err
		}
		if cached := cache.current.Load(); cached != nil && cached.generation == generation {
			selected = cached
			return nil
		}
		tasks, err := workflowTasks(ctx, tx, "", false)
		if err != nil {
			return err
		}
		selected = &summarySnapshot{generation: generation, value: workflow.Summarize(tasks)}
		return nil
	})
	if err != nil {
		return workflow.Summary{}, err
	}
	cache.current.Store(selected)
	return selected.clone(), nil
}
