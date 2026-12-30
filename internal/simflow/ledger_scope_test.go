package simflow

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/jackc/pgx/v5/stdlib"
)

// As with TestLedgerPostgresIsolated, no deployed connection or schema can
// be selected. Use the test cluster's own disposable loopback administrator.
func TestLedgerScopePostgresIsolated(t *testing.T) {
	if os.Getenv("SAHARA_SIMFLOW_DISPOSABLE") != "1" {
		t.Skip("requires a disposable local PostgreSQL cluster")
	}
	p := testPGSettings()
	port, err := strconv.ParseUint(os.Getenv("SAHARA_TEST_PG_PORT"), 10, 16)
	if err != nil || port < 1024 || port == 5432 {
		t.Fatal("expected a temporary loopback port")
	}
	p.Port = uint16(port)
	p.Password = os.Getenv("SAHARA_TEST_PG_PASSWORD")
	var suffix [12]byte
	rand.Read(suffix[:])
	p.Schema = "sahara_simflow_" + hex.EncodeToString(suffix[:])
	cfg, err := p.connection()
	if err != nil {
		t.Fatal("invalid test configuration")
	}
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec("CREATE SCHEMA " + p.Schema); err != nil {
		t.Fatal("creating temporary schema")
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DROP SCHEMA " + p.Schema + " CASCADE"); err != nil {
			t.Error("temporary schema cleanup")
		}
	})
	raw, err := json.Marshal(p)
	path := ledgerPath(t)
	if err != nil || privatefile.WriteExclusive(path, raw) != nil {
		t.Fatal("test profile")
	}
	open := func(zone string) *Ledger {
		t.Helper()
		l, err := OpenPostgresLedger(path, zone)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	read := func(l *Ledger, id string) []byte {
		t.Helper()
		b, err := base64.RawURLEncoding.DecodeString(l.ScopeWitness(t.Context(), id))
		if err != nil || len(b) < 16 || len(b)%16 != 0 {
			t.Fatal("scope probe failed")
		}
		return b
	}
	a, b := open(ledgerRealm), open(ledgerRealm)
	first := read(a, "a")
	if len(first) != 16 {
		t.Fatal("unexpected peers")
	}
	second := read(b, "b")
	if !bytes.Equal(first, second[16:]) {
		t.Fatal("missing initial observation")
	}
	var version, after string
	snapshot := func() string {
		var v string
		if err := db.QueryRow("SELECT string_agg(ctid::text || xmin::text,',' ORDER BY member) FROM ledger_scope_v1").Scan(&v); err != nil {
			t.Fatal("row version")
		}
		return v
	}
	version = snapshot()
	for range 5 {
		next := read(a, "a")
		if !bytes.Equal(first, next[:16]) || !bytes.Equal(next[16:], second[:16]) {
			t.Fatal("refresh failed to read peers without rotating")
		}
	}
	after = snapshot()
	if after != version {
		t.Fatal("read-only probes rewrote rows")
	}
	if len(read(open("other-site"), "a")) != 16 {
		t.Fatal("scope crossed realm")
	}
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if a.ScopeWitness(stopped, "a") != "-" {
		t.Fatal("canceled probe used stale cache")
	}
	recovered := read(a, "a")
	if bytes.Equal(first, recovered[:16]) {
		t.Fatal("recovery retained pre-failure marker")
	}
	reopened := open(ledgerRealm)
	if bytes.Equal(read(reopened, "a")[:16], recovered[:16]) {
		t.Fatal("restart reused a marker")
	}
	for i := 2; i < 64; i++ {
		read(b, fmt.Sprintf("test-%d", i))
	}
	if len(read(reopened, "a")) != 64*16 {
		t.Fatal("missing peers at site capacity")
	}
	if _, err = db.Exec("UPDATE ledger_scope_v1 SET written=statement_timestamp()-interval '31 seconds'"); err != nil {
		t.Fatal("expiry fixture")
	}
	if len(read(reopened, "a")) != 16 {
		t.Fatal("expired peers retained")
	}
	var count int
	if db.QueryRow("SELECT count(*) FROM ledger_scope_v1").Scan(&count) != nil || count != 1 {
		t.Fatal("expired rows not swept")
	}
	if _, err = db.Exec("ALTER TABLE business_journal_v1 ENABLE ROW LEVEL SECURITY"); err != nil {
		t.Fatal("role fixture")
	}
	if reopened.ScopeWitness(t.Context(), "a") != "-" {
		t.Fatal("restricted journal advertised as shared")
	}
}
