package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/federation"
)

func TestSummaryDemoAndReview(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "synthetic")
	now := time.Unix(1700000000, 0).UTC()
	var out bytes.Buffer
	if code := runSummary([]string{"demo", dir}, nil, &out, now); code != 0 || !strings.Contains(out.String(), `"source":"synthetic"`) {
		t.Fatal(code, out.String())
	}
	out.Reset()
	if code := runSummary([]string{"demo", dir}, nil, &out, now); code != 2 {
		t.Fatal("overwrote demo", code)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "summaries.json"))
	if err != nil {
		t.Fatal(err)
	}
	args := []string{filepath.Join(dir, "trust.json"), filepath.Join(dir, "window.json")}
	if code := runSummary(args, bytes.NewReader(raw), &out, now); code != 0 {
		t.Fatal(code, out.String())
	}
	var report federation.SummaryReview
	if err = json.Unmarshal(out.Bytes(), &report); err != nil || len(report.Sites) != 3 || report.Sites[0].Data == nil || report.Sites[0].Key() != "tenant-a/asia/site-a/local" {
		t.Fatal(report, err)
	}
	for _, n := range []string{"trust.json", "summaries.json", "window.json"} {
		data, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"secret", "private_key", "address", "node_id", "model_input", "identity_map", "evidence_ref"} {
			if bytes.Contains(data, []byte(key)) || bytes.Contains(out.Bytes(), []byte(key)) {
				t.Fatalf("forbidden metadata field %q", key)
			}
		}
	}
	out.Reset()
	if code := runSummary(args, bytes.NewReader(raw), &out, now.Add(24*time.Hour)); code != 1 || out.Len() != 0 {
		t.Fatal("expired results leaked", code)
	}
	if code := runSummary(args, strings.NewReader(`[{"identity_map":"private-fixture"}]`), &out, now); code != 2 || out.Len() != 0 {
		t.Fatal("unsupported metadata echoed", code)
	}
}
