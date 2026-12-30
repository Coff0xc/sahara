package backup

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/store"
)

func TestRestoreValidatesAuditAndRequiresEmptyDestination(t *testing.T) {
	ctx := context.Background()
	auditKey := strings.Repeat("a", 48)
	sourceDir := t.TempDir()
	sourcePath := filepath.Join(sourceDir, "control.db")
	database, err := store.Open(ctx, sourcePath, auditKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Write(ctx, func(tx *sql.Tx) error {
		return database.Audit(ctx, tx, "fixture", map[string]any{"value": 1})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.DB.Exec(`
INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 VALUES('session','sensor','fixture','fixture','http',1,1,1,'observed',0,'unknown','[]','','','[]');
INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES('fixture','session',1,1,'root','GET','[]','observed',0,'{}')`); err != nil {
		t.Fatal(err)
	}
	original, err := database.SIEMPage(ctx, "", 0, 1)
	if err != nil || len(original.Events) != 1 {
		t.Fatalf("capture missing: %+v %v", original, err)
	}
	backupPath := filepath.Join(t.TempDir(), "backup.db")
	if err := database.Backup(ctx, backupPath); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	destination := t.TempDir()
	restoredPath, err := Restore(ctx, backupPath, destination, auditKey)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := store.Open(ctx, restoredPath, auditKey)
	if err != nil {
		t.Fatal(err)
	}
	valid, err := restored.VerifyAudit(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !valid {
		t.Fatal("restored audit chain invalid")
	}
	if _, err := restored.SIEMPage(ctx, original.StreamID, original.NextCursor, 1); !errors.Is(err, store.ErrSIEMCursor) {
		t.Fatalf("restored backup accepted the source cursor: %v", err)
	}
	page, err := restored.SIEMPage(ctx, "", 0, 1)
	if err != nil || page.StreamID == original.StreamID || len(page.Events) != 1 || page.Events[0].Event.ID != original.Events[0].Event.ID {
		t.Fatalf("restore did not keep the stable record identity: %+v %v", page, err)
	}
	_ = restored.Close()
	if _, err := Restore(ctx, backupPath, destination, auditKey); err == nil {
		t.Fatal("restore accepted a non-empty destination")
	}
}

func TestRestoreRejectsWrongAuditKeyWithoutReplacingDestination(t *testing.T) {
	ctx := context.Background()
	sourceDir := t.TempDir()
	source, err := store.Open(ctx, filepath.Join(sourceDir, "control.db"), strings.Repeat("a", 48))
	if err != nil {
		t.Fatal(err)
	}
	if err := source.Write(ctx, func(tx *sql.Tx) error {
		return source.Audit(ctx, tx, "fixture", map[string]any{"value": 1})
	}); err != nil {
		t.Fatal(err)
	}
	backupPath := filepath.Join(t.TempDir(), "backup.db")
	if err := source.Backup(ctx, backupPath); err != nil {
		t.Fatal(err)
	}
	_ = source.Close()
	destination := t.TempDir()
	if _, err := Restore(ctx, backupPath, destination, strings.Repeat("b", 48)); err == nil {
		t.Fatal("restore accepted the wrong audit key")
	}
	if _, err := os.Stat(filepath.Join(destination, "control.db")); !os.IsNotExist(err) {
		t.Fatal("failed restore installed a database")
	}
}

func TestRestoreRejectsBrokenEvidenceReferences(t *testing.T) {
	ctx := t.Context()
	key := strings.Repeat("f", 48)
	sourcePath := filepath.Join(t.TempDir(), "control.db")
	db, err := store.Open(ctx, sourcePath, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 VALUES('session','sensor','fixture','fixture','http',1,1,1,'observed',0,'unknown','[]','','','[]');
INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES('event','session',1,1,'root','GET','[]','observed',0,'{}')`); err != nil {
			return err
		}
		return db.Audit(ctx, tx, "synthetic_evidence_capture", map[string]any{"value": 1})
	}); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal("invalid fixture audit", ok, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	// Simulate a relationally incomplete offline copy in the private test
	// directory. SQLite page integrity and the signed audit remain intact,
	// but this retained event no longer has its required session.
	copyDB, err := sql.Open("sqlite", "file:"+filepath.ToSlash(sourcePath))
	if err != nil {
		t.Fatal(err)
	}
	defer copyDB.Close()
	copyDB.SetMaxOpenConns(1)
	if _, err := copyDB.ExecContext(ctx, "PRAGMA foreign_keys=OFF; DELETE FROM sessions WHERE id='session'"); err != nil {
		t.Fatal(err)
	}
	var integrity string
	var violations int
	if err := copyDB.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatal("fixture must have intact SQLite pages", integrity, err)
	}
	if err := copyDB.QueryRowContext(ctx, "SELECT count(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil || violations != 1 {
		t.Fatal("fixture must have exactly one broken evidence reference", violations, err)
	}
	if err := copyDB.Close(); err != nil {
		t.Fatal(err)
	}
	destination := t.TempDir()
	if _, err := Restore(ctx, sourcePath, destination, key); err == nil || !strings.Contains(err.Error(), "foreign key") {
		t.Fatalf("restore accepted or misclassified broken evidence references: %v", err)
	}
	if _, err := os.Stat(filepath.Join(destination, "control.db")); !os.IsNotExist(err) {
		t.Fatal("failed restore installed a database")
	}
}

func TestRestoreMigratesSchema3BackupToCurrent(t *testing.T) {
	ctx := context.Background()
	auditKey := strings.Repeat("c", 48)
	sourcePath := filepath.Join(t.TempDir(), "control.db")
	database, err := store.Open(ctx, sourcePath, auditKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Write(ctx, func(tx *sql.Tx) error {
		return database.Audit(ctx, tx, "schema3_fixture", map[string]any{"value": 3})
	}); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	legacy, err := sql.Open("sqlite", "file:"+filepath.ToSlash(sourcePath))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.ExecContext(ctx, "ALTER TABLE agent_events DROP COLUMN source_ref"); err != nil {
		legacy.Close()
		t.Fatal(err)
	}
	if _, err := legacy.ExecContext(ctx, "PRAGMA user_version=3"); err != nil {
		legacy.Close()
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	restoredPath, err := Restore(ctx, sourcePath, t.TempDir(), auditKey)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := store.Open(ctx, restoredPath, auditKey)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	var version int
	if err := restored.DB.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != store.SchemaVersion {
		t.Fatalf("restored schema version = %d, want %d", version, store.SchemaVersion)
	}
	var sourceRef string
	if err := restored.DB.QueryRowContext(ctx, `SELECT name FROM pragma_table_info('agent_events') WHERE name='source_ref'`).Scan(&sourceRef); err != nil {
		t.Fatalf("source_ref column missing after migration: %v", err)
	}
	var executionRef string
	if err := restored.DB.QueryRowContext(ctx, `SELECT name FROM pragma_table_info('agent_events') WHERE name='execution_ref'`).Scan(&executionRef); err != nil {
		t.Fatalf("execution_ref column missing after migration: %v", err)
	}
	valid, err := restored.VerifyAudit(ctx)
	if err != nil || !valid {
		t.Fatalf("audit verification after migration: valid=%v err=%v", valid, err)
	}
}

func TestConcurrentRestorePublishesOnlyOneBackup(t *testing.T) {
	ctx := context.Background()
	key := strings.Repeat("a", 48)
	source, err := store.Open(ctx, filepath.Join(t.TempDir(), "control.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	sources := make([]string, 2)
	for i := range sources {
		err := source.Write(ctx, func(tx *sql.Tx) error {
			return source.Audit(ctx, tx, "synthetic", map[string]any{"checkpoint": i})
		})
		if err != nil {
			t.Fatal(err)
		}
		sources[i] = filepath.Join(t.TempDir(), "backup.db")
		if err := source.Backup(ctx, sources[i]); err != nil {
			t.Fatal(err)
		}
	}
	destination := t.TempDir()
	start := make(chan struct{})
	type attempt struct {
		checkpoint int
		err        error
	}
	done := make(chan attempt, len(sources))
	for i, input := range sources {
		go func() {
			<-start
			_, err := Restore(ctx, input, destination, key)
			done <- attempt{i + 1, err}
		}()
	}
	close(start)
	winner := 0
	for range sources {
		result := <-done
		if result.err == nil {
			if winner != 0 {
				t.Fatal("two concurrent restores reported success")
			}
			winner = result.checkpoint
		}
	}
	if winner == 0 {
		t.Fatal("no concurrent restore published a backup")
	}
	restored, err := store.Open(ctx, filepath.Join(destination, "control.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	entries, err := restored.AuditEntries(ctx)
	if err != nil || len(entries) != winner {
		t.Fatalf("published a different backup than the winner: %d %v", len(entries), err)
	}
}

func TestUpgradePairedBackupOnlyOnStagedCopy(t *testing.T) {
	ctx := context.Background()
	key := strings.Repeat("x", 48)
	path := filepath.Join(t.TempDir(), "control.db")
	replica := filepath.Join(t.TempDir(), "replica.db")
	source, err := store.OpenWriter(ctx, path, key, replica)
	if err != nil {
		t.Fatal(err)
	}
	if err = source.Write(ctx, func(tx *sql.Tx) error {
		return source.Audit(ctx, tx, "before_upgrade", nil)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = source.DB.ExecContext(ctx, "PRAGMA user_version=19"); err != nil {
		t.Fatal(err)
	}
	if err = source.Close(); err != nil {
		t.Fatal(err)
	}
	if writer, err := store.OpenWriter(ctx, path, key, replica); !errors.Is(err, store.ErrReplica) {
		if writer != nil {
			writer.Close()
		}
		t.Fatalf("live paired upgrade was not blocked: %v", err)
	}
	destination, err := Restore(ctx, path, t.TempDir(), key)
	if err != nil {
		t.Fatal(err)
	}
	upgraded, err := store.OpenWriter(ctx, destination, key, filepath.Join(t.TempDir(), "next.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	if err = upgraded.Heartbeat(ctx, "node-http", 1); err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	var paired, version int
	if err := old.QueryRow("SELECT (SELECT count(*) FROM recovery_pair),user_version FROM pragma_user_version").Scan(&paired, &version); err != nil || paired != 1 || version != 19 {
		t.Fatalf("source changed during restore: paired=%d schema=%d err=%v", paired, version, err)
	}
}
