package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

var ErrRetentionBoundary = errors.New("retention deletion boundary cannot be verified")
var errRetentionSelectionLimit = fmt.Errorf("%w: selected identifiers exceed logical row limit", ErrRetentionBoundary)

// The proof is deliberately separate from maintenance. It reports existing
// logical primary rows, including cascades, rather than exposing their keys or
// claiming to bound physical WAL writes, replica writes or reconciliation work.
type RetentionBoundaryScope struct {
	Table  string `json:"table"`
	Rows   int    `json:"rows"`
	SHA256 string `json:"sha256"`
}

type RetentionBoundaryBatch struct {
	Rule       string                   `json:"rule"`
	DirectRows int                      `json:"direct_rows"`
	Rows       int                      `json:"rows"`
	Tables     []RetentionBoundaryScope `json:"tables"`
	SHA256     string                   `json:"sha256"`
}

type RetentionBoundaryPreview struct {
	SelectedAt           time.Time                `json:"selected_at"`
	RetentionDays        int                      `json:"retention_days"`
	MaxBatchRows         int                      `json:"max_batch_rows"`
	ArchiveRequired      bool                     `json:"archive_required"`
	Paired               bool                     `json:"paired"`
	SchemaSHA256         string                   `json:"schema_sha256"`
	Rules                []RetentionBoundaryScope `json:"rules"`
	Full                 RetentionBoundaryBatch   `json:"full"`
	Next                 *RetentionBoundaryBatch  `json:"next,omitempty"`
	InvestigationPresent bool                     `json:"investigation_present"`
	// ScopeVerified applies only to the read snapshot and pre-existing rows.
	// It is not a permit to execute a deletion or a proof that multiple
	// commits with concurrent writes have the same audit/reconciliation state.
	ScopeVerified bool `json:"scope_verified"`
}

// The standalone proof materializes identifiers only. Refuse oversized
// previews rather than exhausting memory or reporting a partial scope as exact.
const maxRetentionBoundaryRows = 1000000

// Each key is unique in the current schema. The handoff uses its unique
// origin event instead of reading the original proof into the preview.
var retentionBoundaryKeys = map[string][]string{
	"evidence_access_requests": {"id"}, "events": {"id"}, "agent_events": {"id"},
	"ssh_lifecycle": {"id"}, "ssh_connections": {"id"}, "sessions": {"id"},
	"budget": {"day", "session_id"}, "notification_deliveries": {"id"},
	"notification_events": {"id"}, "enterprise_holds": {"resource", "object_id"},
	"workflow_investigation_revisions": {"watermark"}, "event_evidence": {"event_id"},
	"swarm_read_results": {"event_id"}, "requests": {"event_id"}, "event_risk": {"event_id"},
	"event_commands": {"event_id"}, "workflow_handoffs": {"origin_event"},
	"workflow_handoff_revocations": {"origin_event"}, "credential_links": {"event_id", "credential_id", "relation"},
	"review_runs": {"slot", "seq"}, "review_skips": {"slot", "seq"}, "review_feedback": {"slot", "seq"},
	"decoy_publication_events": {"event_id", "decoy_id", "generation", "session_id"},
	"alerts":                   {"id"}, "alert_risk": {"alert_id"}, "containment": {"session_id"},
	"notification_groups": {"connector_id", "connector_version", "group_key", "window"},
	"siem_offsets":        {"sequence"}, "center_counts": {"kind", "name"},
	"center_event_hours": {"hour"}, "credential_gaps": {"credential_id"},
}

type boundaryRows map[string]map[string]bool

func (b boundaryRows) count() int {
	n := 0
	for _, keys := range b {
		n += len(keys)
	}
	return n
}

func (b boundaryRows) add(table string, keys map[string]bool) error {
	return b.addWithin(table, keys, maxRetentionBoundaryRows)
}

func (b boundaryRows) addWithin(table string, keys map[string]bool, limit int) error {
	if len(keys) == 0 {
		return nil
	}
	if b[table] == nil {
		b[table] = map[string]bool{}
	}
	count := b.count()
	for key := range keys {
		if !b[table][key] {
			if count >= limit {
				return errRetentionSelectionLimit
			}
			b[table][key] = true
			count++
		}
	}
	return nil
}

func boundaryKey(table, alias string) string {
	cols := retentionBoundaryKeys[table]
	qualified := make([]string, 0, len(cols))
	for _, col := range cols {
		qualified = append(qualified, alias+ident(col))
	}
	return "json_array(" + strings.Join(qualified, ",") + ")"
}

