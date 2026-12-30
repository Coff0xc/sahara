package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"maps"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
)

type retentionRule struct {
	table, predicate string
	args             []any
}

// Keep the requested object and its encrypted rows together while a
// decision or read is still possible. The AI evidence store is independent.
const (
	heldSessions      = `(SELECT object_id FROM evidence_access_requests WHERE state IN ('pending','approved') AND expires>?2 AND resource IN ('session','source'))`
	heldSSH           = `(SELECT object_id FROM evidence_access_requests WHERE state IN ('pending','approved') AND expires>?2 AND resource='ssh')`
	heldAgent         = `(SELECT object_id FROM evidence_access_requests WHERE state IN ('pending','approved') AND expires>?2 AND resource='agent')`
	expiredDeliveries = `updated<?1 AND status IN ('delivered','canceled','retracted') AND id NOT IN
 (SELECT retraction_of FROM notification_deliveries WHERE retraction_of<>'' AND status NOT IN ('delivered','canceled','retracted'))`
)

func rulesAt(ctx context.Context, db retentionReader, at time.Time, days int, preview bool) ([]retentionRule, error) {
	var enabled bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='enterprise_holds')").Scan(&enabled); err != nil {
		return nil, err
	}
	// Never treat a missing, previously used hold table as an empty one.
	if !enabled {
		var missing bool
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM audit WHERE action='enterprise_hold_set')").Scan(&missing); err != nil || missing {
			return nil, errRetention
		}
	}
	guard := func(base, kind string) string {
		if !enabled {
			return base
		}
		return base[:len(base)-1] + " UNION ALL SELECT object_id FROM enterprise_holds WHERE expires>?2 AND resource='" + kind + "')"
	}
	sessions, ssh, agents := guard(heldSessions, "session"), guard(heldSSH, "ssh"), guard(heldAgent, "agent")
	expiredEvents := "created<?1 AND session_id NOT IN " + sessions
	unlinked := "NOT EXISTS (SELECT 1 FROM ssh_lifecycle l WHERE l.connection_id=ssh_connections.id) AND id NOT IN " + ssh
	undelivered := "created<? AND id NOT IN (SELECT event_id FROM notification_deliveries)"
	if preview {
		unlinked = "NOT EXISTS (SELECT 1 FROM ssh_lifecycle l WHERE l.connection_id=ssh_connections.id AND l.created>=?1) AND id NOT IN " + ssh
		undelivered = "created<?1 AND id NOT IN (SELECT event_id FROM notification_deliveries WHERE NOT (" + expiredDeliveries + "))"
	}
	cutoff := []any{model.Epoch(at) - float64(days*86400)}
	protected := []any{cutoff[0], at.Unix()}
	rules := []retentionRule{
		{"evidence_access_requests", "expires<=?", []any{at.Unix()}},
		{"events", expiredEvents, protected},
		{"agent_events", "created<?1 AND id NOT IN " + agents, protected},
		{"ssh_lifecycle", "created<?1 AND connection_id NOT IN " + ssh, protected},
		{"ssh_connections", unlinked, protected},
		{"sessions", "last_seen<?1 AND id NOT IN " + sessions, protected},
		{"budget", "day<?", []any{at.UTC().AddDate(0, 0, -2).Format(time.DateOnly)}},
		{"notification_deliveries", expiredDeliveries, cutoff},
		{"notification_events", undelivered, cutoff},
	}
	if preview {
		rules = append(rules, retentionRule{"event_evidence", "event_id IN (SELECT id FROM events WHERE " + expiredEvents + ")", protected})
	}
	if present, err := hasSwarmReadJournal(ctx, db); err != nil {
		return nil, err
	} else if present {
		// Count and remove matching results before their originals cascade.
		// The same deletion trigger updates missing exactly once either way.
		rules = append([]retentionRule{{"swarm_read_results", "event_id IN (SELECT id FROM events WHERE " + expiredEvents + ")", protected}}, rules...)
	}
	if enabled {
		rules = append(rules, retentionRule{"enterprise_holds", "expires<=?", []any{at.Unix()}})
	}
	if exists, err := hasInvestigations(ctx, db); err != nil {
		return nil, err
	} else if exists {
		// Purge a whole closed history only when both events were already
		// removed by an earlier pass. Preview and execution see the same set.
		rules = append([]retentionRule{{"workflow_investigation_revisions", `
 (origin_event,generation) IN (
 SELECT i.origin_event,i.generation FROM workflow_investigation_revisions i
 WHERE i.status='review' AND i.recorded_at<?
 AND NOT EXISTS (SELECT 1 FROM workflow_investigation_revisions prior JOIN events e ON e.id=prior.origin_event OR e.id=prior.destination_event
 WHERE prior.origin_event=i.origin_event AND prior.generation=i.generation))`, cutoff}}, rules...)
	}
	return rules, nil
}

