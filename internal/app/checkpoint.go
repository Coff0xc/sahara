package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/store"
	"net/url"
	"path/filepath"
)

// Open the source without initialization or migrations. A wrong state
// directory must never turn an empty database into a successful backup.
func snapshotControl(ctx context.Context, cfg config.Config, target string) error {
	path := filepath.Join(cfg.StateDir, "control.db")
	if _, err := privatefile.StatRegular(path); err != nil {
		return fmt.Errorf("existing private control database required: %w", err)
	}
	if err := privatefile.CheckDatabase(path); err != nil {
		return err
	}
	quiet, err := guardQuietPrevious(ctx, path)
	if err != nil {
		return err
	}
	options := url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(5000)", "trusted_schema(OFF)"}}
	if quiet != nil {
		defer quiet.release()
		options.Set("immutable", "1")
	}
	dsn, err := sqliteutil.DSN(path, options)
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version < 1 || version > store.SchemaVersion {
		return errors.New("unreadable or unsupported control schema")
	}
	source := store.Store{DB: db}
	if quiet != nil {
		return quiet.backup(ctx, &source, target)
	}
	return source.Backup(ctx, target)
}