func queryBoundaryKeys(ctx context.Context, tx *sql.Tx, query string, args ...any) (map[string]bool, error) {
	return queryBoundaryKeysWithin(ctx, tx, maxRetentionBoundaryRows, query, args...)
}

func queryBoundaryKeysWithin(ctx context.Context, tx *sql.Tx, limit int, query string, args ...any) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := map[string]bool{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		if strings.Contains(key, "null") {
			var parts []json.RawMessage
			if json.Unmarshal([]byte(key), &parts) != nil || slices.ContainsFunc(parts, func(part json.RawMessage) bool { return string(part) == "null" }) {
				return nil, fmt.Errorf("%w: nullable row identity", ErrRetentionBoundary)
			}
		}
		if keys[key] {
			return nil, fmt.Errorf("%w: duplicate row identity", ErrRetentionBoundary)
		}
		if len(keys) >= limit {
			return nil, errRetentionSelectionLimit
		}
		keys[key] = true
	}
	return keys, rows.Err()
}

func boundaryKeyJSON(keys map[string]bool) (string, error) {
	raw, err := json.Marshal(slices.Sorted(maps.Keys(keys)))
	return string(raw), err
}

func boundaryDigest(v any) string {
	raw, _ := json.Marshal(v) // all inputs below are strings, numbers and ordered slices
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func boundaryScope(table string, keys map[string]bool) RetentionBoundaryScope {
	return RetentionBoundaryScope{Table: table, Rows: len(keys), SHA256: boundaryDigest([]any{table, slices.Sorted(maps.Keys(keys))})}
}

func boundaryBatch(rule string, direct int, rows boundaryRows) RetentionBoundaryBatch {
	scopes := make([]RetentionBoundaryScope, 0, len(rows))
	for _, table := range slices.Sorted(maps.Keys(rows)) {
		scopes = append(scopes, boundaryScope(table, rows[table]))
	}
	return RetentionBoundaryBatch{Rule: rule, DirectRows: direct, Rows: rows.count(), Tables: scopes,
		SHA256: boundaryDigest(scopes)}
}

func boundaryRuleKeys(ctx context.Context, tx *sql.Tx, r retentionRule) (map[string]bool, error) {
	if len(retentionBoundaryKeys[r.table]) == 0 {
		return nil, fmt.Errorf("%w: unknown rule table", ErrRetentionBoundary)
	}
	return queryBoundaryKeys(ctx, tx, "SELECT "+boundaryKey(r.table, "")+" FROM "+ident(r.table)+" WHERE "+r.predicate, r.args...)
}

// PreviewRetentionBoundary uses one read transaction and never invokes the
// deletion path. The full projection is the old rule order at the frozen
// time. Next is one independently bounded candidate in this snapshot; a
// subsequent candidate requires a fresh proof and hold/authority recheck.
func (s *Store) PreviewRetentionBoundary(ctx context.Context, at time.Time, days, maxRows int, archiveRequired bool) (RetentionBoundaryPreview, error) {
	p := RetentionBoundaryPreview{SelectedAt: at.UTC(), RetentionDays: days, MaxBatchRows: maxRows,
		ArchiveRequired: archiveRequired, Paired: s.paired}
	if archiveRequired || at.IsZero() || days < 1 || days > 365 || maxRows < 1 || maxRows > maxRetentionBoundaryRows {
		return p, ErrRetentionBoundary
	}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		if err := s.verifyRetentionEvidenceHolds(ctx, tx, at); err != nil {
			return errors.Join(ErrRetentionBoundary, err)
		}
		tables, fingerprint, err := verifyBoundarySchema(ctx, tx)
		if err != nil {
			return err
		}
		p.SchemaSHA256 = fingerprint
		counts, err := RetentionPlan(ctx, tx, at, days)
		if err != nil {
			return err
		}
		rules, err := rulesAt(ctx, tx, at, days, true)
		if err != nil {
			return err
		}
		full := boundaryRows{}
		expected := boundaryRows{}
		var direct int
		for _, r := range rules {
			keys, err := boundaryRuleKeys(ctx, tx, r)
			if err != nil || int64(len(keys)) != counts[r.table] {
				return fmt.Errorf("%w: rule projection %s", ErrRetentionBoundary, r.table)
			}
			p.Rules = append(p.Rules, boundaryScope(r.table, keys))
			expected[r.table] = keys
			// event_evidence is a projected cascade, not an explicit rule in
			// deleteExpired. Compare the actual inferred cascade below.
			if r.table != "event_evidence" {
				if err := full.add(r.table, keys); err != nil {
					return err
				}
				direct += len(keys)
			}
		}
		if err := expandRetentionBoundary(ctx, tx, tables, full); err != nil {
			return err
		}
		for table, keys := range expected {
			if !maps.Equal(keys, full[table]) {
				return fmt.Errorf("%w: rule and cascade disagree for %s", ErrRetentionBoundary, table)
			}
		}
		p.Full = boundaryBatch("all", direct, full)
		p.InvestigationPresent, err = hasInvestigations(ctx, tx)
		if err != nil {
			return err
		}
		p.Next, err = nextBoundaryBatch(ctx, tx, tables, at, days, maxRows, full)
		return err
	})
	p.ScopeVerified = err == nil
	return p, err
}

