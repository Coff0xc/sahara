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

func TestAttributionCLIExample(t *testing.T) {
	const digest = "180adbdb7c359efb2b8e8434b23a93947dbd5b92d30bb3bd68f82337bb4b90f1"
	plan, frame, predictions := "testdata/attribution/plan.json", "testdata/attribution/frame.json", "testdata/attribution/predictions.jsonl"
	var out bytes.Buffer
	freeze := []string{"attribution-freeze", "--plan", plan, "--frame", frame}
	if err := run(freeze, &out); err != nil {
		t.Fatal(err)
	}
	var packet study.AttributionPacket
	if err := json.Unmarshal(out.Bytes(), &packet); err != nil || packet.FrameSHA256 != digest || len(packet.Items) != 9 {
		t.Fatal("registered sample digest or packet changed")
	}
	for _, secret := range []string{"unit", "cohort", "arm", "scope", "cross-", "train", "test", "task_group", "fixture", "bindings_sha256"} {
		if strings.Contains(out.String(), secret) {
			t.Fatal("private enrollment disclosed", secret)
		}
	}
	score := []string{"attribution-score", "--frame", frame, "--plan", plan, "--sha256", digest, "--predictions", predictions}
	out.Reset()
	if err := run(score, &out); err != nil {
		t.Fatal(err)
	}
	var report study.AttributionReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Enrollment.Test != 9 || report.Enrollment.Repeats != 1 || report.MissingRows != 1 || report.ExternallyVerified || report.Source != "fixture" || strings.Contains(out.String(), `"wilson_95": {`) {
		t.Fatal("illustration made a claim")
	}
	known := report.Groups["known_pair"]
	if known == nil || known.Units != 4 || known.Family.KnownAccuracy.Numerator != 1 || known.Family.KnownAccuracy.Denominator != 2 || known.Framework.KnownAccuracy.Estimate != nil || known.Family.Missing.Numerator != 1 || known.Framework.Missing.Numerator != 2 {
		t.Fatal("wrong CLI denominators")
	}
	reject := func(args []string) {
		t.Helper()
		out.Reset()
		if err := run(args, &out); err == nil || strings.Contains(err.Error(), "private-text") || out.Len() != 0 {
			t.Fatal("bad input accepted or exposed")
		}
	}
	reject(append(freeze, "--plan", plan))
	reject([]string{"attribution-freeze", "--plan", plan, "--frame", plan})
	reject(append(score, "--sha256="+digest))
	reject(append(score, "--private-text"))
	reject(score[:len(score)-2])
	changed := append([]string{}, score...)
	changed[6] = strings.Repeat("1", 64)
	reject(changed)
	changed[6] = digest
	private := filepath.Join(t.TempDir(), "private-text.jsonl")
	if err := os.WriteFile(private, []byte(`{"note":"private-text"}`), 0600); err != nil {
		t.Fatal(err)
	}
	changed[len(changed)-1] = private
	reject(changed)
	if err := os.WriteFile(private, nil, 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run(changed, &out); err != nil {
		t.Fatal(err)
	}
	var missing study.AttributionReport
	if json.Unmarshal(out.Bytes(), &missing) != nil || missing.MissingRows != 9 || missing.Groups["known_pair"].Family.Missing.Numerator != 4 {
		t.Fatal("empty file treated as complete")
	}
}
