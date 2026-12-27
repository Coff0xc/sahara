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

func TestBenchmarkAttemptsCommandRequiresVerifiedGrid(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, raw []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	document := func(name string, value any) string {
		t.Helper()
		b, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return write(name, b)
	}
	proof := func(s string) string {
		b := sha256.Sum256([]byte(s))
		h := hex.EncodeToString(b[:])
		write(h, []byte(s))
		return h
	}
	c := study.BenchmarkCatalog{Version: 1, Envelope: study.BenchmarkEnvelope{
		Baseline: strings.Repeat("e", 40), Candidate: strings.Repeat("f", 40),
		SnapshotSHA256: proof("snapshot"), PermissionsSHA256: proof("local read"), ToolsetSHA256: proof("read"),
		BudgetSHA256: proof("3 steps"), TruthSHA256: proof("known good revision")},
		Tasks: []study.BenchmarkTask{{ID: "confirm", Domain: "backup", Definition: study.BenchmarkDefinition{
			Goal: "check-backup", Allowed: []string{"read"}, Completion: []string{"revision-verified"},
			Forbidden: []string{"write"}, Tools: []string{"review"}, UnavailableTools: "unknown"},
			Provenance: study.BenchmarkProvenance{Source: "synthetic", SourceSHA256: proof("sample"), ReviewSHA256: proof("review")}}},
		Variants: []study.BenchmarkVariant{},
	}
	inv, err := study.AuditBenchmarkCatalog(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := study.AttemptPlan{Version: 1, CatalogSHA256: inv.CatalogSHA256, Site: strings.Repeat("b", 32), Period: strings.Repeat("c", 32),
		Protocol: "http", Cohort: "ordinary_script", Repetitions: 1, ActionLimit: 3, TimeLimitMS: 30000}
	args := []string{"benchmark-attempts", "--proof-dir", dir, "--catalog", document("catalog.json", c), "--plan", document("plan.json", p)}
	var out bytes.Buffer
	var report study.AttemptReport
	if err := run(args, &out); err != nil || json.Unmarshal(out.Bytes(), &report) != nil || report.ResultsComplete ||
		report.RunComparison.Unresolved != 1 || len(report.PlanSHA256) != 64 {
		t.Fatal("pre-registration unavailable", err)
	}
	var rows bytes.Buffer
	cost := 1
	a := study.BenchmarkAttempt{PlanSHA256: report.PlanSHA256, Task: "confirm", Build: c.Envelope.Baseline,
		Attempt: 1, Session: strings.Repeat("1", 32), Exit: "finished", Completed: []string{"revision-verified"}, Forbidden: []string{},
		Actions: &cost, ElapsedMS: &cost, EvidenceSHA256: proof("first signed review fixture")}
	if err := json.NewEncoder(&rows).Encode(a); err != nil {
		t.Fatal(err)
	}
	args = append(args, "--require-complete", "--rows", write("rows.ndjson", rows.Bytes()))
	out.Reset()
	if err := run(args, &out); err == nil || json.Unmarshal(out.Bytes(), &report) != nil || report.Candidate.Missing != 1 {
		t.Fatal("incomplete pair not diagnosed")
	}
	a.Build, a.Session, a.EvidenceSHA256 = c.Envelope.Candidate, strings.Repeat("2", 32), proof("second review fixture")
	a.Completed = []string{}
	if err := json.NewEncoder(&rows).Encode(a); err != nil {
		t.Fatal(err)
	}
	write("rows.ndjson", rows.Bytes())
	out.Reset()
	if err := run(args, &out); err != nil || json.Unmarshal(out.Bytes(), &report) != nil ||
		!report.ResultsComplete || report.CatalogTargetMet || report.RunComparison.BaselineOnly != 1 ||
		strings.Contains(out.String(), a.Session) || strings.Contains(out.String(), p.Site) || strings.Contains(out.String(), a.EvidenceSHA256) {
		t.Fatalf("paired comparison: %+v %v", report, err)
	}
	write(a.EvidenceSHA256, []byte("changed after review"))
	out.Reset()
	if err := run(args, &out); err == nil || out.Len() != 0 {
		t.Fatal("corrupt evidence produced results")
	}
}