func nextBoundaryBatch(ctx context.Context, tx *sql.Tx, tables map[string]bool, at time.Time, days, limit int, full boundaryRows) (*RetentionBoundaryBatch, error) {
	rules, err := independentRetentionRules(ctx, tx, at, days)
	if err != nil {
		return nil, err
	}
	for _, r := range rules {
		if len(full[r.table]) == 0 {
			continue
		}
		batch, err := selectRetentionBatch(ctx, tx, tables, r, limit, limit)
		if err != nil {
			return nil, err
		}
		if batch == nil {
			continue
		}
		for t, keys := range batch.scope {
			for k := range keys {
				if !full[t][k] {
					return nil, fmt.Errorf("%w: candidate outside full scope (%s)", ErrRetentionBoundary, t)
				}
			}
		}
		result := boundaryBatch(r.table, len(batch.roots), batch.scope)
		return &result, nil
	}
	if full.count() > 0 {
		return nil, fmt.Errorf("%w: no eligible independent batch", ErrRetentionBoundary)
	}
	return nil, nil
}

func independentRetentionRules(ctx context.Context, tx *sql.Tx, at time.Time, days int) ([]retentionRule, error) {
	rules, err := rulesAt(ctx, tx, at, days, false)
	if err != nil {
		return nil, err
	}
	independent := make([]retentionRule, 0, len(rules))
	for _, r := range rules {
		// Bind read results to their event's batch. Empty-session deletion
		// prevents a parent cascade from consuming unselected normal events.
		if r.table == "swarm_read_results" {
			continue
		}
		if r.table == "sessions" {
			r.predicate += " AND NOT EXISTS (SELECT 1 FROM events WHERE session_id=sessions.id)"
		}
		independent = append(independent, r)
	}
	return independent, nil
}

type retentionSelection struct {
	rule  string
	roots map[string]bool
	scope boundaryRows
}

// Select whole roots and expand the same known cascade and trigger scope
// used by the read-only boundary proof. The live transaction independently
// selects from current eligible rows without materializing the full backlog.
func selectRetentionBatch(ctx context.Context, tx *sql.Tx, tables map[string]bool, r retentionRule, roots, limit int) (*retentionSelection, error) {
	for roots >= 1 {
		picked, err := boundaryPick(ctx, tx, r, roots, limit)
		if err == nil {
			if len(picked) == 0 {
				return nil, nil
			}
			batch := boundaryRows{r.table: picked}
			err = expandRetentionBoundaryWithin(ctx, tx, tables, batch, limit)
			if err == nil {
				return &retentionSelection{rule: r.table, roots: picked, scope: batch}, nil
			}
			// If fewer roots were eligible than requested, shrink the actual
			// selection. A grouped history can contain more rows than roots.
			roots = min(roots, len(picked))
		}
		if !errors.Is(err, errRetentionSelectionLimit) {
			return nil, err
		}
		if roots == 1 {
			return nil, fmt.Errorf("%w: atomic group exceeds row limit (%s)", ErrRetentionBoundary, r.table)
		}
		roots /= 2
	}
	return nil, nil
}

func boundaryPick(ctx context.Context, tx *sql.Tx, r retentionRule, roots, limit int) (map[string]bool, error) {
	key := boundaryKey(r.table, "")
	args := append(append([]any(nil), r.args...), roots)
	if r.table == "workflow_investigation_revisions" {
		// Limit entire (origin_event,generation) groups, never rows of a
		// history. This uses the original full-group rule for eligibility.
		return queryBoundaryKeysWithin(ctx, tx, limit, `SELECT `+key+` FROM workflow_investigation_revisions
 WHERE (origin_event,generation) IN (SELECT origin_event,generation FROM workflow_investigation_revisions
 WHERE `+r.predicate+` GROUP BY origin_event,generation ORDER BY origin_event,generation LIMIT ?)`, args...)
	}
	return queryBoundaryKeysWithin(ctx, tx, limit, "SELECT "+key+" FROM "+ident(r.table)+" WHERE "+r.predicate+" ORDER BY "+key+" LIMIT ?", args...)
}
