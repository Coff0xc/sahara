package decoyjournal

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

var (
	ErrMigrationSourceNotFull = errors.New("AI journal must be full before capacity migration")
	ErrMigrationCapacity      = errors.New("new AI journal capacity must exceed the current capacity")
)

// MigrateCapacity creates a separately verified journal with a larger hard
// capacity. It never edits or removes the source and refuses to replace an
// existing destination. Requiring a full source prevents a concurrent writer
// from adding an event after the migration snapshot and before operator cutover.
// Operators should still stop the writer before running this offline command.
func MigrateCapacity(ctx context.Context, sourcePath, destinationPath, encodedKey string, newCapacity int) error {
	if strings.TrimSpace(sourcePath) == "" || strings.TrimSpace(destinationPath) == "" ||
		newCapacity < 1 || newCapacity > 10_000_000 {
		return ErrConfiguration
	}
	sourceAbs, err := filepath.Abs(sourcePath)
	if err != nil {
		return ErrConfiguration
	}
	destinationAbs, err := filepath.Abs(destinationPath)
	if err != nil || filepath.Clean(sourceAbs) == filepath.Clean(destinationAbs) {
		return ErrConfiguration
	}
	parent := filepath.Dir(destinationAbs)
	if info, err := os.Stat(parent); err != nil || !info.IsDir() {
		return ErrStorage
	}
	if _, err := os.Lstat(destinationAbs); err == nil {
		return ErrStorage
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrStorage
	}

	source, err := ReadOnly(sourceAbs, encodedKey)
	if err != nil {
		return err
	}
	defer source.Close()
	stats, err := source.Stats(ctx)
	if err != nil {
		return err
	}
	if stats.Events != stats.Capacity {
		return ErrMigrationSourceNotFull
	}
	if newCapacity <= stats.Capacity {
		return ErrMigrationCapacity
	}

	if privatefile.CheckDatabase(destinationAbs) != nil {
		return ErrStorage
	}
	stageDir, err := privatefile.MkdirTemp(parent, ".ai-journal-migrate-")
	if err != nil {
		return ErrStorage
	}
	if err := os.Chmod(stageDir, 0o700); err != nil {
		_ = os.RemoveAll(stageDir)
		return ErrStorage
	}
	defer os.RemoveAll(stageDir)
	snapshotPath := filepath.Join(stageDir, "source.db")
	if err := source.Backup(ctx, snapshotPath); err != nil {
		return err
	}
	snapshot, err := ReadOnly(snapshotPath, encodedKey)
	if err != nil {
		return err
	}
	defer snapshot.Close()
	verified, err := snapshot.Verify(ctx)
	if err != nil {
		return err
	}
	snapshotStats, err := snapshot.Stats(ctx)
	if err != nil {
		return err
	}
	if verified != snapshotStats.Events || snapshotStats.Events != snapshotStats.Capacity ||
		snapshotStats.Capacity != stats.Capacity {
		return ErrIntegrity
	}

	candidatePath := filepath.Join(stageDir, "expanded.db")
	candidate, err := Open(candidatePath, encodedKey, newCapacity)
	if err != nil {
		return err
	}
	if err := copyJournalRows(ctx, snapshot, candidate); err != nil {
		_ = candidate.Close()
		return err
	}
	if err := candidate.Close(); err != nil {
		return err
	}
	if err := syncJournalFile(candidatePath); err != nil {
		return err
	}

	check, err := ReadOnly(candidatePath, encodedKey)
	if err != nil {
		return err
	}
	verified, verifyErr := check.Verify(ctx)
	checkStats, statsErr := check.Stats(ctx)
	compareErr := compareJournalRows(ctx, snapshot, check)
	closeErr := check.Close()
	if verifyErr != nil {
		return verifyErr
	}
	if statsErr != nil {
		return statsErr
	}
	if compareErr != nil {
		return compareErr
	}
	if closeErr != nil {
		return closeErr
	}
	if verified != snapshotStats.Events || checkStats.Events != snapshotStats.Events ||
		checkStats.Capacity != newCapacity || checkStats.Remaining != newCapacity-snapshotStats.Events {
		return ErrIntegrity
	}

	if err := syncJournalDirectory(stageDir); err != nil {
		return err
	}
	// A hard link installs the already-synced file atomically and fails if a
	// competing process created the destination after the initial Lstat.
	if err := os.Link(candidatePath, destinationAbs); err != nil {
		return fmt.Errorf("install expanded AI journal without overwrite: %w", err)
	}
	if err := syncJournalDirectory(parent); err != nil {
		return fmt.Errorf("expanded AI journal was installed and verified at the destination, but the parent directory sync failed; inspect the destination before retrying: %w", err)
	}
	return nil
}

type journalRow struct {
	seq           int64
	eventID       string
	scenarioID    string
	revision      int
	placementID   string
	credentialID  string
	operation     string
	occurredAt    string
	receivedAt    string
	contentSHA256 string
	sealed        string
}

