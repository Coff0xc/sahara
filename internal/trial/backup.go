package trial

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
)

const maxTrialBackupBytes = 8 << 30

// Backup creates a consistent SQLite snapshot in a private staging directory
// and verifies authenticated metadata, every accepted signature and receipt,
// and every sealed report before installing it at the destination.
func (value *Controller) Backup(ctx context.Context, destination string) error {
	if strings.TrimSpace(destination) == "" {
		return errors.New("trial backup destination is required")
	}
	target, err := filepath.Abs(destination)
	if err != nil {
		return err
	}
	source, err := filepath.Abs(value.path)
	if err != nil {
		return err
	}
	if filepath.Clean(target) == filepath.Clean(source) {
		return errors.New("trial backup destination must differ from the live ledger")
	}
	if _, err := os.Lstat(target); err == nil {
		return errors.New("trial backup destination already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(target)
	if err := privatefile.MkdirAll(parent); err != nil {
		return err
	}
	stageDirectory, err := privatefile.MkdirTemp(parent, ".trial-backup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stageDirectory)
	staged := filepath.Join(stageDirectory, "snapshot.db")
	if err := vacuumInto(ctx, value.db, staged); err != nil {
		return err
	}
	if info, err := os.Stat(staged); err != nil {
		return err
	} else if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maxTrialBackupBytes {
		return errors.New("trial backup snapshot is not a regular non-empty database under 8 GiB")
	}
	if err := os.Chmod(staged, 0o600); err != nil {
		return err
	}
	if err := validateTrialBackup(ctx, staged, value.auditKey); err != nil {
		return err
	}
	if err := os.Link(staged, target); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errors.New("trial backup destination appeared while the snapshot was being prepared")
		}
		return err
	}
	if err := os.RemoveAll(stageDirectory); err != nil {
		return err
	}
	if err := syncTrialDirectory(parent); err != nil {
		return err
	}
	return nil
}

// RestoreController validates a trial backup and atomically installs it only
// when the destination state directory has no existing trial ledger.
func RestoreController(ctx context.Context, source, stateDir string, auditKey []byte) (string, error) {
	if strings.TrimSpace(source) == "" || strings.TrimSpace(stateDir) == "" || len(auditKey) < 32 {
		return "", errors.New("trial backup source, state directory, and audit key are required")
	}
	sourcePath, err := filepath.Abs(source)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(sourcePath)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maxTrialBackupBytes {
		return "", errors.New("trial backup must be a regular non-empty database under 8 GiB")
	}
	directory, err := filepath.Abs(stateDir)
	if err != nil {
		return "", err
	}
	createdDirectory := false
	if _, err := os.Stat(directory); errors.Is(err, os.ErrNotExist) {
		createdDirectory = true
	} else if err != nil {
		return "", err
	}
	if err := privatefile.MkdirAll(directory); err != nil {
		return "", err
	}
	if createdDirectory {
		if err := os.Chmod(directory, 0o700); err != nil {
			return "", err
		}
	}
	target := filepath.Join(directory, "trials.db")
	if err := privatefile.CheckDatabase(target); err != nil {
		return "", err
	}
	if filepath.Clean(sourcePath) == filepath.Clean(target) {
		return "", errors.New("trial backup source and restored ledger must differ")
	}
	if _, err := os.Lstat(target); err == nil {
		return "", errors.New("restored trial ledger already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := inspectTrialDatabase(ctx, sourcePath); err != nil {
		return "", err
	}
	stageDirectory, err := privatefile.MkdirTemp(directory, ".trial-restore-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stageDirectory)
	temporaryPath := filepath.Join(stageDirectory, "trials.db")
	sourceDatabase, err := openTrialDatabase(ctx, sourcePath, true)
	if err != nil {
		return "", err
	}
	err = vacuumInto(ctx, sourceDatabase, temporaryPath)
	closeErr := sourceDatabase.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	if err := os.Chmod(temporaryPath, 0o600); err != nil {
		return "", err
	}
	if err := validateTrialBackup(ctx, temporaryPath, auditKey); err != nil {
		return "", err
	}
	if err := os.Link(temporaryPath, target); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", errors.New("restored trial ledger appeared while restore was staging")
		}
		return "", err
	}
	if err := os.RemoveAll(stageDirectory); err != nil {
		return "", err
	}
	if err := syncTrialDirectory(directory); err != nil {
		return "", err
	}
	return target, nil
}

func validateTrialBackup(ctx context.Context, path string, auditKey []byte) error {
	controller, err := OpenController(ctx, path, auditKey)
	if err != nil {
		return fmt.Errorf("open trial backup: %w", err)
	}
	verifyErr := controller.VerifyLedger(ctx)
	closeErr := controller.Close()
	_ = os.Remove(path + "-wal")
	_ = os.Remove(path + "-shm")
	if verifyErr != nil {
		return verifyErr
	}
	return closeErr
}

// VerifySnapshot checks a stopped, immutable site copy without opening a
// writer, migrating its schema or creating journal sidecars.
func VerifySnapshot(ctx context.Context, db *sql.DB, auditKey []byte) error {
	if err := checkTrialSchema(ctx, db); err != nil {
		return err
	}
	c := Controller{db: db, auditKey: auditKey}
	return c.VerifyLedger(ctx)
}

func inspectTrialDatabase(ctx context.Context, path string) error {
	database, err := openTrialDatabase(ctx, path, true)
	if err != nil {
		return err
	}
	defer database.Close()
	return checkTrialSchema(ctx, database)
}

func checkTrialSchema(ctx context.Context, database *sql.DB) error {
	var integrity string
	if err := database.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return errors.New("trial backup integrity check failed")
	}
	var version int
	if err := database.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version != controllerSchemaVersion {
		return errors.New("trial backup schema is not supported by this release")
	}
	return nil
}

func openTrialDatabase(ctx context.Context, path string, readOnly bool) (*sql.DB, error) {
	query := url.Values{}
	query.Add("_pragma", "busy_timeout(5000)")
	if readOnly {
		query.Set("mode", "ro")
	} else {
		query.Add("_pragma", "foreign_keys(ON)")
		query.Add("_pragma", "journal_mode(WAL)")
		query.Add("_pragma", "synchronous(FULL)")
	}
	dsn, err := sqliteutil.DSN(path, query)
	if err != nil {
		return nil, err
	}
	database, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	database.SetMaxOpenConns(1)
	if err := database.PingContext(ctx); err != nil {
		database.Close()
		return nil, err
	}
	return database, nil
}

func vacuumInto(ctx context.Context, database *sql.DB, destination string) error {
	escaped := strings.ReplaceAll(filepath.ToSlash(destination), "'", "''")
	if _, err := database.ExecContext(ctx, "VACUUM INTO '"+escaped+"'"); err != nil {
		return fmt.Errorf("stage trial database: %w", err)
	}
	return nil
}

func syncTrialDirectory(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	defer directory.Close()
	if err := directory.Sync(); err != nil && !strings.Contains(strings.ToLower(err.Error()), "invalid argument") {
		return err
	}
	return nil
}
