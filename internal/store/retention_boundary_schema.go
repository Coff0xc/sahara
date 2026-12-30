package store

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
)

type retentionBoundaryLink struct {
	parent, child, from, to string
	// Earlier explicitly selected children must be gone before the parent.
	// This also handles the notification delivery NO ACTION reference.
	prior bool
}

// In dependency order. Unrecognized inbound relationships to a planned
// table are rejected by the schema verifier before any scope is reported.
var retentionBoundaryLinks = []retentionBoundaryLink{
	{"sessions", "events", "session_id", "id", true},
	{"sessions", "alerts", "session_id", "id", false},
	{"sessions", "containment", "session_id", "id", false},
	{"events", "event_evidence", "event_id", "id", false},
	{"events", "requests", "event_id", "id", false},
	{"events", "event_risk", "event_id", "id", false},
	{"events", "event_commands", "event_id", "id", false},
	{"events", "credential_links", "event_id", "id", false},
	{"events", "workflow_handoffs", "origin_event", "id", false},
	{"events", "review_runs", "event", "id", false},
	{"events", "review_skips", "event", "id", false},
	{"events", "decoy_publication_events", "event_id", "id", false},
	{"sessions", "decoy_publication_events", "session_id", "id", false},
	{"event_evidence", "swarm_read_results", "event_id", "event_id", false},
	{"workflow_handoffs", "workflow_handoff_revocations", "origin_event", "origin_event", false},
	{"review_runs", "review_feedback", "slot,seq", "slot,seq", false},
	{"alerts", "alert_risk", "alert_id", "id", false},
	{"ssh_connections", "ssh_lifecycle", "connection_id", "id", true},
	{"notification_events", "notification_deliveries", "event_id", "id", true},
	{"notification_deliveries", "notification_groups", "delivery_id", "id", false},
}

func (l retentionBoundaryLink) action() string {
	if l.parent == "notification_events" {
		return "NO ACTION"
	}
	return "CASCADE"
}

type boundaryFK struct{ parent, child, from, to, action string }

