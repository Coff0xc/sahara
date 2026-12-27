package decoyjournal

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"filippo.io/age"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

// RestoreTransfer populates only a new staging journal. The caller must
// independently compare it to the full archive before exclusive publication.
func RestoreTransfer(ctx context.Context, in io.Reader, key string, identity *age.ScryptIdentity, path string, capacity int) (Inventory, error) {
	var empty Inventory
	if privatefile.CheckDirectory(filepath.Dir(path)) != nil {
		return empty, ErrStorage
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			return empty, ErrStorage
		}
	}
	transfer, err := openTransfer(ctx, in, key, identity)
	if err != nil {
		return empty, err
	}
	h := transfer.header
	if capacity == 0 {
		capacity = h.Capacity
	}
	if capacity < h.Capacity || capacity > MaxCapacity {
		return empty, ErrMigrationCapacity
	}
	candidate, err := open(path, key, capacity, false, true)
	if err != nil {
		return empty, err
	}
	defer candidate.Close()
	tx, err := candidate.db.BeginTx(ctx, nil)
	if err != nil {
		return empty, storageError(ctx)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "UPDATE journal_meta SET key_check=? WHERE id=1", h.KeyCheck); err != nil {
		return empty, storageError(ctx)
	}
	insert, err := tx.PrepareContext(ctx, `INSERT INTO journal_events(`+journalRowColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return empty, storageError(ctx)
	}
	defer insert.Close()
	if err = transfer.each(ctx, func(row transferRow) error {
		if _, err := insert.ExecContext(ctx, row.Seq, row.EventID, row.ScenarioID, row.Revision, row.Placement, row.Credential, row.Operation, row.Occurred, row.Received, row.Digest, row.Sealed); err != nil {
			return storageError(ctx)
		}
		return nil
	}); err != nil {
		return empty, err
	}
	if insert.Close() != nil || tx.Commit() != nil {
		return empty, storageError(ctx)
	}
	// Ensure the new main file alone is sufficient for the next startup.
	var busy, pages, done int
	if candidate.db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &pages, &done) != nil || busy != 0 || pages != done || candidate.Close() != nil {
		return empty, storageError(ctx)
	}
	if err = syncJournalFile(path); err != nil {
		return empty, err
	}
	if err = syncJournalDirectory(filepath.Dir(path)); err != nil {
		return empty, err
	}
	return h.Inventory, ctx.Err()
}
