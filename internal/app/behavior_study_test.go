package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/study"
)

func TestBehaviorExecutable(t *testing.T) {
	root := siteSnapshotFolder(t)
	dir := filepath.Join(root, "authorized example")
	path := func(key string) string { return filepath.Join(dir, key+".behavior.json") }
	program := testSiteExecutable(t)
	run := func(ok bool, target any, args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), program, append([]string{"study-baseline"}, args...)...)
		configureSiteCommand(cmd)
		cmd.Dir = root
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if (err == nil) != ok || ok && (stderr.Len() > 0 || json.Unmarshal(stdout.Bytes(), target) != nil) || !ok && stdout.Len() > 0 {
			t.Fatalf("unexpected response at %s, expected success %v", args[0], ok)
		}
		if bytes.Contains(stdout.Bytes(), []byte(dir)) || bytes.Contains(stderr.Bytes(), []byte(dir)) {
			t.Fatal("private path exposed")
		}
		return stdout.Bytes()
	}
	var a, b study.BehaviorRegister
	run(true, &a, "example", "--axis", "actor", "--directory", dir)
	run(false, nil, "example", "--axis", "actor", "--directory", dir)
	run(true, &b, "register", "--plan", path("plan"))
	if a != b || a.Train != 80 || a.Calibration != 76 || a.Test != 36 || a.Repeats != 1 || a.Source != "fixture" {
		t.Fatal("registration")
	}
	common := []string{"--plan", path("plan"), "--plan-sha256", a.PlanSHA256, "--data", path("data"), "--development", path("development")}
	var p study.BehaviorPredictions
	run(true, &p, append([]string{"predict"}, common...)...)
	if len(p.Decisions) != 36 || !p.Fit.Ready || len(p.PredictionsSHA256) != 64 {
		t.Fatal("prediction")
	}
	report := filepath.Join(root, "approved.behavior.html")
	score := append([]string{"score"}, common...)
	score = append(score, "--predictions-sha256", p.PredictionsSHA256, "--truth", path("truth"), "--html", report)
	var s study.BehaviorScore
	raw := run(true, &s, score...)
	if s.KnownComplete != 16 || s.DecisionCoverage.Numerator != 8 || s.DecisionCoverage.Denominator != 16 ||
		s.SelectiveAccuracy.Numerator != 4 || s.SelectiveAccuracy.Denominator != 8 ||
		s.CorrectYield.Numerator != 4 || s.CorrectYield.Denominator != 16 ||
		s.SetCoverage.Numerator != 6 || s.SetCoverage.Denominator != 16 || s.MajorityYield.Numerator != 4 ||
		s.MajorityYield.Denominator != 16 || s.Comparison.BothCorrect != 1 || s.EfficacyVerified || s.TruthCommitmentMatched || s.Register.Online ||
		s.Register.ExternallyVerified || s.CorrectYield.Wilson95 != nil {
		t.Fatal("wrong score")
	}
	page, err := os.ReadFile(report)
	if err != nil || !bytes.Contains(page, []byte("合成样例")) || !bytes.Contains(page, []byte("实际效果未经独立校准验证")) ||
		!bytes.Contains(page, []byte("25.0%")) || !bytes.Contains(page, []byte("50.0%")) {
		t.Fatal("missing report")
	}
	truth, err := os.ReadFile(path("truth"))
	if err != nil {
		t.Fatal(err)
	}
	truthDigest := sha256.Sum256(truth)
	truthPin := hex.EncodeToString(truthDigest[:])
	pinnedBase := append([]string{"score"}, common...)
	pinnedBase = append(pinnedBase, "--predictions-sha256", p.PredictionsSHA256, "--truth-sha256", truthPin)
	pinnedReport := filepath.Join(root, "pinned.behavior.html")
	var verified study.BehaviorScore
	run(true, &verified, append(append([]string{}, pinnedBase...), "--truth", path("truth"), "--html", pinnedReport)...)
	if !verified.TruthCommitmentMatched || verified.TruthSHA256 != truthPin || verified.EfficacyVerified || verified.Register.Source != "fixture" || verified.CorrectYield.Numerator != s.CorrectYield.Numerator || verified.CorrectYield.Denominator != s.CorrectYield.Denominator {
		t.Fatal("exact pinned synthetic fixture altered evidence or denominator")
	}
	if pinnedHTML, err := os.ReadFile(pinnedReport); err != nil || !bytes.Contains(pinnedHTML, []byte("与提供的独立封存摘要一致")) {
		t.Fatal("pinned report omits actual verification status", err)
	}
	changed := path("changed-truth")
	if err := privatefile.WriteExclusive(changed, append(bytes.Clone(truth), '\n')); err != nil {
		t.Fatal(err)
	}
	voidReport := filepath.Join(root, "must-not-exist.behavior.html")
	run(false, nil, append(append([]string{}, pinnedBase...), "--truth", changed, "--html", voidReport)...)
	if _, err := os.Stat(voidReport); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("changed truth produced a report", err)
	}
	var fixture struct {
		Roster []struct {
			Ref       string `json:"ref"`
			Unit      string `json:"unit"`
			TaskGroup string `json:"task_group"`
		} `json:"roster"`
	}
	registered, err := os.ReadFile(path("plan"))
	if err != nil || json.Unmarshal(registered, &fixture) != nil || len(fixture.Roster) != a.Train+a.Calibration+a.Test+a.Repeats {
		t.Fatal("invalid synthetic roster")
	}
	for _, row := range fixture.Roster {
		for _, ref := range []string{row.Ref, row.Unit, row.TaskGroup} {
			if ref == "" || bytes.Contains(page, []byte(ref)) || bytes.Contains(raw, []byte(ref)) {
				t.Fatal("disclosed reference")
			}
		}
	}
	run(false, nil, score...)
	if after, err := os.ReadFile(report); err != nil || !bytes.Equal(page, after) {
		t.Fatal("overwritten report")
	}
	run(false, nil, append([]string{"predict", "--truth", path("truth")}, common...)...)
	run(false, nil, append([]string{"predict", "--data", path("truth")}, common...)...)
	run(false, nil, "register", "--plan", "plan.behavior.json")
	run(false, nil, "example", "--directory", dir, "--axis", "arbitrary")
}

