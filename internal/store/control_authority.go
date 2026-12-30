package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

var ErrControlAuthority = errors.New("current control database is missing or has invalid authoritative state; verify and restore from an independently approved backup")
var ErrControlStreamAuthority = fmt.Errorf("%w: invalid SIEM stream continuity", ErrControlAuthority)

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

type authorityTrigger struct {
	Name  string `json:"name"`
	Table string `json:"table"`
	SQL   string `json:"sql"`
}

func authorityUUID(value sql.NullString) bool {
	id, err := uuid.Parse(value.String)
	return value.Valid && err == nil && id != uuid.Nil && id.String() == value.String
}

func authorityTriggerSQL(ddl string) string {
	// SQLite may retain the explicit main qualification used when the
	// trigger was created. Its stored tbl_name still identifies the target.
	return strings.Replace(normalizedBoundaryTrigger(ddl), " ON main.", " ON ", 1)
}

func verifyAuthorityTriggers(paired bool, tables []string, actual []authorityTrigger) bool {
	// Cursor insertion/deletion are part of the persistent stream contract.
	// Ordinary additive schema migration must never synthesize a new stream
	// or silently allow subsequent business events to lack an offset.
	expected := map[string]authorityTrigger{
		"siem_add_event":    {Table: "events", SQL: `CREATE TRIGGER siem_add_event AFTER INSERT ON events BEGIN INSERT INTO siem_offsets(kind,source_id) VALUES('interaction',NEW.id); END`},
		"siem_delete_event": {Table: "events", SQL: `CREATE TRIGGER siem_delete_event AFTER DELETE ON events BEGIN DELETE FROM siem_offsets WHERE kind='interaction' AND source_id=OLD.id; END`},
		"siem_add_close":    {Table: "ssh_lifecycle", SQL: `CREATE TRIGGER siem_add_close AFTER INSERT ON ssh_lifecycle WHEN NEW.stage='closed' BEGIN INSERT INTO siem_offsets(kind,source_id) VALUES('ssh_closed',NEW.id); END`},
		"siem_delete_close": {Table: "ssh_lifecycle", SQL: `CREATE TRIGGER siem_delete_close AFTER DELETE ON ssh_lifecycle WHEN OLD.stage='closed' BEGIN DELETE FROM siem_offsets WHERE kind='ssh_closed' AND source_id=OLD.id; END`},
	}
	if paired {
		// Attach installs these persistent guards for every mirrored table,
		// including any additive tables actually present in this historical
		// layout. The legitimate offline detach removes all of them together
		// with the pairing row, before the restored identity is renewed.
		for _, table := range tables {
			for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
				name := "protect_" + op + "_" + table
				expected[name] = authorityTrigger{Table: table, SQL: fmt.Sprintf(`CREATE TRIGGER %s BEFORE %s ON main.%s
 WHEN EXISTS(SELECT 1 FROM recovery_pair WHERE writing=0)
 BEGIN SELECT RAISE(ABORT,'protected control writer required'); END`, ident(name), op, ident(table))}
			}
		}
	}
	for _, trigger := range actual {
		want, found := expected[trigger.Name]
		if !found || want.Table != trigger.Table || authorityTriggerSQL(want.SQL) != authorityTriggerSQL(trigger.SQL) {
			return false
		}
		delete(expected, trigger.Name)
	}
	return len(expected) == 0
}

// VerifyControlAuthority reads the current core table layout, global policy,
// paired-writer guards and SIEM identity in one SQL read snapshot. The caller
// must have checked the schema version; use the legacy migration path for earlier versions.
func VerifyControlAuthority(ctx context.Context, db *sql.DB) error {
	args := make([]any, len(controlAuthorityTables))
	for i, table := range controlAuthorityTables {
		args[i] = table
	}
	parameters := strings.TrimSuffix(strings.Repeat("?,", len(args)), ",")
	var tables, policies, streams, pairs, sequences int
	var raw, streamID, pairCommit sql.NullString
	var writing sql.NullInt64
	var highWater, largestOffset int64
	var mirroredTables, triggerDocuments string
	err := db.QueryRowContext(ctx, `SELECT
 (SELECT COUNT(*) FROM sqlite_schema WHERE type='table' AND name IN (`+parameters+`)),
 (SELECT COUNT(*) FROM policy), (SELECT value FROM policy WHERE id=1),
 (SELECT COUNT(*) FROM siem_stream), (SELECT uuid FROM siem_stream WHERE id=1),
 (SELECT COUNT(*) FROM recovery_pair), (SELECT commit_id FROM recovery_pair WHERE id=1),
 (SELECT writing FROM recovery_pair WHERE id=1),
 (SELECT COUNT(*) FROM sqlite_sequence WHERE name='siem_offsets'),
 COALESCE((SELECT seq FROM sqlite_sequence WHERE name='siem_offsets'),0),
 COALESCE((SELECT MAX(sequence) FROM siem_offsets),0),
 (SELECT json_group_array(name) FROM sqlite_schema WHERE type='table' AND name NOT GLOB 'sqlite_*' AND name<>'recovery_pair'),
 (SELECT json_group_array(json_object('name',name,'table',tbl_name,'sql',sql)) FROM sqlite_schema WHERE type='trigger'
   AND (name GLOB 'protect_*' OR name IN ('siem_add_event','siem_delete_event','siem_add_close','siem_delete_close')))`, args...).Scan(
		&tables, &policies, &raw, &streams, &streamID, &pairs, &pairCommit, &writing,
		&sequences, &highWater, &largestOffset, &mirroredTables, &triggerDocuments)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrControlAuthority
	}
	if tables != len(controlAuthorityTables) || policies != 1 || !raw.Valid || pairs > 1 ||
		pairs == 1 && (!authorityUUID(pairCommit) || !writing.Valid || writing.Int64 != 0) {
		return ErrControlAuthority
	}
	if streams != 1 || !authorityUUID(streamID) || sequences > 1 || highWater < 0 || largestOffset < 0 || highWater < largestOffset {
		return ErrControlStreamAuthority
	}
	var policy model.Policy
	if json.Unmarshal([]byte(raw.String), &policy) != nil || policy.Version < 1 || policy.SamplePercent < 0 || policy.SamplePercent > 100 ||
		(policy.Mode != "observe" && policy.Mode != "adaptive" && policy.Mode != "paused") || !model.ValidNarrativeProfile(policy.NarrativeProfile) {
		return ErrControlAuthority
	}
	var mirrored []string
	var triggers []authorityTrigger
	if json.Unmarshal([]byte(mirroredTables), &mirrored) != nil || json.Unmarshal([]byte(triggerDocuments), &triggers) != nil || !verifyAuthorityTriggers(pairs == 1, mirrored, triggers) {
		return ErrControlAuthority
	}
	if _, err := regionalActivityLayout(ctx, db); err != nil {
		return ErrControlAuthority
	}
	return nil
}
