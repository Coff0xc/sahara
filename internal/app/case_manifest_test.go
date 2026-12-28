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