func TestBehaviorPrivateFiles(t *testing.T) {
	root := siteSnapshotFolder(t)
	dir := filepath.Join(root, "fixture")
	if err := runBehaviorStudy(t.Context(), []string{"example", "--axis=family", "--directory", dir}, io.Discard); err != nil {
		t.Fatal(err)
	}
	path := func(key string) string { return filepath.Join(dir, key+".behavior.json") }
	var out bytes.Buffer
	if err := runBehaviorStudy(t.Context(), []string{"register", "--plan", path("plan")}, &out); err != nil {
		t.Fatal(err)
	}
	var plan study.BehaviorRegister
	if json.Unmarshal(out.Bytes(), &plan) != nil {
		t.Fatal("registration")
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	out.Reset()
	if err := runBehaviorStudy(canceled, []string{"register", "--plan", path("plan")}, &out); !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Fatal("published after cancellation")
	}
	args := []string{"score", "--plan", path("plan"), "--plan-sha256", plan.PlanSHA256, "--data", path("data"), "--development", path("development"),
		"--predictions-sha256", strings.Repeat("a", 64), "--truth", path("not-present")}
	out.Reset()
	if err := runBehaviorStudy(t.Context(), args, &out); !errors.Is(err, study.ErrBehaviorPin) || out.Len() != 0 {
		t.Fatal("checked unavailable truth before prediction")
	}
	report := filepath.Join(root, "existing.behavior.html")
	if err := privatefile.WriteExclusive(report, []byte("synthetic-placeholder")); err != nil {
		t.Fatal(err)
	}
	if err := runBehaviorStudy(t.Context(), append(args, "--html", report), &out); !errors.Is(err, study.ErrBehaviorPin) || out.Len() != 0 {
		t.Fatal("validated report destination before blind prediction")
	}
	for _, argv := range [][]string{nil, {"register", "--plan="}, {"register", "--plan", path("plan"), "--plan=" + path("truth")}, {"score", "--plan", path("plan")}, {"predict", "--truth=wrong"}, {"example", "--axis", "framework", "--directory", "relative"}, {"register", "-plan", path("plan")}, {"register", "--plan", filepath.Join(dir, "other.txt")}} {
		out.Reset()
		if err := runBehaviorStudy(t.Context(), argv, &out); err == nil || out.Len() != 0 {
			t.Fatal("unexpected command accepted")
		}
	}
	if err := privatefile.WriteExclusive(path("oversize"), make([]byte, study.BehaviorMaxBytes+1)); err != nil {
		t.Fatal("fixture size")
	}
	if _, err := readBehaviorFile(t.Context(), path("oversize")); !errors.Is(err, errBehaviorFiles) {
		t.Fatal("size limit")
	}
	if err := os.Link(path("plan"), path("duplicate")); err != nil {
		t.Fatal("link setup")
	}
	if _, err := readBehaviorFile(t.Context(), path("plan")); !errors.Is(err, errBehaviorFiles) {
		t.Fatal("multiple links")
	}
}

