package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestSchema13UpgradeReopenAndRestore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "control.db")
	key := strings.Repeat("a", 32)
	current, err := Open(ctx, path, key)
	if err != nil {
		t.Fatal(err)
	}
	// Reconstruct a schema-13 database and retain a signed audit record
	// before making a pre-upgrade backup.
	if _, err := current.DB.Exec("DROP TABLE event_risk; DROP TABLE alert_risk; PRAGMA user_version=13;"); err != nil {
		t.Fatal(err)
	}
	if err := current.Write(ctx, func(tx *sql.Tx) error {
		return current.Audit(ctx, tx, "synthetic_before_upgrade", map[string]any{"schema": 13})
	}); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(dir, "before.db")
	if err := current.Backup(ctx, backup); err != nil {
		t.Fatal(err)
	}
	if err := current.Close(); err != nil {
		t.Fatal(err)
	}
	for _, database := range []string{path, path, backup} {
		opened, err := Open(ctx, database, key)
		if err != nil {
			t.Fatal(err)
		}
		defer opened.Close()
		var version, count int
		if err := opened.DB.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != SchemaVersion {
			t.Fatalf("schema = %d, error = %v", version, err)
		}
		if err := opened.DB.QueryRow("SELECT count(*) FROM alert_risk").Scan(&count); err != nil || count != 0 {
			t.Fatalf("new handoffs = %d, error = %v", count, err)
		}
		valid, err := opened.VerifyAudit(ctx)
		entries, readErr := opened.AuditEntries(ctx)
		if !valid || err != nil || readErr != nil || len(entries) != 1 || entries[0]["action"] != "synthetic_before_upgrade" {
			t.Fatalf("retained audit = %v, valid = %v, errors = %v / %v", entries, valid, err, readErr)
		}
		if err := opened.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
