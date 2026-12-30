package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Coff0xc/sahara/internal/model"
)

var ErrControlAuthority = errors.New("current control database is missing or has invalid authoritative state; verify and restore from an independently approved backup")

// These durable authorities were already initialized by the original
// schema 23 release. Later additive and derived tables, including legacy
// decoy publication and hit-outcome metadata, have their own compatible
// migration paths. A current database must never recreate a missing core
// authority through CREATE TABLE IF NOT EXISTS.
var controlAuthorityTables = []string{
	"sessions", "events", "requests", "policy", "audit", "budget", "sensors", "nodes", "node_policies",
	"event_evidence", "alerts", "containment", "agent_baselines", "agent_events", "scenario_deployments",
	"scenario_assignments", "recovery_pair", "node_evidence_key_history", "ssh_connections", "ssh_lifecycle",
	"workflow_handoffs", "investigation_cases", "investigation_case_reviews", "investigation_case_advisories",
	"investigation_case_advisory_events", "investigation_case_advisory_evidence", "investigation_case_advisory_reviews",
	"investigation_case_assignments", "investigation_case_assignment_history", "evidence_access_requests",
	"connectors", "notification_events", "notification_deliveries", "decoys", "decoy_locators", "decoy_hits",
	"siem_stream", "siem_offsets",
}

// VerifyControlAuthority reads the current core table layout and the global
// policy in one SQL read snapshot. The caller must have checked
// the schema version; use the legacy migration path for earlier versions.
func VerifyControlAuthority(ctx context.Context, db *sql.DB) error {
	args := make([]any, len(controlAuthorityTables))
	for i, table := range controlAuthorityTables {
		args[i] = table
	}
	parameters := strings.TrimSuffix(strings.Repeat("?,", len(args)), ",")
	var tables, policies int
	var raw sql.NullString
	err := db.QueryRowContext(ctx, `SELECT
 (SELECT COUNT(*) FROM sqlite_schema WHERE type='table' AND name IN (`+parameters+`)),
 (SELECT COUNT(*) FROM policy), (SELECT value FROM policy WHERE id=1)`, args...).Scan(&tables, &policies, &raw)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrControlAuthority
	}
	if tables != len(controlAuthorityTables) || policies != 1 || !raw.Valid {
		return ErrControlAuthority
	}
	var policy model.Policy
	if json.Unmarshal([]byte(raw.String), &policy) != nil || policy.Version < 1 || policy.SamplePercent < 0 || policy.SamplePercent > 100 ||
		(policy.Mode != "observe" && policy.Mode != "adaptive" && policy.Mode != "paused") || !model.ValidNarrativeProfile(policy.NarrativeProfile) {
		return ErrControlAuthority
	}
	return nil
}
