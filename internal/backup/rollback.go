package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/store"
)

// Schema 15 is the last tested pre-counter release. Its schema comes from
// the site's own pre-upgrade checkpoint. The archived native snapshot remains
// authoritative for fields and tables not understood by the earlier binary.
func ExportSchema15(ctx context.Context, baseline, snapshot, output, key string, verify func(context.Context, *sql.DB, string) error) error {
	if baseline == "" || snapshot == "" || output == "" || len(key) < 32 {
		return errors.New("baseline, final snapshot, new output and original audit key required")
	}
	dir := filepath.Dir(output)
	stage, err := privatefile.MkdirTemp(dir, ".rollback-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	path := filepath.Join(stage, "control.db")
	oldURI, err := sqliteutil.DSN(baseline, url.Values{"mode": {"ro"}, "_pragma": {"trusted_schema(OFF)"}})
	if err != nil {
		return err
	}
	old, err := sql.Open("sqlite", oldURI)
	if err != nil {
		return err
	}
	defer old.Close()
	if _, err = old.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
		return err
	}
	if err = os.Chmod(path, 0600); err != nil {
		return err
	}
	uri, err := sqliteutil.DSN(path, url.Values{"mode": {"rw"}, "_pragma": {"trusted_schema(OFF)", "synchronous(FULL)", "foreign_keys(OFF)"}})
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	var version int
	var safe bool
	if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != 15 {
		return errors.New("expected a schema 15 baseline")
	}
	if err = db.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM sqlite_schema WHERE type IN ('trigger','view') OR sql LIKE 'CREATE VIRTUAL TABLE%')`).Scan(&safe); err != nil || !safe {
		return errors.New("unsupported rollback baseline")
	}
	base := &store.Store{DB: db, AuditKey: []byte(key)}
	if valid, err := base.VerifyAudit(ctx); err != nil || !valid {
		return errors.New("baseline audit did not verify")
	}
	currentURI, err := sqliteutil.DSN(snapshot, url.Values{"mode": {"ro"}, "_pragma": {"trusted_schema(OFF)"}})
	if err != nil {
		return err
	}
	current, err := sql.Open("sqlite", currentURI)
	if err != nil {
		return err
	}
	defer current.Close()
	// Freeze a single source image for verification and projection.
	frozen := filepath.Join(stage, "source.db")
	if _, err = current.ExecContext(ctx, "VACUUM INTO ?", frozen); err != nil {
		return err
	}
	frozenURI, err := sqliteutil.DSN(frozen, url.Values{"mode": {"ro"}, "_pragma": {"trusted_schema(OFF)"}})
	if err != nil {
		return err
	}
	source, err := sql.Open("sqlite", frozenURI)
	if err != nil {
		return err
	}
	defer source.Close()
	if err = verify(ctx, source, key); err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, "ATTACH DATABASE ? AS latest", frozenURI); err != nil {
		return err
	}
	if err = projectSharedTables(ctx, db); err != nil {
		return err
	}
	if valid, err := base.VerifyAudit(ctx); err != nil || !valid {
		return errors.New("projected audit did not verify")
	}
	var integrity string
	if err = db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		return errors.New("rollback integrity check failed")
	}
	if err = db.Close(); err != nil {
		return err
	}
	if err = os.Link(path, output); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func projectSharedTables(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var safe bool
	// Require a nonempty common authenticated history and no unresolved
	// deliveries whose grouping or rate limits would be lost on downgrade.
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM main.audit)
 AND NOT EXISTS(SELECT id,hash FROM main.audit EXCEPT SELECT id,hash FROM latest.audit)
 AND NOT EXISTS(SELECT event_id,fingerprint FROM main.requests EXCEPT SELECT event_id,fingerprint FROM latest.requests)
 AND NOT EXISTS(SELECT 1 FROM latest.notification_deliveries WHERE status NOT IN ('delivered','canceled','retracted'))`).Scan(&safe)
	if err != nil {
		return err
	}
	if !safe {
		return errors.New("rollback blocked: history mismatch, missing requests, outstanding deliveries or incompatible schema")
	}
	if err := checkRollbackTables(ctx, tx); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT name FROM main.sqlite_schema WHERE type='table' AND name NOT GLOB 'sqlite_*' ORDER BY name`)
	if err != nil {
		return err
	}
	var tables []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		tables = append(tables, name)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, table := range tables {
		var fields string
		err = tx.QueryRowContext(ctx, `SELECT group_concat('"' || replace(name,'"','""') || '"',',')
 FROM pragma_table_info(?1,'main') WHERE
 (SELECT COUNT(*) FROM pragma_table_info(?1,'main'))=(SELECT COUNT(*) FROM pragma_table_info(?1,'latest'))
 AND NOT EXISTS(SELECT name,type,pk FROM pragma_table_info(?1,'main') EXCEPT SELECT name,type,pk FROM pragma_table_info(?1,'latest'))`, table).Scan(&fields)
		if err != nil {
			return fmt.Errorf("incompatible rollback table %s: %w", table, err)
		}
		name := `"` + strings.ReplaceAll(table, `"`, `""`) + `"`
		if _, err = tx.ExecContext(ctx, "DELETE FROM main."+name+"; INSERT INTO main."+name+"("+fields+") SELECT "+fields+" FROM latest."+name); err != nil {
			return err
		}
		a, b := "SELECT "+fields+" FROM main."+name, "SELECT "+fields+" FROM latest."+name
		if err = tx.QueryRowContext(ctx, "SELECT NOT EXISTS("+a+" EXCEPT "+b+") AND NOT EXISTS("+b+" EXCEPT "+a+")").Scan(&safe); err != nil || !safe {
			return fmt.Errorf("rollback verification failed for %s", table)
		}
	}
	if err = tx.QueryRowContext(ctx, "SELECT NOT EXISTS(SELECT 1 FROM pragma_foreign_key_check)").Scan(&safe); err != nil || !safe {
		return errors.New("rollback foreign key check failed")
	}
	return tx.Commit()
}

// Only derived counters and supplemental records protected by the native
// archive may be omitted. Schema 15 cannot enforce handoff revocations or
// preserve an investigation's review chain. Never silently discard either.
func checkRollbackTables(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT name FROM latest.sqlite_schema
 WHERE type='table' AND name NOT GLOB 'sqlite_*'
 EXCEPT SELECT name FROM main.sqlite_schema WHERE type='table'`)
	if err != nil {
		return err
	}
	var requireEmpty []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		switch name {
		case "ingress_batches", "center_counts", "center_event_hours", "center_overview_signals", "siem_stream", "siem_offsets",
			"notification_groups", "notification_rate", "notification_counters", "notification_latency",
			"credential_links", "credential_gaps", "recovery_pair", "workflow_revision":
		case "workflow_handoff_revocations", "investigation_cases", "investigation_case_reviews",
			"investigation_case_advisories", "investigation_case_advisory_events",
			"investigation_case_advisory_evidence", "investigation_case_advisory_reviews",
			"investigation_case_assignments", "investigation_case_assignment_history", "evidence_access_requests", "defense_regressions":
			requireEmpty = append(requireEmpty, name)
		default:
			rows.Close()
			return fmt.Errorf("rollback blocked: unrecognized source table %q", name)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, name := range requireEmpty {
		var present bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM latest."+name+")").Scan(&present); err != nil {
			return err
		}
		if present {
			return fmt.Errorf("rollback blocked: schema 15 cannot preserve records from %s", name)
		}
	}
	return nil
}
