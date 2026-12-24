package store

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"strings"
	"sync"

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
			when = "WHEN " + strings.NewReplacer("target IN", prefix+"target IN", "instr(signals,", "instr("+prefix+"signals,").Replace(workflowEvidenceCandidates)
		}
		if err := bump("events", op, when); err != nil {
			return err
		}
	}
	return bump("sessions", "UPDATE OF transport,sensor_id,session_key,id", "")
}

type summaryCache struct {
	sync.Mutex
	generation int64
	value      workflow.Summary
}

func (cached *summaryCache) clone() workflow.Summary {
	result := cached.value
	result.Entries = maps.Clone(result.Entries)
	result.ObservedStages = maps.Clone(result.ObservedStages)
	for k, v := range result.ObservedStages {
		result.ObservedStages[k] = maps.Clone(v)
	}
	return result
}

func (s *Store) WorkflowSummary(ctx context.Context) (workflow.Summary, error) {
	cached := &s.summary
	cached.Lock()
	defer cached.Unlock()
	var generation int64
	var summary workflow.Summary
	err := s.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "SELECT generation FROM workflow_revision WHERE id=1").Scan(&generation); err != nil {
			return err
		}
		if cached.generation == generation && cached.value.Entries != nil {
			return nil
		}
		tasks, err := WorkflowTasksTx(ctx, tx, "")
		if err != nil {
			return err
		}
		summary = workflow.Summarize(tasks)
		return nil
	})
	if err != nil {
		return workflow.Summary{}, err
	}
	if summary.Entries != nil {
		cached.generation, cached.value = generation, summary
	}
	return cached.clone(), nil
}
