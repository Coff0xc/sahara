package nodes

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestPreparedNodeAuthenticationAfterLegacyMigration(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.db")
	if err := privatefile.EnsureStateDatabase(path); err != nil {
		t.Fatal(err)
	}
	// Legacy nodes predate evidence_key. Initialization must migrate the
	// column before preparing the authentication statement.
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	if _, err := legacy.Exec(`CREATE TABLE nodes (
 id TEXT PRIMARY KEY, label TEXT NOT NULL, token_hash TEXT NOT NULL UNIQUE,
 persona_seed TEXT NOT NULL, version INTEGER NOT NULL, created REAL NOT NULL,
 revoked INTEGER NOT NULL DEFAULT 0);
 PRAGMA user_version=2`); err != nil {
		t.Fatal(err)
	}
	token, err := randomToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec("INSERT INTO nodes VALUES('edge-test','fixture',?,?,1,0,0)", tokenDigest(token), strings.Repeat("b", 64)); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.OpenWriter(ctx, path, strings.Repeat("a", 48), filepath.Join(t.TempDir(), "replica.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	registry, err := New(db, 2)
	if err != nil {
		t.Fatal(err)
	}
	// Recovery verification uses a read-only wrapper without prepared statements.
	offline, err := New(&store.Store{DB: db.DB, AuditKey: db.AuditKey}, 0)
	if err != nil {
		t.Fatal(err)
	}
	check := func(wantKey string) {
		t.Helper()
		for _, reader := range []*Registry{registry, offline} {
			identity, ok, err := reader.Authenticate(ctx, token)
			if err != nil || !ok || identity.ID != "edge-test" || identity.EvidenceKey != wantKey {
				t.Fatalf("did not read current identity and evidence generation: %v", err)
			}
		}
	}
	check("")
	key, err := registry.RotateEvidenceKey(ctx, "edge-test", 1)
	if err != nil {
		t.Fatal(err)
	}
	check(key["evidence_key"].(string))
	if _, err := registry.Credential(ctx, "edge-test", 2, false); err != nil {
		t.Fatal(err)
	}
	for _, reader := range []*Registry{registry, offline} {
		if _, ok, err := reader.Authenticate(ctx, token); err != nil || ok {
			t.Fatalf("stale authentication after revocation: %v", err)
		}
	}
}
