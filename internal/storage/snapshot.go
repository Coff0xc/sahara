package storage

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

// Never ask SQLite to open a source WAL, lock its SHM, or recover a hot
// rollback journal. A changed file set invalidates the whole measurement.
func (d *Domain) unchanged() bool {
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		original := d.files[suffix]
		current, err := privatefile.StatRegular(d.path + suffix)
		if original == nil {
			if !errors.Is(err, os.ErrNotExist) {
				return false
			}
			continue
		}
		if err != nil || !os.SameFile(current, original) || current.Size() != original.Size() || !current.ModTime().Equal(original.ModTime()) {
			return false
		}
	}
	return true
}

func copySnapshot(ctx context.Context, source, dest string, expected os.FileInfo) error {
	src, err := os.Open(source)
	if err != nil {
		return err
	}
	defer src.Close()
	if info, err := src.Stat(); err != nil || !os.SameFile(info, expected) {
		return ErrUnsafe
	}
	dst, err := privatefile.CreateExclusive(dest)
	if err != nil {
		return err
	}
	defer dst.Close()
	for left := expected.Size(); left > 0; {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := io.CopyN(dst, src, min(left, 1<<20))
		if err != nil {
			return err
		}
		left -= n
	}
	return dst.Close()
}

func (d *Domain) query(ctx context.Context, cfg config.Config, known bool, now time.Time, opts Options) (result *Statistics, status string) {
	main := d.files[""]
	if main == nil || main.Size() == 0 {
		return nil, "missing_or_empty_database"
	}
	if d.files["-journal"] != nil || (d.files["-shm"] != nil && d.files["-wal"] == nil) {
		return nil, "unclean_sidecars"
	}
	if !d.unchanged() {
		return nil, "source_changed"
	}
	options := url.Values{"mode": {"ro"}, "_pragma": {"query_only(ON)", "trusted_schema(OFF)", "temp_store(MEMORY)"}}
	path := d.path
	if d.WAL > 0 {
		limit := opts.MaxSnapshotBytes
		if main.Size() > limit || d.WAL > limit-main.Size() {
			return nil, "snapshot_limit"
		}
		temp, err := filepath.EvalSymlinks(os.TempDir())
		if err != nil || !filepath.IsAbs(temp) || inside(opts.Root, temp) || (opts.BackupDir != "" && inside(opts.BackupDir, temp)) {
			return nil, "snapshot_unavailable"
		}
		dir, err := privatefile.MkdirTemp(temp, "sahara-storage-")
		if err != nil {
			return nil, "snapshot_unavailable"
		}
		defer func() {
			if os.RemoveAll(dir) != nil {
				result, status = nil, "snapshot_cleanup_failed"
			}
		}()
		free, err := freeBytes(dir)
		if err != nil || free-main.Size()-d.WAL < 64<<20 {
			return nil, "snapshot_space_low"
		}
		path = filepath.Join(dir, "sample.db")
		for _, suffix := range []string{"", "-wal"} {
			if err := copySnapshot(ctx, d.path+suffix, path+suffix, d.files[suffix]); err != nil {
				return nil, "snapshot_unavailable"
			}
		}
		if !d.unchanged() {
			return nil, "source_changed"
		}
	} else {
		options.Set("immutable", "1")
	}
	dsn, err := sqliteutil.DSN(path, options)
	if err != nil {
		return nil, "unreadable_database"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, "unreadable_database"
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	queryCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	result, err = collect(queryCtx, db, d.Kind, cfg, known, now)
	if !d.unchanged() {
		return nil, "source_changed"
	}
	if errors.Is(err, errVersion) {
		return nil, "unsupported_schema"
	}
	if err != nil {
		return nil, "unreadable_database"
	}
	return result, "ok"
}
