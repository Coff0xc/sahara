package simflow

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/jackc/pgx/v5/stdlib"
)

func testPGSettings() ledgerPostgresSettings {
	return ledgerPostgresSettings{Host: "127.0.0.1", Port: 5432, User: "sahara_lab", Database: "postgres", Schema: "sahara_simflow_lab", Password: strings.Repeat("x", 32)}
}

func TestLedgerPostgresSettings(t *testing.T) {
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGHOST", "192.0.2.1")
	t.Setenv("PGSSLMODE", "disable")
	t.Setenv("PGOPTIONS", "-c search_path=public")
	p := testPGSettings()
	cfg, err := p.connection()
	if err != nil || cfg.Host != p.Host || cfg.Port != p.Port || cfg.TLSConfig != nil || cfg.Fallbacks != nil ||
		cfg.RequireAuth != "scram-sha-256" || cfg.RuntimeParams["search_path"] != "sahara_simflow_lab,pg_temp" || cfg.RuntimeParams["options"] != "" {
		t.Fatal("unexpected connection settings")
	}
	for _, host := range []string{"", "example.test", "10.0.0.1", "fd00::1", "203.0.113.8", "169.254.169.254", "::ffff:127.0.0.1"} {
		p.Host = host
		if _, err := p.connection(); err != ErrLedgerUnavailable {
			t.Fatal("accepted non-private host or missing CA")
		}
	}
	srv := httptest.NewTLSServer(nil)
	defer srv.Close()
	p.CA = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	for _, host := range []string{"10.0.0.1", "172.16.0.8", "192.168.0.1", "fd00::1"} {
		p.Host = host
		cfg, err = p.connection()
		if err != nil || cfg.TLSConfig == nil || cfg.TLSConfig.InsecureSkipVerify || cfg.TLSConfig.RootCAs == nil ||
			cfg.TLSConfig.ServerName != host || cfg.TLSConfig.MinVersion < tls.VersionTLS12 || cfg.Fallbacks != nil {
			t.Fatal("private connection is not pinned to certified server IP")
		}
	}
	p.Host = "203.0.113.8"
	if _, err := p.connection(); err == nil {
		t.Fatal("public host with CA accepted")
	}
	p = testPGSettings()
	for _, schema := range []string{"public", "sahara_simflow_a,public", "sahara_simflow_a;", "sahara_simflow_a\x00"} {
		p.Schema = schema
		if _, err := p.connection(); err == nil {
			t.Fatal("untrusted schema accepted")
		}
	}
	for _, doc := range []string{`{"host":"127.0.0.1","HOST":"127.0.0.1"}`, `{"password":"secret","sslmode":"disable"}`, `{}{}`, strings.Repeat(" ", 65537)} {
		path := ledgerPath(t)
		if err := privatefile.WriteExclusive(path, []byte(doc)); err != nil {
			t.Fatal(err)
		}
		if _, err := readLedgerPostgres(path); err != ErrLedgerUnavailable {
			t.Fatal("invalid settings accepted or error disclosed details")
		}
		if _, err := OpenPostgresLedger(path, ledgerRealm); err != errLedgerPGFile || !errors.Is(err, ErrLedgerUnavailable) {
			t.Fatal("invalid document did not produce a sanitized configuration diagnostic")
		}
	}
	t.Setenv("PGSERVICE", "untrusted")
	p = testPGSettings()
	if _, err := p.connection(); err == nil {
		t.Fatal("ambient service profile accepted")
	}
}

