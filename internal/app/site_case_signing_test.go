package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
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
	key, archive, restore := filepath.Join(siteSnapshotFolder(t), "archive.key"), filepath.Join(folder, "site.tar.age"), filepath.Join(t.TempDir(), "restored")
	runSnapshotTest(t, true, "keygen", "--key", key)
	runSnapshotTest(t, true, "create", "--site", root, "--key", key, "--output", archive)
	runSnapshotTest(t, true, "restore", "--input", archive, "--key", key, "--restore-to", restore, "--accept-identity-rollback")
	verify(restore)
	copyDB, err := trial.OpenController(t.Context(), filepath.Join(restore, "control", "trials.db"), []byte(cfg.AuditKey))
	if err != nil {
		t.Fatal(err)
	}
	defer copyDB.Close()
	if status, err := copyDB.Status(t.Context(), provision.TrialID); err != nil || status.Status != "open" {
		t.Fatal("trial not restored", err)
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
