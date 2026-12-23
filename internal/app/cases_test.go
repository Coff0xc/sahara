package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/google/uuid"
)

func TestCaseCommandsIssueKeyAndVerifyOfflineBundle(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	privateFile, publicFile := filepath.Join(dir, "signer"), filepath.Join(dir, "trusted")
	args := []string{"case-key", "--private", privateFile, "--public", publicFile}
	if err := Run(ctx, args, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	stat, err := os.Stat(privateFile)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && stat.Mode().Perm() != 0o600 {
		t.Fatalf("case signing seed permissions: %o", stat.Mode().Perm())
	}
	if err := Run(ctx, args, io.Discard, io.Discard); err == nil {
		t.Fatal("case-key overwrote an existing signing key")
	}
	key, err := casework.ReadKey(privateFile, ed25519.SeedSize)
	if err != nil {
		t.Fatal(err)
	}
	id, anchor := uuid.NewString(), uuid.NewString()
	snapshot := casework.Snapshot{
		Case:  casework.Case{ID: id, Anchor: anchor, Revision: 1, Created: 1000},
		Facts: []casework.Fact{}, Related: []casework.Fact{}, Edges: []casework.Edge{}, Reviews: []casework.Review{},
		Gaps: []casework.Gap{{Code: "anchor_missing", Event: anchor}},
	}
	snapshot.Findings = casework.Evaluate(snapshot.Facts, snapshot.Edges, snapshot.Gaps)
	bundle, err := casework.Sign(snapshot, ed25519.NewKeyFromSeed(key))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "case.json")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := Run(ctx, []string{"case-verify", "--public", publicFile, file}, &output, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "Verified "+id+" revision 1") {
		t.Fatalf("verification did not identify the checked bundle: %s", output.String())
	}
}
