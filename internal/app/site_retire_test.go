package app

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"maps"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/store"
)

type lostResult struct{}

func (lostResult) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func retirementArgs(op, root, key, archive string) []string {
	a := []string{"site-retire", op, "--site", root, "--key", key, "--archive", archive}
	if op == "disable" || op == "enable" {
		a = append(a, "--confirm")
	}
	return a
}

func runRetirement(t *testing.T, want error, op, root, key, archive string) retirementResult {
	t.Helper()
	var result retirementResult
	var out bytes.Buffer
	err := Run(t.Context(), retirementArgs(op, root, key, archive), &out, io.Discard)
	if !errors.Is(err, want) || err == nil && json.Unmarshal(out.Bytes(), &result) != nil || err != nil && out.Len() != 0 {
		t.Fatalf("%s: %v, want %v", op, err, want)
	}
	for _, private := range []string{root, key, archive, "offline-1", retiredPrefix} {
		if strings.Contains(out.String(), private) || err != nil && strings.Contains(err.Error(), private) {
			t.Fatal("unsafe output")
		}
	}
	return result
}

func TestSiteRetireStoppedAndResume(t *testing.T) {
	root, profile := testLocalSite(t)
	cfg, err := profile.roleConfig(root, "sensor")
	if err != nil {
		t.Fatal(err)
	}
	qpath := filepath.Join(cfg.StateDir, "outbox.db")
	q, err := delivery.OpenOutbox(t.Context(), qpath, cfg.SpoolLimit)
	if err != nil {
		t.Fatal(err)
	}
	if err = q.Close(); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(siteSnapshotFolder(t), "site.key")
	archive := filepath.Join(siteSnapshotFolder(t), "original.tar.age")
	another := filepath.Join(siteSnapshotFolder(t), "other.tar.age")
	runSnapshotTest(t, true, "keygen", "--key", key)
	runSnapshotTest(t, true, "create", "--site", root, "--key", key, "--output", archive)
	runSnapshotTest(t, true, "create", "--site", root, "--key", key, "--output", another)
	before := storageFiles(t, root)
	digest, err := retentionDigest(t.Context(), archive)
	if err != nil {
		t.Fatal(err)
	}
	if r := runRetirement(t, nil, "check", root, key, archive); r.Changed || r.Disabled || r.Archive != digest {
		t.Fatal("check altered state")
	}
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("check touched state")
	}
	args := retirementArgs("disable", root, key, archive)
	if err := Run(t.Context(), args[:len(args)-1], io.Discard, io.Discard); err == nil {
		t.Fatal("missing confirmation")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Run(ctx, args, io.Discard, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	release, err := holdSiteAccess(root, "")
	if err != nil {
		t.Fatal(err)
	}
	runRetirement(t, errRetireOffline, "disable", root, key, archive)
	release()
	listener, err := net.Listen("tcp4", profile.address("terminal"))
	if err != nil {
		t.Fatal(err)
	}
	runRetirement(t, errRetireOffline, "disable", root, key, archive)
	listener.Close()
	if err := Run(t.Context(), args, lostResult{}, io.Discard); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal("interrupted response", err)
	}
	// Fresh calls recover the durable result after an interrupted response.
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"status", "--site", root, "--json"}, &out, io.Discard); !errors.Is(err, errSiteRetired) || !strings.Contains(out.String(), `"retirement":"disabled"`) {
		t.Fatal("missing retirement state", err)
	}
	if report := testDoctor(t, root, false); report.Checks[0].Name != "site.retirement" {
		t.Fatal("preflight ignored retirement")
	}
	t.Setenv("TRAP_EVIDENCE_KEY", cfg.EvidenceKey)
	t.Setenv("TRAP_SPOOL_LIMIT", "100")
	for _, cmd := range [][]string{
		{"start", "--site", root, "--restart-limit", "2", "--recover-wal"},
		{"start", "--site", root}, {"serve", "control", "--site", root}, {"serve", "terminal", "--site", root},
		{"serve", "sensor", "--state-dir", cfg.StateDir}, {"site-recover", "--site", root},
		{"site-snapshot", "create", "--site", root, "--key", key, "--output", archive + ".tar.age"},
		{"archive-outbox", "--database", qpath, "--output", archive + ".new", "--checkpoint", archive + ".check"},
		{"restore-archived-outbox", "--database", qpath, "--archive", archive, "--checkpoint", archive + ".check"},
		{"prune-archived-outbox", "--database", qpath, "--archive", archive, "--checkpoint", archive + ".check"},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		err := Run(ctx, cmd, io.Discard, io.Discard)
		cancel()
		if !errors.Is(err, errSiteRetired) {
			t.Fatalf("unprotected %s: %v", cmd[0], err)
		}
	}
	runRetirement(t, errRetireState, "disable", root, key, archive)
	runRetirement(t, errRetireMismatch, "enable", root, key, another)
	if r := runRetirement(t, nil, "verify", root, key, archive); !r.Disabled || r.Changed || r.RenewTLS {
		t.Fatal("unverified retirement")
	}
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("disabled site changed")
	}
	if r := runRetirement(t, nil, "enable", root, key, archive); r.Disabled || !r.Changed {
		t.Fatal("enable failed")
	}
	runRetirement(t, errRetireState, "enable", root, key, archive)
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("reenable changed data")
	}
	testDoctor(t, root, true)
}

