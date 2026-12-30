package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/study"
)

func TestEngagementScoreCommand(t *testing.T) {
	plan := study.EngagementPlan{
		Version: 1, Source: "synthetic-local", Site: strings.Repeat("1", 32), Period: strings.Repeat("2", 32),
		TaskSHA256: strings.Repeat("a", 64), Independence: "unknown",
		Arms:   []study.EngagementArm{{ID: "baseline", ManifestSHA256: strings.Repeat("b", 64)}},
		Assets: []study.EngagementAsset{{ID: "asset-a", Class: "control"}, {ID: "asset-b", Class: "decoy"}},
		Units:  []string{strings.Repeat("3", 32)}, Stages: []string{"inspect"},
		TopK: 1, TimeLimitMS: 1000, IdleLimitMS: 100, ActionLimit: 2,
	}
	digest, err := plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	elapsed, at := int64(500), int64(100)
	record := study.EngagementTrial{
		PlanSHA256: digest, Arm: "baseline", Unit: plan.Units[0], Session: strings.Repeat("4", 32),
		RecordSHA256: strings.Repeat("c", 64), Exposure: "known", Exposed: []string{"asset-a", "asset-b"},
		Trace: "complete", ElapsedMS: &elapsed, Outcome: "completed",
		Actions: []study.EngagementAction{{ID: strings.Repeat("5", 32), AtMS: &at, Kind: "selection", Asset: "asset-b", Stage: "inspect"}},
	}
	dir := t.TempDir()
	write := func(name string, v any) string {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	var output bytes.Buffer
	if err := run([]string{"engagement-score", "--plan", write("plan.json", plan), "--rows", write("records.ndjson", record)}, &output); err != nil {
		t.Fatal(err)
	}
	var report study.EngagementReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.PlanSHA256 != digest || len(report.Arms) != 1 || report.Arms[0].FirstChoice.Numerator != 1 ||
		report.Arms[0].FirstChoice.Denominator != 1 || report.Arms[0].FirstChoice.Wilson95 != nil {
		t.Fatalf("unexpected engagement report: %+v", report)
	}
}
