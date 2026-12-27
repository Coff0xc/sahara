package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

// A managed local site can be upgraded as a unit. Refuse a silent migration
// of its control role, even when addressed through --state-dir. This guard
// also applies to operator tools which do not open a control writer.
func checkLocalControlSchema(ctx context.Context, state string) error {
	dir, err := filepath.Abs(state)
	if err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Base(dir), "control") {
		return nil
	}
	marker := filepath.Join(filepath.Dir(dir), "site.json")
	if _, err := privatefile.StatRegular(marker); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := requireSiteActive(filepath.Dir(dir)); err != nil {
		return err
	}
	path := filepath.Join(dir, "control.db")
	if _, err := privatefile.StatRegular(path); err != nil {
		return errors.New("managed control database missing or not private")
	}
	version, err := controlBaseVersion(ctx, path)
	if err != nil {
		return errors.New("cannot read managed control database version; stop all roles and check the site with doctor")
	}
	return managedVersionError(version)
}

// Never create sidecars while checking the baseline. Opening a writer
// additionally requires the WAL-aware check in checkWriterSchema.
func controlBaseVersion(ctx context.Context, path string) (int, error) {
	db, err := snapshotDatabase(path)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var version int
	err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version)
	return version, err
}

func managedVersionError(version int) error {
	if version == 22 && store.SchemaVersion == 23 {
		return errors.New("managed site uses schema 22; stop all roles and run site-upgrade into a new directory before starting schema 23")
	}
	if version != store.SchemaVersion {
		return errors.New("managed site needs a compatible control database; use the matching release or a verified backup")
	}
	return nil
}
