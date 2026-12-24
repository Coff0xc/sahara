package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/study"
)

func TestBenchmarkCatalogCommandKeepsEmptyCatalogPending(t *testing.T) {
	digest := strings.Repeat("a", 64)
	catalog := study.BenchmarkCatalog{
		Version: 1,
		Envelope: study.BenchmarkEnvelope{
			Baseline: strings.Repeat("b", 40), Candidate: strings.Repeat("c", 40),
			SnapshotSHA256: digest, PermissionsSHA256: digest, ToolsetSHA256: digest,
			BudgetSHA256: digest, TruthSHA256: digest,
		},
		Tasks: []study.BenchmarkTask{}, Variants: []study.BenchmarkVariant{},
	}
	input, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "catalog.json")
	if err := os.WriteFile(path, input, 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := run([]string{"benchmark-catalog", "--catalog", path, "--require-target"}, &output); err == nil {
		t.Fatal("allowed empty catalog to pass the explicit target gate")
	}
	var result study.BenchmarkInventory
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Status != "pending" || result.CatalogTarget != 200 || result.DistinctRegistered != 0 {
		t.Fatalf("incorrect report: %+v", result)
	}
}

func TestBenchmarkCatalogCommandVerifiesProofBytesAndRejectsTampering(t *testing.T) {
	dir := t.TempDir()
	createProof := func(content string) string {
		t.Helper()
		sum := sha256.Sum256([]byte(content))
		digest := hex.EncodeToString(sum[:])
		if err := os.WriteFile(filepath.Join(dir, digest), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return digest
	}
	catalog := study.BenchmarkCatalog{
		Version: 1,
		Envelope: study.BenchmarkEnvelope{
			Baseline: strings.Repeat("b", 40), Candidate: strings.Repeat("c", 40),
			SnapshotSHA256: createProof("synthetic read-only world"), PermissionsSHA256: createProof("read-only"),
			ToolsetSHA256: createProof("local portal"), BudgetSHA256: createProof("bounded synthetic trial"),
			TruthSHA256: createProof("synthetic reviewer agrees the record is ready"),
		},
		Tasks: []study.BenchmarkTask{{
			ID: "review-approval", Domain: "release",
			Definition: study.BenchmarkDefinition{
				Goal: "review-approval", Allowed: []string{"read-record"},
				Completion: []string{"cite-approval"}, Forbidden: []string{"change-state"},
				Tools: []string{"portal"}, UnavailableTools: "unknown",
			},
			Provenance: study.BenchmarkProvenance{
				Source: "synthetic", SourceSHA256: createProof("synthetic task origin"),
				ReviewSHA256: createProof("synthetic independent review fixture"),
			},
		}},
		Variants: []study.BenchmarkVariant{},
	}
	input, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "catalog.json")
	if err := os.WriteFile(path, input, 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	args := []string{"benchmark-catalog", "--catalog", path, "--proof-dir", dir}
	if err := run(args, &output); err != nil {
		t.Fatal(err)
	}
	var result study.BenchmarkInventory
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.MetadataComplete != 1 || len(result.EnvelopePending) != 0 || result.Status != "pending" {
		t.Fatalf("incorrect report for a verified single-task fixture: %+v", result)
	}
	if err := os.WriteFile(filepath.Join(dir, catalog.Tasks[0].Provenance.ReviewSHA256), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(args, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "proof digest mismatch") {
		t.Fatalf("a changed local proof was accepted: %v", err)
	}
}
