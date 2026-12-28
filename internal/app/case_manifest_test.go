package app

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"path/filepath"
	"testing"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/google/uuid"
)

func TestCaseManifestCommands(t *testing.T) {
	dir := siteSnapshotFolder(t)
	seed := filepath.Join(siteSnapshotFolder(t), "signer.seed")
	pub := filepath.Join(dir, "signer.pub")
	manifest := filepath.Join(dir, "index.json")
	command := func(ok bool, args ...string) []byte {
		t.Helper()
		var out bytes.Buffer
		err := Run(t.Context(), args, &out, io.Discard)
		if (err == nil) != ok || err != nil && out.Len() > 0 {
			t.Fatalf("command %s: %v, output length %d", args[0], err, out.Len())
		}
		return out.Bytes()
	}
	command(true, "case-key", "--private", seed, "--public", pub)
	key, err := casework.ReadKey(seed, ed25519.SeedSize)
	if err != nil {
		t.Fatal(err)
	}
	segment := func(name string) string {
		t.Helper()
		id := uuid.NewString()
		s := casework.Snapshot{Case: casework.Case{ID: uuid.NewString(), Anchor: id, Created: 1, Revision: 1}, Facts: []casework.Fact{}, Related: []casework.Fact{}, Gaps: []casework.Gap{{Code: "anchor_missing", Event: id}}, Edges: []casework.Edge{}, Reviews: []casework.Review{}}
		s.Findings = casework.Evaluate(s.Facts, s.Edges, s.Gaps)
		b, err := casework.Sign(s, ed25519.NewKeyFromSeed(key))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(b)
		file := filepath.Join(dir, name)
		if err != nil || privatefile.WriteExclusive(file, raw) != nil {
			t.Fatal("fixture")
		}
		return file
	}
	a, b := segment("a.json"), segment("b.json")
	command(true, "case-verify", "--coverage", "--public", pub, a)
	sign := []string{"case-verify", "--public", pub, "--manifest", manifest, "--sign-seed", seed, a, b}
	original := command(true, sign...)
	command(false, sign...)
	verified := command(true, "case-verify", "--public", pub, "--manifest", manifest, a, b)
	if !bytes.Equal(verified, original) || !bytes.Contains(verified, []byte("anchor_missing")) {
		t.Fatal("gaps missing or verification differs")
	}
	command(false, "case-verify", "--public", pub, "--manifest", manifest, a)
	command(false, "case-verify", "--public", pub, "--manifest", manifest, b, a)
	command(false, "case-verify", "--public", pub, "--manifest", manifest, a, a)
}

func TestManagedSiteCaseManifest(t *testing.T) {
	root, site := testLocalSite(t)
	dir := siteSnapshotFolder(t)
	pub := filepath.Join(dir, "registered.pub")
	manifest := filepath.Join(dir, "index.json")
	cmd := func(ok bool, args ...string) []byte {
		t.Helper()
		var out, diag bytes.Buffer
		err := Run(t.Context(), args, &out, &diag)
		if (err == nil) != ok || !ok && out.Len() != 0 || diag.Len() > 0 {
			t.Fatalf("unexpected %s result: %v, output size %d", args[0], err, out.Len())
		}
		return out.Bytes()
	}
	cmd(true, "case-key", "--site", root, "--public", pub)
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	f := exportSyntheticRevisions(t, compareFixture{dir: dir, public: pub}, cfg.CaseSigningKeyFile, filepath.Join(cfg.StateDir, "control.db"), cfg.AuditKey)
	plain := []string{"case-verify", "--public", pub, "--manifest", manifest}
	check := func(ok bool, flags ...string) []byte {
		t.Helper()
		args := append([]string{}, plain...)
		args = append(args, flags...)
		return cmd(ok, append(args, f.left, f.right)...)
	}
	empty, _ := testLocalSite(t)
	check(false, "--sign-site", empty)
	check(false, "--sign-site", root, "--sign-seed", cfg.CaseSigningKeyFile)
	check(false, "--sign-seed", cfg.CaseSigningKeyFile)
	cmd(false, "case-verify", "--public", pub, "--manifest", filepath.Join(root, "index.json"), "--sign-site", root, f.left)
	cmd(false, "case-verify", "--public", pub, "--manifest", manifest, "--sign-site", root, filepath.Join(root, "site.json"))
	cmd(false, "case-verify", "--public", pub, "--sign-site", root, f.left)
	signed := check(true, "--sign-site", root)
	verified := check(true)
	var index casework.Archive
	if !bytes.Equal(signed, verified) || json.Unmarshal(verified, &index) != nil || len(index.Segments) != 2 || index.Segments[0].Case.Revision != 2 || index.Segments[1].Case.Revision != 3 {
		t.Fatal("independent verification lost the signed revisions")
	}
	raw, err := readUpdateFile(manifest, casework.MaxBundleBytes)
	if err != nil {
		t.Fatal(err)
	}
	secretSeed, err := readUpdateFile(cfg.CaseSigningKeyFile, ed25519.SeedSize*2+2)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(secretSeed)
	for _, secret := range []string{root, cfg.AuditKey, cfg.AdminToken, string(bytes.TrimSpace(secretSeed)), "hidden-case-text"} {
		if secret != "" && (bytes.Contains(raw, []byte(secret)) || bytes.Contains(signed, []byte(secret))) {
			t.Fatal("private material in manifest or summary")
		}
	}
	check(false, "--sign-site", root)
}