func (s *Store) deleteExpired(ctx context.Context, tx *sql.Tx, at time.Time, days int) (map[string]int64, error) {
	if err := validateRetentionSelection(ctx, tx, at, days); err != nil {
		return nil, err
	}
	if err := s.verifyRetentionEvidenceHolds(ctx, tx, at); err != nil {
		return nil, errors.Join(errRetention, err)
	}
	counts := map[string]int64{}
	rules, err := rulesAt(ctx, tx, at, days, false)
	if err != nil {
		return nil, err
	}
	for _, r := range rules {
		var retired []investigationRetirementGroup
		if r.table == "workflow_investigation_revisions" {
			retired, err = s.prepareInvestigationRetirements(ctx, tx, r.predicate, r.args, at, days)
			if err != nil {
				return nil, err
			}
		}
		res, err := tx.ExecContext(ctx, "DELETE FROM "+r.table+" WHERE "+r.predicate, r.args...)
		if err != nil {
			return nil, err
		}
		counts[r.table], err = res.RowsAffected()
		if err != nil {
			return nil, err
		}
		if r.table == "workflow_investigation_revisions" {
			if err := verifyInvestigationRetirements(ctx, tx, retired, counts[r.table]); err != nil {
				return nil, err
			}
		}
	}
	return counts, s.reconcileInvestigations(ctx, tx, "", model.Epoch(at))
}

type retentionReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

var errRetention = errors.New("retention selection changed, is inconsistent or cannot be verified")

// Before any deletion, verify that an expired parent cannot cascade into a
// retained event. The same guard serves online retention and the independent
// archive preview. Start from expired sessions using sessions_recent, then
// examine their events through the existing per-session unique index.
func validateRetentionSelection(ctx context.Context, db retentionReader, at time.Time, days int) error {
	if days < 1 || days > 365 || at.IsZero() {
		return errRetention
	}
	cutoff := model.Epoch(at) - float64(days*86400)
	var overlap int
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sessions s WHERE s.last_seen<?1
 AND EXISTS(SELECT 1 FROM events e WHERE e.session_id=s.id AND e.created>=?1))`, cutoff).Scan(&overlap); err != nil || overlap != 0 {
		return errRetention
	}
	return nil
}

// RetentionPlan uses the same frozen cutoff as the ensuing transaction.
// Project child rows that disappear earlier in the ordered maintenance pass.
func RetentionPlan(ctx context.Context, db retentionReader, at time.Time, days int) (map[string]int64, error) {
	if err := validateRetentionSelection(ctx, db, at, days); err != nil {
		return nil, err
	}
	counts := map[string]int64{}
	rules, err := rulesAt(ctx, db, at, days, true)
	if err != nil {
		return nil, err
	}
	for _, r := range rules {
		var n int64
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+r.table+" WHERE "+r.predicate, r.args...).Scan(&n); err != nil {
			return nil, err
		}
		counts[r.table] = n
	}
	return counts, nil
}

// PruneArchived is for the stopped-site archive workflow only. Its caller
// holds the site lease and a SQLite write transaction and has independently
// verified that the archive matches every source file.
func (s *Store) PruneArchived(ctx context.Context, tx *sql.Tx, at time.Time, days int, expected map[string]int64, digest string) (map[string]int64, error) {
	raw, err := hex.DecodeString(digest)
	if err != nil || len(raw) != 32 {
		return nil, errRetention
	}
	current, err := RetentionPlan(ctx, tx, at, days)
	if err != nil || !maps.Equal(current, expected) {
		return nil, errRetention
	}
	var before, after int64
	const query = "SELECT COUNT(*) FROM event_evidence"
	if err := tx.QueryRowContext(ctx, query).Scan(&before); err != nil {
		return nil, err
	}
	removed, err := s.deleteExpired(ctx, tx, at, days)
	if err != nil {
		return nil, err
	}
	if err := tx.QueryRowContext(ctx, query).Scan(&after); err != nil {
		return nil, err
	}
	removed["event_evidence"] = before - after
	if !maps.Equal(expected, removed) {
		return nil, errRetention
	}
	if err := s.Audit(ctx, tx, "retention_pruned", map[string]any{
		"events": removed["events"], "agent_events": removed["agent_events"], "ssh_lifecycle": removed["ssh_lifecycle"],
		"archive_sha256": digest, "removed": removed, "retention_days": days, "selection_at": at.UTC().Format(time.RFC3339Nano),
	}); err != nil {
		return nil, err
	}
	return removed, nil
}
