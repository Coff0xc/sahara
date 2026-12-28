package app

import (
	"bytes"
	"crypto/ed25519"
	"io"
	"path/filepath"
	"testing"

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