func TestSiteRetireRejectsDeliveryAndStateChanges(t *testing.T) {
	root, profile := testLocalSite(t)
	key := filepath.Join(siteSnapshotFolder(t), "site.key")
	archive := filepath.Join(siteSnapshotFolder(t), "original.tar.age")
	runSnapshotTest(t, true, "keygen", "--key", key)
	runSnapshotTest(t, true, "create", "--site", root, "--key", key, "--output", archive)
	cfg, err := profile.roleConfig(root, "sensor")
	if err != nil {
		t.Fatal(err)
	}
	q, err := delivery.OpenOutbox(t.Context(), filepath.Join(cfg.StateDir, "outbox.db"), cfg.SpoolLimit)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Close(); err != nil {
		t.Fatal(err)
	}
	runRetirement(t, errRetireMismatch, "disable", root, key, archive)
	q, err = delivery.OpenOutbox(t.Context(), filepath.Join(cfg.StateDir, "outbox.db"), cfg.SpoolLimit)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Put(t.Context(), drillObservation(t, &sensor.Runtime{Config: cfg})); err != nil {
		t.Fatal(err)
	}
	if err := q.Close(); err != nil {
		t.Fatal(err)
	}
	before := storageFiles(t, root)
	runRetirement(t, errRetireDelivery, "disable", root, key, archive)
	if !maps.Equal(before, storageFiles(t, root)) || requireSiteActive(root) != nil {
		t.Fatal("pending collection changed")
	}
	root, profile = testLocalSite(t)
	cfg, err = profile.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), filepath.Join(cfg.StateDir, "control.db"), cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.Exec(`
        INSERT INTO connectors(id,label,url,secret,status,version,created,updated) VALUES('local','test','https://example.test/','synthetic','active',1,1,1);
        INSERT INTO notification_events VALUES ('blocked','test','{}',1);
        INSERT INTO notification_deliveries(id,connector_id,event_id,status,next_attempt,created,updated)
        VALUES('blocked','local','blocked','dead_letter',1,1,1);`); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	runRetirement(t, errRetireDelivery, "check", root, key, archive)
	db, err = store.Open(t.Context(), filepath.Join(cfg.StateDir, "control.db"), cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.Exec("PRAGMA user_version=22"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	runRetirement(t, errRetireVersion, "check", root, key, archive)
}

func TestSiteRetirePreservesUnrecognizedMarker(t *testing.T) {
	root, _ := testLocalSite(t)
	marker := filepath.Join(root, retiredPrefix+strings.Repeat("a", 64))
	if err := privatefile.Mkdir(marker); err != nil {
		t.Fatal(err)
	}
	if err := privatefile.WriteExclusive(filepath.Join(marker, "unrelated"), []byte("data")); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(requireSiteActive(root), errRetireMarker) {
		t.Fatal("invalid marker accepted")
	}
	if removeRetirementDirectory(marker) == nil {
		t.Fatal("nonempty directory removed")
	}
	if removeRetirementDirectory(filepath.Join(marker, "unrelated")) == nil {
		t.Fatal("user file removed")
	}
}

func TestSiteRetireCanRenewExpiredLoopbackCertificate(t *testing.T) {
	root, site := testLocalSite(t)
	runtimeTLSFixture(t, root)
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.LoadX509KeyPair(cfg.ControlTLSCert, cfg.ControlTLSKey)
	if err != nil {
		t.Fatal(err)
	}
	key := pair.PrivateKey.(crypto.Signer)
	now := time.Now().UTC()
	cert := x509.Certificate{SerialNumber: big.NewInt(104), NotBefore: now.Add(-48 * time.Hour), NotAfter: now.Add(-24 * time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, err := x509.CreateCertificate(rand.Reader, &cert, &cert, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	install := func(raw []byte) {
		for _, role := range localRoles {
			if err := os.WriteFile(filepath.Join(root, role, "cert.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	install(der)
	testDoctor(t, root, false)
	source, err := inventorySite(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	source.Created = now.Add(-36 * time.Hour)
	keyFile := filepath.Join(siteSnapshotFolder(t), "key.key")
	dst := filepath.Join(siteSnapshotFolder(t), "retired.tar.age")
	runSnapshotTest(t, true, "keygen", "--key", keyFile)
	pass, err := snapshotPassphrase(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := encodeSiteArchive(t.Context(), root, dst, pass, source); err != nil {
		t.Fatal(err)
	}
	digest, err := retentionDigest(t.Context(), dst)
	if err != nil {
		t.Fatal(err)
	}
	if err := privatefile.Mkdir(filepath.Join(root, retirementName(cfg.AuditKey, digest))); err != nil {
		t.Fatal(err)
	}
	runSnapshotTest(t, false, "verify", "--key", keyFile, "--input", dst)
	if r := runRetirement(t, nil, "verify", root, keyFile, dst); !r.RenewTLS || r.Next == "" {
		t.Fatal("expired TLS not reported")
	}
	if r := runRetirement(t, nil, "enable", root, keyFile, dst); !r.RenewTLS {
		t.Fatal("renewal missing")
	}
	testDoctor(t, root, false)
	install(pair.Certificate[0])
	testDoctor(t, root, true)
}
