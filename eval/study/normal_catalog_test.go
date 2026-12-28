package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/study"
)

func TestNormalCatalogProofsAndIndependentReview(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "export")
	if err := run([]string{"normal-catalog", "--out-dir", dir}, io.Discard); err != nil {
		t.Fatal(err)
	}
	verify := func(dir string, reviewed int) {
		t.Helper()
		var output bytes.Buffer
		if err := run([]string{"benchmark-catalog", "--proof-dir", dir, "--catalog", filepath.Join(dir, "catalog.json")}, &output); err != nil {
			t.Fatal(err)
		}
		var got study.BenchmarkInventory
		if json.Unmarshal(output.Bytes(), &got) != nil || got.MetadataComplete != reviewed || got.DistinctRegistered != 200 || len(got.EnvelopePending) != 0 || got.PendingReasons["review_reference_missing"] != 200-reviewed {
			t.Fatal(output.String())
		}
	}
	verify(dir, 0)
	catalog, err := readStudyDocument[study.BenchmarkCatalog](filepath.Join(dir, "catalog.json"), 16<<20)
	if err != nil {
		t.Fatal(err)
	}
	task := catalog.Tasks[0]
	review := catalogDecision{task.ID, task.Provenance.SourceSHA256, strings.Repeat("a", 32), strings.Repeat("b", 32), "approved"}
	data, err := json.Marshal(review)
	if err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(root, "approval.jsonl")
	if err = os.WriteFile(input, data, 0600); err != nil {
		t.Fatal(err)
	}
	reviewed := filepath.Join(root, "reviewed")
	args := []string{"normal-catalog", "--reviews", input, "--out-dir", reviewed}
	if err = run(args, io.Discard); err != nil {
		t.Fatal(err)
	}
	verify(reviewed, 1)
	if err = run(args, io.Discard); err == nil {
		t.Fatal("overwrote frozen plan")
	}
	if err = os.WriteFile(input, bytes.Join([][]byte{data, data}, []byte("\n")), 0600); err != nil {
		t.Fatal(err)
	}
	args[len(args)-1] = filepath.Join(root, "duplicate")
	if err = run(args, io.Discard); err == nil {
		t.Fatal("duplicate review accepted")
	}
}