// Only the explicit disposable loopback fixture may supply these credentials.
// Never inspect a configured deployment or use a supplied schema name.
func TestLedgerPostgresIsolated(t *testing.T) {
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
		t.Fatal(err)
	}
	admin := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { admin.Close() })
	if _, err := admin.Exec("CREATE SCHEMA " + p.Schema); err != nil {
		t.Fatal("temporary schema creation failed")
	}
	t.Cleanup(func() {
		if _, err := admin.Exec("DROP SCHEMA " + p.Schema + " CASCADE"); err != nil {
			t.Error("temporary schema cleanup failed")
		}
	})
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal("settings encoding failed")
	}
	path := ledgerPath(t)
	if err := privatefile.WriteExclusive(path, raw); err != nil {
		t.Fatal("private settings creation failed")
	}
	open := func(realm string) *Ledger {
		t.Helper()
		l, err := OpenPostgresLedger(path, realm)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	a := open(ledgerRealm)
	reject := errors.New("delivery rejected")
	if code, err := a.CreateChecked(func() error { return reject }); code != "" || !errors.Is(err, reject) {
		t.Fatal("failed delivery created workspace")
	}
	code := createWorkspace(t, a)
	// Exercise migration on this disposable relation, retaining a live code.
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"DROP TABLE business_confirmations_v1",
		"DROP TABLE business_journal_v1",
		`ALTER TABLE workspaces_v1 DROP CONSTRAINT workspaces_v1_snapshot_check,
		 ADD CHECK (octet_length(snapshot)<=262144)`,
		"COMMENT ON TABLE workspaces_v1 IS 'sahara.simflow.v1'",
	} {
		if _, err := admin.Exec(stmt); err != nil {
			t.Fatal("legacy fixture failed")
		}
	}
	a, b := open(ledgerRealm), open(ledgerRealm)
	if health := a.Health(); health.State != "ready" || health.Backend != "postgres" || b.Check(code) != nil {
		t.Fatal("migrated PostgreSQL ledger unavailable")
	}
	if open("other-tenant\x00run-1").Check(code) != ErrLedgerInvalid || open("lab-a\x00run-2").Check(code) != ErrLedgerInvalid {
		t.Fatal("realm isolation failed")
	}
	cmd := Command{Action: "create", Item: "SKU-1001", Quantity: 3, RequestID: "synthetic-replay-test"}
	if _, err := a.ApplyChecked(code, cmd, func(Result) error { return reject }); !errors.Is(err, reject) {
		t.Fatal("failed delivery accepted")
	}
	calls := 0
	_, err = a.ApplyChecked(code, cmd, func(Result) error {
		calls++
		if r := ledgerApply(t, b, code, cmd); r.Replayed || r.Status != 200 {
			t.Fatal("independent writer failed")
		}
		return nil
	})
	if calls != 1 || err != ErrLedgerConflict {
		t.Fatal("stale write or duplicate callback")
	}
	if r := ledgerApply(t, open(ledgerRealm), code, cmd); !r.Replayed || r.Order == nil || r.Order.ID != "ORD-0001" {
		t.Fatal("lost receipt after reopen")
	}
	cmd.Quantity++
	if r := ledgerApply(t, a, code, cmd); r.Code != "request_conflict" {
		t.Fatal("changed parameters accepted")
	}
	batch := bizsim.Command{Resource: "factory-production-output", Action: "create", Quantity: 12, RequestID: "synthetic-batch-test"}
	if _, err := a.ApplyBusinessChecked(code, bizsim.Scene{}, batch, func(bizsim.Result) error { return reject }); !errors.Is(err, reject) {
		t.Fatal("industry delivery error lost")
	}
	created, err := b.ApplyBusinessChecked(code, bizsim.Scene{}, batch, nil)
	if err != nil || created.Status != 200 || created.Replayed || created.Record == nil {
		t.Fatal("failed to create synthetic batch")
	}
	replayed, err := a.ApplyBusinessChecked(code, bizsim.Scene{}, batch, nil)
	if err != nil || !replayed.Replayed || replayed.Record == nil || replayed.Record.ID != created.Record.ID {
		t.Fatal("industry receipt not shared")
	}
	var snapshot []byte
	if err := a.db.QueryRow("SELECT snapshot FROM workspaces_v1").Scan(&snapshot); err != nil ||
		bytes.Contains(snapshot, []byte(code)) || bytes.Contains(snapshot, []byte(cmd.RequestID)) ||
		bytes.Contains(snapshot, []byte(batch.RequestID)) || bytes.Contains(snapshot, []byte(p.Password)) {
		t.Fatal("unredacted workspace or invalid snapshot")
	}
	testIndependentDocuments(t, a, b, code)
	testLedgerConfirmation(t, b, code, open)

	// Fill all but one slot. Both previews must succeed before the race.
	if _, err := a.db.Exec(`INSERT INTO workspaces_v1 SELECT sha256(int4send(i)),expires,version,snapshot,checksum
        FROM workspaces_v1 CROSS JOIN generate_series(1,$1::integer) AS i`, maxSessions-2); err != nil {
		t.Fatal("capacity fixture failed")
	}
	ready := make(chan struct{}, 2)
	release := make(chan struct{})
	results := make(chan error, 2)
	for _, l := range []*Ledger{a, b} {
		go func() {
			_, err := l.CreateChecked(func() error { ready <- struct{}{}; <-release; return nil })
			results <- err
		}()
	}
	for range 2 {
		select {
		case <-ready:
		case <-results:
			close(release)
			t.Fatal("unexpected preflight failure")
		}
	}
	close(release)
	first, second := <-results, <-results
	if !(first == nil && second == ErrLedgerCapacity || second == nil && first == ErrLedgerCapacity) {
		t.Fatal("capacity race")
	}
	if b.Health().State != "full" {
		t.Fatal("capacity not advertised")
	}
	if _, err := a.CreateChecked(func() error { t.Fatal("delivery at capacity"); return nil }); err != ErrLedgerCapacity {
		t.Fatal("quota bypassed")
	}
	cmd.RequestID = "expired"
	_, err = a.ApplyChecked(code, cmd, func(Result) error {
		key := b.key(code)
		if _, err := b.db.Exec("UPDATE workspaces_v1 SET expires=clock_timestamp() WHERE digest=$1", key[:]); err != nil {
			t.Fatal("expiry fixture failed")
		}
		return nil
	})
	if err != ErrLedgerConflict || b.Check(code) != ErrLedgerInvalid {
		t.Fatal("expired write accepted")
	}
	fresh := createWorkspace(t, b)
	testLargeJournal(t, b, fresh)
	key := a.key(fresh)
	if _, err := a.db.Exec("UPDATE workspaces_v1 SET checksum=sha256('broken'::bytea) WHERE digest=$1", key[:]); err != nil || b.Check(fresh) != ErrLedgerUnavailable {
		t.Fatal("damaged snapshot accepted")
	}
}
