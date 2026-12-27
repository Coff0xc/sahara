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
	expiredEvents     = "created<?1 AND session_id NOT IN " + heldSessions
	expiredDeliveries = `updated<?1 AND status IN ('delivered','canceled','retracted') AND id NOT IN
 (SELECT retraction_of FROM notification_deliveries WHERE retraction_of<>'' AND status NOT IN ('delivered','canceled','retracted'))`
)

func rulesAt(at time.Time, days int) []retentionRule {
	cutoff := []any{model.Epoch(at) - float64(days*86400)}
	protected := []any{cutoff[0], at.Unix()}
	return []retentionRule{
		{"evidence_access_requests", "expires<=?", []any{at.Unix()}},
		{"events", expiredEvents, protected},
		{"agent_events", "created<?1 AND id NOT IN " + heldAgent, protected},
		{"ssh_lifecycle", "created<?1 AND connection_id NOT IN " + heldSSH, protected},
		{"ssh_connections", "NOT EXISTS (SELECT 1 FROM ssh_lifecycle l WHERE l.connection_id=ssh_connections.id) AND id NOT IN " + heldSSH, protected},
		{"sessions", "last_seen<?1 AND id NOT IN " + heldSessions, protected},
		{"budget", "day<?", []any{at.UTC().AddDate(0, 0, -2).Format(time.DateOnly)}},
		{"notification_deliveries", expiredDeliveries, cutoff},
		{"notification_events", "created<? AND id NOT IN (SELECT event_id FROM notification_deliveries)", cutoff},
	}
}

func deleteExpired(ctx context.Context, tx *sql.Tx, at time.Time, days int) (map[string]int64, error) {
	counts := map[string]int64{}
	for _, r := range rulesAt(at, days) {
		res, err := tx.ExecContext(ctx, "DELETE FROM "+r.table+" WHERE "+r.predicate, r.args...)
		if err != nil {
			return nil, err
		}
		counts[r.table], err = res.RowsAffected()
		if err != nil {
			return nil, err
		}
	}
	return counts, nil
}

type retentionReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

var errRetention = errors.New("retention selection changed, is inconsistent or cannot be verified")

// RetentionPlan uses the same frozen cutoff as the ensuing transaction.
// Project child rows that disappear earlier in the ordered maintenance pass.
func RetentionPlan(ctx context.Context, db retentionReader, at time.Time, days int) (map[string]int64, error) {
	if days < 1 || days > 365 || at.IsZero() {
		return nil, errRetention
	}
	cutoff := model.Epoch(at) - float64(days*86400)
	var overlap int
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM events e JOIN sessions s ON s.id=e.session_id WHERE s.last_seen<?1 AND e.created>=?1)", cutoff).Scan(&overlap); err != nil || overlap != 0 {
		return nil, errRetention
	}
	counts := map[string]int64{}
	rules := append(rulesAt(at, days), retentionRule{"event_evidence", "event_id IN (SELECT id FROM events WHERE " + expiredEvents + ")", []any{cutoff, at.Unix()}})
	for _, r := range rules {
		switch r.table {
		case "ssh_connections":
			r.predicate = "NOT EXISTS (SELECT 1 FROM ssh_lifecycle l WHERE l.connection_id=ssh_connections.id AND l.created>=?1) AND id NOT IN " + heldSSH
		case "notification_events":
			r.predicate = "created<?1 AND id NOT IN (SELECT event_id FROM notification_deliveries WHERE NOT (" + expiredDeliveries + "))"
		}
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
	removed, err := deleteExpired(ctx, tx, at, days)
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
