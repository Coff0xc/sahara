package store

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/sqliteutil"
)

func TestCurrentControlAuthorityCannotBeRegenerated(t *testing.T) {
	for _, fixture := range []struct {
		name, change, remaining string
	}{
		{"missing budget table", "DROP TABLE budget", "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='budget'"},
		{"missing event receipt table", "DROP TABLE requests", "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='requests'"},
		{"missing policy state", "DELETE FROM policy", "SELECT count(*) FROM policy"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "control.db")
			s, err := Open(t.Context(), path, strings.Repeat("c", 48))
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Write(t.Context(), func(tx *sql.Tx) error {
				return s.Audit(t.Context(), tx, "authority-fixture", map[string]any{"name": fixture.name})
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.DB.Exec(fixture.change); err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(t.Context(), path, strings.Repeat("c", 48))
			if err == nil {
				reopened.Close()
				t.Fatal("current-schema store silently regenerated lost authority")
			}
			if !errors.Is(err, ErrControlAuthority) {
				t.Fatal("current-schema refusal did not identify the missing authority", err)
			}
			dsn, err := sqliteutil.DSN(path, url.Values{"mode": {"ro"}, "immutable": {"1"}})
			if err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var remaining, audit int
			if err := db.QueryRowContext(t.Context(), fixture.remaining).Scan(&remaining); err != nil || remaining != 0 {
				t.Fatal("refused startup changed the lost authority", remaining, err)
			}
			if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM audit WHERE action='authority-fixture'").Scan(&audit); err != nil || audit != 1 {
				t.Fatal("refused startup altered the retained audit evidence", audit, err)
			}
		})
	}
}

func TestWriteTransactionsAreSerialized(t *testing.T) {
	value, err := Open(context.Background(), filepath.Join(t.TempDir(), "control.db"), strings.Repeat("d", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer value.Close()
	const workers = 32
	errs := make(chan error, workers)
	for index := 0; index < workers; index++ {
		go func(index int) {
			errs <- value.Write(context.Background(), func(tx *sql.Tx) error {
				return value.Audit(context.Background(), tx, "test", map[string]any{"index": index})
			})
		}(index)
	}
	for index := 0; index < workers; index++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	valid, err := value.VerifyAudit(context.Background())
	if err != nil || !valid {
		t.Fatalf("audit chain invalid: %v", err)
	}
}