// A key must identify a single logical row anywhere in the snapshot, even
// when only one of several otherwise identical rows meets a delete predicate.
// Legacy v23 TEXT primary keys can admit NULL in SQLite; check those indexed
// columns without materializing the retained rows.
func verifyBoundaryIdentity(ctx context.Context, tx *sql.Tx, table string, key []string) error {
	rows, err := tx.QueryContext(ctx, `SELECT name,"notnull",pk FROM pragma_table_info(?) ORDER BY pk`, table)
	if err != nil {
		return err
	}
	defer rows.Close()
	var primary, nullable []string
	for rows.Next() {
		var name string
		var notNull, pk int
		if err := rows.Scan(&name, &notNull, &pk); err != nil {
			return err
		}
		if pk != 0 {
			primary = append(primary, name)
		}
		if notNull == 0 && slices.Contains(key, name) {
			nullable = append(nullable, ident(name)+" IS NULL")
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if slices.Equal(primary, key) {
		if len(nullable) == 0 {
			return nil
		}
		var nullKey bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+ident(table)+" WHERE "+strings.Join(nullable, " OR ")+")").Scan(&nullKey); err != nil {
			return err
		}
		if !nullKey {
			return nil
		}
		return fmt.Errorf("%w: nullable identity in %s", ErrRetentionBoundary, table)
	}
	// Alternative keys (handoff origins and swarm read event IDs) must
	// have a non-partial UNIQUE index and NOT NULL columns.
	if len(nullable) == 0 {
		indices, err := tx.QueryContext(ctx, `SELECT l.name,coalesce(i.name,'')
 FROM pragma_index_list(?) l CROSS JOIN pragma_index_info(l.name) i
 WHERE l."unique"=1 AND l.partial=0 ORDER BY l.name,i.seqno`, table)
		if err != nil {
			return err
		}
		defer indices.Close()
		keys := map[string][]string{}
		for indices.Next() {
			var name, col string
			if err := indices.Scan(&name, &col); err != nil {
				return err
			}
			keys[name] = append(keys[name], col)
		}
		if err := indices.Err(); err != nil {
			return err
		}
		for _, cols := range keys {
			if slices.Equal(cols, key) {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: non-unique identity for %s", ErrRetentionBoundary, table)
}

func verifyBoundaryForeignKeys(ctx context.Context, tx *sql.Tx, tables map[string]bool) error {
	rows, err := tx.QueryContext(ctx, `SELECT s.name,p."table",p.id,p.seq,p."from",p."to",p.on_delete
 FROM sqlite_schema s CROSS JOIN pragma_foreign_key_list(s.name) p
 WHERE s.type='table' ORDER BY s.name,p.id,p.seq`)
	if err != nil {
		return err
	}
	defer rows.Close()
	expected := map[boundaryFK]bool{}
	for _, l := range retentionBoundaryLinks {
		if tables[l.child] && tables[l.parent] {
			expected[boundaryFK{l.parent, l.child, l.from, l.to, l.action()}] = true
		}
	}
	type fkID struct {
		child string
		id    int
	}
	actualLinks := map[fkID]boundaryFK{}
	for rows.Next() {
		var fk boundaryFK
		var id, seq int
		var to sql.NullString
		if err := rows.Scan(&fk.child, &fk.parent, &id, &seq, &fk.from, &to, &fk.action); err != nil {
			return err
		}
		if len(retentionBoundaryKeys[fk.parent]) == 0 {
			continue
		}
		if !to.Valid {
			return fmt.Errorf("%w: unspecified foreign key", ErrRetentionBoundary)
		}
		fk.to = to.String
		key := fkID{fk.child, id}
		if seq > 0 {
			prior, ok := actualLinks[key]
			if !ok || prior.parent != fk.parent || prior.action != fk.action {
				return fmt.Errorf("%w: composite foreign key", ErrRetentionBoundary)
			}
			fk.from = prior.from + "," + fk.from
			fk.to = prior.to + "," + fk.to
		}
		actualLinks[key] = fk
	}
	if err := rows.Err(); err != nil {
		return err
	}
	actual := map[boundaryFK]bool{}
	for _, fk := range actualLinks {
		if actual[fk] {
			return fmt.Errorf("%w: duplicate inbound foreign key", ErrRetentionBoundary)
		}
		actual[fk] = true
	}
	if !maps.Equal(actual, expected) {
		return fmt.Errorf("%w: unknown inbound foreign key layout", ErrRetentionBoundary)
	}
	return nil
}

func normalizedBoundaryTrigger(ddl string) string {
	ddl = strings.Join(strings.Fields(ddl), " ")
	ddl = strings.Replace(ddl, "CREATE TRIGGER IF NOT EXISTS ", "CREATE TRIGGER ", 1)
	return strings.TrimSuffix(ddl, ";")
}

func boundaryTriggerDDL(schema, name string) string {
	start := strings.Index(schema, "CREATE TRIGGER IF NOT EXISTS "+name+" ")
	if start < 0 {
		return ""
	}
	ddl := schema[start:]
	end := strings.Index(ddl, "END;")
	if end < 0 {
		return ""
	}
	return normalizedBoundaryTrigger(ddl[:end+3])
}

func expectedBoundaryTriggers() map[string]string {
	expected := map[string]string{
		"center_sensor_delete":         normalizedBoundaryTrigger(`CREATE TRIGGER center_sensor_delete AFTER DELETE ON sessions BEGIN UPDATE center_counts SET total=total-1 WHERE kind='sensor' AND name=OLD.sensor_id; DELETE FROM center_counts WHERE kind='sensor' AND name=OLD.sensor_id AND total=0; END`),
		"siem_delete_event":            normalizedBoundaryTrigger(`CREATE TRIGGER siem_delete_event AFTER DELETE ON events BEGIN DELETE FROM siem_offsets WHERE kind='interaction' AND source_id=OLD.id; END`),
		"siem_delete_close":            normalizedBoundaryTrigger(`CREATE TRIGGER siem_delete_close AFTER DELETE ON ssh_lifecycle WHEN OLD.stage='closed' BEGIN DELETE FROM siem_offsets WHERE kind='ssh_closed' AND source_id=OLD.id; END`),
		"credential_removed":           boundaryTriggerDDL(credentialSchema, "credential_removed"),
		"swarm_read_removed":           boundaryTriggerDDL(swarmReadSchema, "swarm_read_removed"),
		"notification_backlog_removed": boundaryTriggerDDL(notificationPolicySchema, "notification_backlog_removed"),
	}
	for _, ddl := range capacityTriggers() {
		fields := strings.Fields(ddl)
		if fields[4] == "DELETE" {
			expected[fields[2]] = normalizedBoundaryTrigger(ddl)
		}
	}
	return expected
}

func verifyBoundaryTriggers(ctx context.Context, tx *sql.Tx, tables map[string]bool) error {
	expected := expectedBoundaryTriggers()
	if !tables["swarm_read_results"] {
		delete(expected, "swarm_read_removed")
	}
	rows, err := tx.QueryContext(ctx, "SELECT name,tbl_name,sql FROM sqlite_schema WHERE type='trigger'")
	if err != nil {
		return err
	}
	defer rows.Close()
	// These tables can be written by a recognized retention trigger or
	// reconciliation. A new trigger on one of them would widen the proof.
	secondary := map[string]bool{"center_counts": true, "center_event_hours": true, "credential_gaps": true,
		"siem_offsets": true, "notification_counters": true, "swarm_read_totals": true,
		"workflow_revision": true, "audit": true, "workflow_investigation_revisions": true}
	for rows.Next() {
		var name, table, sqlText string
		if err := rows.Scan(&name, &table, &sqlText); err != nil {
			return err
		}
		if len(retentionBoundaryKeys[table]) == 0 && !secondary[table] {
			continue
		}
		ddl := normalizedBoundaryTrigger(sqlText)
		header, body, ok := strings.Cut(ddl, " BEGIN ")
		if !ok {
			return ErrRetentionBoundary
		}
		// Connection-local mirror and timeline bookkeeping are outside the
		// primary logical row scope. Persistent writer guards only reject.
		if strings.HasPrefix(name, "protect_") && body == "SELECT RAISE(ABORT,'protected control writer required'); END" {
			continue
		}
		if expectedDDL, known := expected[name]; known {
			if ddl != expectedDDL {
				return fmt.Errorf("%w: changed retention trigger %s", ErrRetentionBoundary, name)
			}
			delete(expected, name)
			continue
		}
		if name == "refresh_"+table+"_DELETE" && body == "UPDATE workflow_revision SET generation=generation+1 WHERE id=1; END" {
			continue
		}
		if secondary[table] || strings.Contains(strings.ToUpper(header), " DELETE ON ") {
			return fmt.Errorf("%w: unfamiliar retention trigger", ErrRetentionBoundary)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(expected) != 0 {
		return fmt.Errorf("%w: required retention trigger missing", ErrRetentionBoundary)
	}
	return nil
}

func verifyBoundarySchema(ctx context.Context, tx *sql.Tx) (map[string]bool, string, error) {
	var version, foreignKeys, violation int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != SchemaVersion {
		return nil, "", ErrRetentionBoundary
	}
	if err := tx.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil || foreignKeys != 1 {
		return nil, "", ErrRetentionBoundary
	}
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check)").Scan(&violation); err != nil || violation != 0 {
		return nil, "", fmt.Errorf("%w: foreign key inconsistency", ErrRetentionBoundary)
	}
	rows, err := tx.QueryContext(ctx, "SELECT type,name,tbl_name,coalesce(sql,'') FROM sqlite_schema ORDER BY type,name")
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	tables := map[string]bool{}
	var schema [][4]string
	for rows.Next() {
		var r [4]string
		if err := rows.Scan(&r[0], &r[1], &r[2], &r[3]); err != nil {
			return nil, "", err
		}
		if r[0] == "table" {
			tables[r[1]] = true
		}
		schema = append(schema, r)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	if err := rows.Close(); err != nil {
		return nil, "", err
	}
	for _, table := range slices.Sorted(maps.Keys(retentionBoundaryKeys)) {
		if tables[table] {
			if err := verifyBoundaryIdentity(ctx, tx, table, retentionBoundaryKeys[table]); err != nil {
				return nil, "", err
			}
		}
	}
	if err := verifyBoundaryForeignKeys(ctx, tx, tables); err != nil {
		return nil, "", err
	}
	if err := verifyBoundaryTriggers(ctx, tx, tables); err != nil {
		return nil, "", err
	}
	if tables["decoy_publication_events"] {
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM decoy_publication_events p
 JOIN events e ON e.id=p.event_id WHERE p.session_id<>e.session_id)`).Scan(&violation); err != nil || violation != 0 {
			return nil, "", fmt.Errorf("%w: publication session mismatch", ErrRetentionBoundary)
		}
	}
	return tables, boundaryDigest(schema), nil
}