func TestBehaviorReportUnavailableMetrics(t *testing.T) {
	files, err := study.BehaviorExample("actor")
	if err != nil {
		t.Fatal(err)
	}
	b, err := study.FreezeBehavior(files.Plan)
	if err != nil {
		t.Fatal(err)
	}
	var roster struct {
		Roster []struct {
			Ref   string `json:"ref"`
			Split string `json:"split"`
		} `json:"roster"`
	}
	var data map[string]json.RawMessage
	if json.Unmarshal(files.Plan, &roster) != nil || json.Unmarshal(files.Data, &data) != nil {
		t.Fatal("synthetic study fixture")
	}
	calibration := map[string]bool{}
	for _, row := range roster.Roster {
		if row.Split == "calibration" {
			calibration[row.Ref] = true
		}
	}
	var rows []json.RawMessage
	if json.Unmarshal(data["rows"], &rows) != nil {
		t.Fatal("synthetic measurements")
	}
	observed := []json.RawMessage{}
	for _, raw := range rows {
		var row struct {
			Ref string `json:"ref"`
		}
		if json.Unmarshal(raw, &row) != nil {
			t.Fatal("synthetic reference")
		}
		if !calibration[row.Ref] {
			observed = append(observed, raw)
		}
	}
	data["rows"], err = json.Marshal(observed)
	if err != nil {
		t.Fatal(err)
	}
	measurements, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	p, err := b.Predict(measurements, files.Development)
	if err != nil || p.Fit.Ready {
		t.Fatal("unexpected fit without calibration")
	}
	score, err := b.Score(measurements, files.Development, p.PredictionsSHA256, func() ([]byte, error) { return files.Truth, nil })
	if err != nil || score.SelectiveAccuracy.Estimate != nil || score.CorrectYield.Estimate == nil || *score.CorrectYield.Estimate != 0 {
		t.Fatal("unexpected synthetic denominator")
	}
	page, err := behaviorScorePage(score)
	if err != nil || bytes.Count(page, []byte("<b>—</b>")) != 2 || bytes.Count(page, []byte("<b>0.0%</b>")) != 2 {
		t.Fatal("unavailable rates and zero rates were not distinguished")
	}
	var truth map[string]json.RawMessage
	if json.Unmarshal(files.Truth, &truth) != nil {
		t.Fatal("synthetic labels")
	}
	truth["rows"] = json.RawMessage(`[]`)
	withoutLabels, err := json.Marshal(truth)
	if err != nil {
		t.Fatal(err)
	}
	score, err = b.Score(measurements, files.Development, p.PredictionsSHA256, func() ([]byte, error) { return withoutLabels, nil })
	if err != nil || score.KnownComplete != 0 || score.CorrectYield.Estimate != nil {
		t.Fatal("missing test truth was scored")
	}
	page, err = behaviorScorePage(score)
	if err != nil || bytes.Count(page, []byte("<b>—</b>")) != 5 || bytes.Contains(page, []byte("<b>0.0%</b>")) {
		t.Fatal("unobserved outcomes have numeric estimates")
	}
}

func TestBehaviorReportBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for offline browser tests")
	}
	files, err := study.BehaviorExample("actor")
	if err != nil {
		t.Fatal(err)
	}
	b, err := study.FreezeBehavior(files.Plan)
	if err != nil {
		t.Fatal(err)
	}
	p, err := b.Predict(files.Data, files.Development)
	if err != nil {
		t.Fatal(err)
	}
	s, err := b.Score(files.Data, files.Development, p.PredictionsSHA256, func() ([]byte, error) { return files.Truth, nil })
	if err != nil {
		t.Fatal(err)
	}
	html, err := behaviorScorePage(s)
	file := filepath.Join(siteSnapshotFolder(t), "result.behavior.html")
	if err != nil || privatefile.WriteExclusive(file, html) != nil {
		t.Fatal("report")
	}
	script, err := filepath.Abs(filepath.Join("testdata", "behavior_report.py"))
	if err != nil {
		t.Fatal("browser script")
	}
	runOfflineReportCheck(t, python, script, testPrivateParent(t), file)
}