const journalRowColumns = `seq,event_id,scenario_id,scenario_revision,placement_id,credential_id,operation,occurred_at,received_at,content_sha256,sealed`

func scanJournalRow(rows *sql.Rows) (journalRow, error) {
	var row journalRow
	err := rows.Scan(&row.seq, &row.eventID, &row.scenarioID, &row.revision, &row.placementID,
		&row.credentialID, &row.operation, &row.occurredAt, &row.receivedAt, &row.contentSHA256, &row.sealed)
	return row, err
}

func copyJournalRows(ctx context.Context, source, destination *Journal) error {
	readTx, err := source.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return storageError(ctx)
	}
	defer readTx.Rollback()
	writeTx, err := destination.db.BeginTx(ctx, nil)
	if err != nil {
		return storageError(ctx)
	}
	defer writeTx.Rollback()
	rows, err := readTx.QueryContext(ctx, `SELECT `+journalRowColumns+` FROM journal_events ORDER BY seq`)
	if err != nil {
		return storageError(ctx)
	}
	var maxSequence int64
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		row, err := scanJournalRow(rows)
		if err != nil {
			_ = rows.Close()
			return storageError(ctx)
		}
		if row.seq <= 0 {
			_ = rows.Close()
			return ErrIntegrity
		}
		if row.seq > maxSequence {
			maxSequence = row.seq
		}
		if _, err := writeTx.ExecContext(ctx, `INSERT INTO journal_events(`+journalRowColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
			row.seq, row.eventID, row.scenarioID, row.revision, row.placementID, row.credentialID, row.operation,
			row.occurredAt, row.receivedAt, row.contentSHA256, row.sealed); err != nil {
			_ = rows.Close()
			return storageError(ctx)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return storageError(ctx)
	}
	var sourceSequence int64
	if err := readTx.QueryRowContext(ctx, "SELECT seq FROM sqlite_sequence WHERE name='journal_events'").Scan(&sourceSequence); err != nil || sourceSequence < maxSequence {
		return ErrIntegrity
	}
	result, err := writeTx.ExecContext(ctx, "UPDATE sqlite_sequence SET seq=? WHERE name='journal_events'", sourceSequence)
	if err != nil {
		return storageError(ctx)
	}
	changed, err := result.RowsAffected()
	if err != nil || changed != 1 {
		return ErrIntegrity
	}
	if err := writeTx.Commit(); err != nil {
		return storageError(ctx)
	}
	if err := readTx.Commit(); err != nil {
		return storageError(ctx)
	}
	return nil
}

func compareJournalRows(ctx context.Context, left, right *Journal) error {
	leftTx, err := left.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return storageError(ctx)
	}
	defer leftTx.Rollback()
	rightTx, err := right.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return storageError(ctx)
	}
	defer rightTx.Rollback()
	leftRows, err := leftTx.QueryContext(ctx, `SELECT `+journalRowColumns+` FROM journal_events ORDER BY seq`)
	if err != nil {
		return storageError(ctx)
	}
	defer leftRows.Close()
	rightRows, err := rightTx.QueryContext(ctx, `SELECT `+journalRowColumns+` FROM journal_events ORDER BY seq`)
	if err != nil {
		return storageError(ctx)
	}
	defer rightRows.Close()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		leftNext, rightNext := leftRows.Next(), rightRows.Next()
		if leftNext != rightNext {
			return ErrIntegrity
		}
		if !leftNext {
			if err := errors.Join(leftRows.Err(), leftRows.Close(), rightRows.Err(), rightRows.Close()); err != nil {
				return storageError(ctx)
			}
			var leftSequence, rightSequence int64
			if err := leftTx.QueryRowContext(ctx, "SELECT seq FROM sqlite_sequence WHERE name='journal_events'").Scan(&leftSequence); err != nil {
				return ErrIntegrity
			}
			if err := rightTx.QueryRowContext(ctx, "SELECT seq FROM sqlite_sequence WHERE name='journal_events'").Scan(&rightSequence); err != nil || leftSequence != rightSequence {
				return ErrIntegrity
			}
			return nil
		}
		leftRow, err := scanJournalRow(leftRows)
		if err != nil {
			return storageError(ctx)
		}
		rightRow, err := scanJournalRow(rightRows)
		if err != nil {
			return storageError(ctx)
		}
		if leftRow != rightRow {
			return ErrIntegrity
		}
	}
}

func syncJournalFile(path string) error {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return ErrStorage
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return ErrStorage
	}
	if err := file.Close(); err != nil {
		return ErrStorage
	}
	return nil
}

func syncJournalDirectory(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	directory, err := os.Open(path)
	if err != nil {
		return ErrStorage
	}
	err = directory.Sync()
	closeErr := directory.Close()
	if err != nil || closeErr != nil {
		return ErrStorage
	}
	return nil
}
