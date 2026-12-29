package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/study"
)

func TestEnterpriseStudyCommandNeedsRawEvidence(t *testing.T) {
	dir := t.TempDir()
	write := func(n string, v any) string {
		f := filepath.Join(dir, n)
		var data []byte
		if s, ok := v.(string); ok {
			data = []byte(s)
		} else {
			var err error
			data, err = json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(f, data, 0600); err != nil {
			t.Fatal(err)
		}
		return f
	}
	p, _ := study.NewPlan(strings.Repeat("a", 40), "normal-traffic", "trial-site", 14)
	policy, err := readCutoverDocument[study.CutoverPolicy]("cutover-policy.example.json")
	if err != nil {
		t.Fatal(err)
	}
	registration := "commit,locale,slot,participant,first_file,second_file\n"
	for n, lang := range []string{"en", "zh-CN"} {
		for j := 1; j <= 32; j++ {
			registration += fmt.Sprintf("%s,%s,%d,%032x,%s/%02d-1.html,%s/%02d-2.html\n", p.Build, lang, j, n*32+j, lang, j, lang, j)
		}
	}
	policy.StudyPlanDigest, _ = p.Digest()
	policy.BinarySHA256 = strings.Repeat("b", 64)
	policy.AllocationSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(registration)))
	b := study.EnterpriseStudyBudget{Version: 1, Plan: policy.StudyPlanDigest, Allocation: policy.AllocationSHA256, MaxDaily: new(int64(40)), Cells: map[string]study.NormalExposure{}}
	for _, id := range policy.NormalRisk.Cells {
		b.Cells[id] = study.NormalExposure{Roster: strings.Repeat("a", 64), Daily: 900}
	}
	empty := write("empty.ndjson", "")
	args := []string{"cutover", "--plan", write("plan.json", p), "--policy", write("policy.json", policy), "--observations", empty, "--labels", empty, "--predictions", empty, "--ledgers", dir,
		"--analyst-allocation", write("allocation.csv", registration), "--analyst-consent", write("consent.csv", "commit,locale,slot,participant,consent_recorded,independent_human_verified\n"), "--analyst-responses", empty, "--enterprise-budget", write("budget.json", b), "--enterprise-walkthroughs", empty}
	var buf bytes.Buffer
	if err := run(args, &buf); err != nil {
		t.Fatal(err)
	}
	var r study.EnterpriseStudyReport
	if err := json.Unmarshal(buf.Bytes(), &r); err != nil || r.LoadStatus != "incomplete" || r.Status != "pilot" || r.DailyUpper != nil || r.Locales["en"].Status != "below_target" {
		t.Fatal(err, buf.String())
	}
	for _, bad := range [][]string{append(args, "--require-ready"), args[:len(args)-2]} {
		buf.Reset()
		if run(bad, &buf) == nil {
			t.Fatal("incomplete study accepted")
		}
	}
}
