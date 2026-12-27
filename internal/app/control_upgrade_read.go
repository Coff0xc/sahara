package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

// A read-only SQLite connection can still create a WAL/SHM pair, which
// would prevent a later control-upgrade. Use immutable reads only for a
// quiet predecessor with an exclusive profile lease. Never ignore a WAL,
// even an empty one. Online readers retain normal SQLite snapshot semantics.
type quietControlRead struct {
	source  retentionInput
	release func()
}

func guardQuietPrevious(ctx context.Context, path string) (*quietControlRead, error) {
	dir := filepath.Dir(path)
	if !standaloneQuiet(path) {
		return nil, nil
	}
	if profile, err := privatefile.StatRegular(filepath.Join(dir, ".env")); err != nil || profile.Size() <= 0 || profile.Size() > 64<<10 {
		return nil, nil
	}
	if info, err := privatefile.StatRegular(path); err != nil || info.Size() > maxRetentionDatabase {
		return nil, nil // Outside control-upgrade's limit. Keep normal read behavior.
	}
	if version, err := controlBaseVersion(ctx, path); err != nil || version != previousSiteSchema {
		return nil, nil
	}
	release, err := controlProfileLease(dir, true)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			release()
		}
	}()
	if !standaloneQuiet(path) {
		return nil, errControlUpgradeBusy
	}
	db, err := snapshotDatabase(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var paired, version int
	if db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version) != nil || version != previousSiteSchema {
		return nil, errSnapshotChanged
	}
	if db.QueryRowContext(ctx, "SELECT count(*) FROM recovery_pair").Scan(&paired) != nil || paired != 0 {
		return nil, nil // Historical variants and paired stores use their normal read path.
	}
	source, err := readRetentionInput(ctx, path, maxRetentionDatabase)
	if err != nil || !standaloneQuiet(path) {
		return nil, errSnapshotChanged
	}
	keep = true
	return &quietControlRead{source: source, release: release}, nil
}

func (r *quietControlRead) unchanged(ctx context.Context) bool {
	return standaloneQuiet(r.source.path) && r.source.unchanged(ctx) && standaloneQuiet(r.source.path)
}

// Do not publish an offline backup if an older, non-cooperating writer
// changed the main file or created any SQLite companions during the read.
func (r *quietControlRead) backup(ctx context.Context, source *store.Store, target string) error {
	if _, err := os.Lstat(target); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(target)
	if err := privatefile.MkdirAll(parent); err != nil {
		return err
	}
	stage, err := privatefile.MkdirTemp(parent, ".sahara-quiet-backup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	copy := filepath.Join(stage, "snapshot.db")
	if err := source.Backup(ctx, copy); err != nil {
		return err
	}
	if !r.unchanged(ctx) {
		return errSnapshotChanged
	}
	return privatefile.Publish(copy, target)
}
