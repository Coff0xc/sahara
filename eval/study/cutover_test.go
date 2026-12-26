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

func TestCutoverRecomputesEvidenceAndFailsClosed(t *testing.T) {
	dir := t.TempDir()
	store := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	plan, err := study.NewPlan(strings.Repeat("a", 40), "normal-traffic", "trial-site", 14)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := readCutoverDocument[study.CutoverPolicy]("cutover-policy.example.json")
	if err != nil {
		t.Fatal(err)
	}
	policy.StudyPlanDigest, err = plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	policy.BinarySHA256 = strings.Repeat("b", 64)
	planData, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	policyData, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"cutover", "--plan", store("plan.json", planData), "--policy", store("policy.json", policyData)}
	input := store("observations.jsonl", nil)
	raw := []string{"--observations", input, "--labels", store("labels.jsonl", nil), "--predictions", store("predictions.jsonl", nil), "--ledgers", dir}
	var scored bytes.Buffer
	if err := run(append([]string{"score", "--plan", args[2]}, raw...), &scored); err != nil {
		t.Fatal(err)
	}
	preview := []string{"--study-report", store("score.json", scored.Bytes())}
	site := []string{"--site-root", t.TempDir()}
	for _, tc := range []struct {
		name             string
		extra            []string
		failed, computed bool
		field            string
	}{
		{"preview", preview, false, false, "missing_evidence"},
		{"partial", raw[:2], true, false, ""},
		{"mixed", append(preview, raw...), true, false, ""},
		{"bad approval", append(site, "--site-pins", input), true, false, ""},
		{"pending", append(raw, site...), false, true, "pending"},
		{"blocked", append(append(raw, site...), "--require-ready"), true, true, "pending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := run(append(args, tc.extra...), &out)
			if (err != nil) != tc.failed {
				t.Fatalf("error=%v output=%s", err, out.String())
			}
			if tc.field == "" {
				if out.Len() != 0 {
					t.Fatal("invalid input must not produce an acceptance report")
				}
				return
			}
			var got study.CutoverReport
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Status != "pilot" || !got.PlanFrozen || got.RiskRecomputed != tc.computed || got.FieldStatus != tc.field ||
				len(got.NormalRisk) != 3 || got.NormalRisk[0].Count.Denominator != 0 || got.NormalRisk[0].Count.Wilson95 != nil {
				t.Fatalf("unexpected evidence: %+v", got)
			}
		})
	}
}
