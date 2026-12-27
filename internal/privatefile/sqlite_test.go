package privatefile

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Coff0xc/sahara/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

func TestStateDatabaseFirstWAL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private #1", "queue.db")
	if err := EnsureStateDatabase(path); err != nil {
		t.Fatal(err)
	}
	dsn, err := sqliteutil.DSN(path, url.Values{
		"mode": {"rw"}, "_pragma": {"journal_mode(WAL)", "synchronous(FULL)"},
	})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE queue(i INTEGER)"); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if _, err := StatRegular(path + suffix); err != nil {
			t.Fatalf("first live SQLite file %q is not private: %v", suffix, err)
		}
	}
	if err := EnsureStateDatabase(path); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		other := filepath.Join(filepath.Dir(path), "orphan"+suffix+".db")
		if err := WriteExclusive(other+suffix, []byte("retain")); err != nil {
			t.Fatal(err)
		}
		if err := EnsureStateDatabase(other); err == nil {
			t.Fatal("created new database over existing sidecar")
		}
		if _, err := os.Lstat(other); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("unexpected database", err)
		}
		if runtime.GOOS != "windows" {
			if err := WriteExclusive(other, []byte("fixture")); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(other+suffix, 0644); err != nil {
				t.Fatal(err)
			}
			if err := EnsureStateDatabase(other); !errors.Is(err, errNotPrivate) {
				t.Fatal("accepted readable sidecar", err)
			}
		}
		if data, err := os.ReadFile(other + suffix); err != nil || string(data) != "retain" {
			t.Fatal("unexpected sidecar mutation")
		}
	}
}
