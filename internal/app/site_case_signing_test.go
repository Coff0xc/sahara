package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/siemimport"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/trial"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

func TestSiteCaseSigningRecovery(t *testing.T) {
	root, site := testLocalSite(t)
	folder := siteSnapshotFolder(t)
	pub := filepath.Join(folder, "cases.pub")
	enroll := func(path string) error {
		return Run(t.Context(), []string{"case-key", "--site", root, "--public", path}, io.Discard, io.Discard)
	}
	if enroll(filepath.Join(root, "key.pub")) == nil {
		t.Fatal("accepted an export inside the site")
	}
	if err := enroll(pub); err != nil {
		t.Fatal(err)
	}
	if enroll(filepath.Join(folder, "other.pub")) == nil {
		t.Fatal("replaced active signer")
	}
	public, err := casework.ReadKey(pub, ed25519.PublicKeySize)
	if err != nil {
		t.Fatal(err)
	}
	verify := func(dir string) {
		for _, role := range localRoles {
			cfg, err := site.roleConfig(dir, role)
			if err != nil {
				t.Fatal(err)
			}
			if role != "control" {
				if cfg.CaseSigningKeyFile != "" {
					t.Fatal("key exposed outside control")
				}
				continue
			}
			seed, err := casework.ReadKey(cfg.CaseSigningKeyFile, ed25519.SeedSize)
			if err != nil || !bytes.Equal(ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey), public) {
				t.Fatal("wrong signer", err)
			}
		}
	}
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := trial.OpenController(t.Context(), filepath.Join(cfg.StateDir, "trials.db"), []byte(cfg.AuditKey))
	if err != nil {
		t.Fatal(err)
	}
	provision, err := ledger.CreateTrial(t.Context(), trial.CreateInput{HarnessID: "synthetic-normal-v1", EvidenceSource: trialprotocol.SourceFrameworkCallback, ExpectedBoundary: "read_only", Endpoint: "http://127.0.0.1:9085"})
	if err != nil {
		t.Fatal(err)
	}
	if err = ledger.Close(); err != nil {
		t.Fatal(err)
	}
	verify(root)
	// Import normal de-identified observations through the production ledger.
	now := time.Now().UTC()
	batch := siemimport.Batch{Version: siemimport.Version, Source: "a1000000-0000-4000-8000-000000000001",
		Authorization: "a1000000-0000-4000-8000-000000000002", First: 1, Through: 2,
		Events: []siemimport.Event{{ID: "a1000000-0000-4000-8000-000000000003", Sequence: 1, Observed: now, Protocol: "http", Outcome: "success"}}}
	raw, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	observations := filepath.Join(cfg.StateDir, "external-observations")
	receipt, err := siemimport.Import(t.Context(), observations, batch.Source, batch.Authorization, bytes.NewReader(raw), now)
	if err != nil {
		t.Fatal(err)
	}
	m, err := inventorySite(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	fixed, _, _ := restartInputs(m)
	for _, entry := range fixed {
		if entry.Name == snapshotExternalLedger || entry.Name == "control/trials.db" {
			t.Fatal("mutable ledger treated as static restart input", entry.Name)
		}
	}
	if err = validateSnapshotSite(t.Context(), root, m); err != nil {
		t.Fatal("site preflight:", err)
	}
	key, archive, restore := filepath.Join(siteSnapshotFolder(t), "archive.key"), filepath.Join(folder, "site.tar.age"), filepath.Join(t.TempDir(), "restored")
	runSnapshotTest(t, true, "keygen", "--key", key)
	runSnapshotTest(t, true, "create", "--site", root, "--key", key, "--output", archive)
	runSnapshotTest(t, true, "restore", "--input", archive, "--key", key, "--restore-to", restore, "--accept-identity-rollback")
	verify(restore)
	copyDB, err := trial.OpenController(t.Context(), filepath.Join(restore, "control", "trials.db"), []byte(cfg.AuditKey))
	if err != nil {
		t.Fatal(err)
	}
	if status, err := copyDB.Status(t.Context(), provision.TrialID); err != nil || status.Status != "open" {
		t.Fatal("trial not restored", err)
	}
	restoredLedger := filepath.Join(restore, "control", "external-observations")
	report, err := siemimport.Status(t.Context(), restoredLedger)
	if err != nil || len(report.Receipts) != 1 || report.Receipts[0].SHA256 != receipt.SHA256 ||
		report.Receipts[0].Accepted != 1 || report.Receipts[0].Missing != 1 {
		t.Fatalf("external receipt not restored: %+v %v", report, err)
	}
	ref, err := siemimport.Lookup(t.Context(), restoredLedger, batch.Source, batch.Events[0].ID)
	if err != nil || ref.Observation == nil || ref.Observation.Outcome != "success" {
		t.Fatalf("external record not restored: %+v %v", ref, err)
	}
	if err := copyDB.Close(); err != nil {
		t.Fatal(err)
	}
	dsn, err := sqliteutil.DSN(filepath.Join(restore, filepath.FromSlash(snapshotExternalLedger)), url.Values{"mode": {"rw"}})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("UPDATE records SET outcome='denied'")
	if err != nil || db.Close() != nil {
		t.Fatal("tamper fixture:", err)
	}
	m, err = inventorySite(t.Context(), restore)
	if err != nil {
		t.Fatal(err)
	}
	if validateSnapshotSite(t.Context(), restore, m) == nil {
		t.Fatal("tampered external ledger accepted")
	}
}

func TestManagedTrialListener(t *testing.T) {
	root, _ := testLocalSite(t)
	listener := wizardPort(t)
	port := listener.Addr().(*net.TCPAddr).Port
	env, err := os.OpenFile(filepath.Join(root, "control", ".env"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fmt.Fprintf(env, "TRAP_TRIAL_PORT=%d\n", port); err != nil {
		t.Fatal(err)
	}
	if err = env.Close(); err != nil {
		t.Fatal(err)
	}
	listener.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, []string{"serve", "trial", "--site", root}, io.Discard, io.Discard) }()
	client := http.Client{Timeout: time.Second}
	for {
		select {
		case err := <-done:
			t.Fatal("trial exited early", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
		resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", port))
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatal(resp.Status)
		}
		break
	}
	if release, err := stopGuard(root); err == nil {
		release()
		t.Fatal("backup allowed during trial")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
