package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Coff0xc/sahara/internal/study"
)

func TestProductComparisonCLI(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "comparison")
	var first, second bytes.Buffer
	if err := run([]string{"product-compare", "--write-fixture", dir}, &first); err != nil {
		t.Fatal(err)
	}
	var out study.ProductComparison
	if err := json.Unmarshal(first.Bytes(), &out); err != nil || out.Scope != "synthetic_rehearsal_only" || out.Pairs != 4 {
		t.Fatal(err, out)
	}
	args := []string{"product-compare", "--input", dir, "--plan-sha256", out.InputSHA256["plan"]}
	if err := run(args, &second); err != nil || !bytes.Equal(first.Bytes(), second.Bytes()) {
		t.Fatal("comparison not reproducible", err)
	}
	second.Reset()
	if err := run(append(args[:3], "--plan-sha256", out.InputSHA256["truth"]), &second); err == nil || second.Len() != 0 {
		t.Fatal("unregistered plan accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "proofs", out.Hardware), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(args, &second); err == nil || second.Len() != 0 {
		t.Fatal("modified proof accepted")
	}
}
