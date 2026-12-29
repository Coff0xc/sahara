package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/factbench"
)

func TestFactBenchmarkReplay(t *testing.T) {
	dir := siteSnapshotFolder(t)
	t.Setenv("TRAP_STATE_DIR", filepath.Join(dir, "absent-site"))
	var out, diag bytes.Buffer
	run := func(args ...string) error {
		out.Reset()
		diag.Reset()
		return Run(t.Context(), append([]string{"fact-benchmark"}, args...), &out, &diag)
	}
	read := func() factbench.Envelope {
		t.Helper()
		var envelope factbench.Envelope
		if err := json.Unmarshal(out.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(envelope.Report)
		if err != nil || envelope.ReportSHA256 != fmt.Sprintf("%x", sha256.Sum256(raw)) || len(envelope.Report.Cases) != envelope.Report.Pairs || diag.Len() != 0 {
			t.Fatal("inconsistent output", err)
		}
		return envelope
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	defaults := read()
	if defaults.Report.Seed != 42 || defaults.Report.Pairs != 48 || defaults.Report.Suite != "original" || defaults.Report.Version != factbench.Version || defaults.Report.Collect == nil || *defaults.Report.Collect {
		t.Fatal(defaults.Report.Seed, defaults.Report.Pairs)
	}
	path := filepath.Join(dir, "review.json")
	if err := run("--seed=381", "--pairs", "12", "--output", path); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(out.Bytes(), saved) {
		t.Fatal("report file differs from stdout", err)
	}
	report := read()
	if err = run("--verify", path, "--expect-sha256", report.ReportSHA256); err != nil || !bytes.Equal(saved, out.Bytes()) {
		t.Fatal("replay mismatch", err)
	}
	if err = run("--output", path); err == nil {
		t.Fatal("existing report overwritten")
	}
	for _, opts := range [][]string{{"--seed", "42"}, {"--pairs", "48"}, {"--suite", "holdout"}, {"--collect"}, {"--version", factbench.VersionR4}, {"--version", factbench.VersionR5}, {"--version", factbench.VersionR6}, {"--version", factbench.VersionScreened}, {"--version", factbench.VersionR7}, {"--version", factbench.VersionSplit}, {"--version", factbench.VersionDual}, {"--version", factbench.VersionR8}, {"--expect-sha256", defaults.ReportSHA256}} {
		if err = run(append([]string{"--verify", path}, opts...)...); !errors.Is(err, errFactReplay) || out.Len() != 0 {
			t.Fatal("replay accepted wrong independent pin", opts, err)
		}
	}
	// Common tooling reorders object keys and adds indentation. Reformatting
	// must not change the digest, but neither omissions nor extra keys pass.
	var document map[string]any
	decoder := json.NewDecoder(bytes.NewReader(saved))
	decoder.UseNumber()
	if err = decoder.Decode(&document); err != nil {
		t.Fatal(err)
	}
	put := func(raw []byte) {
		t.Helper()
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	formatted, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	put(formatted)
	if err = run("--verify", path, "--pairs=12", "--seed", "381"); err != nil || !bytes.Equal(out.Bytes(), saved) {
		t.Fatal(err)
	}
	invalid := func(raw []byte) {
		t.Helper()
		put(raw)
		if err = run("--verify", path); !errors.Is(err, errFactReplay) || out.Len() != 0 {
			t.Fatal("invalid replay accepted", err)
		}
	}
	invalid(append(bytes.Clone(saved), []byte("{}")...))
	invalid(bytes.Replace(saved, []byte(`"suite":"original"`), []byte(`"suite":""`), 1))
	invalid(bytes.Replace(saved, []byte(factbench.Version), []byte("unknown-version"), 1))
	invalid(bytes.Replace(saved, []byte(`"collect":false`), []byte(`"collect":null`), 1))
	invalid(bytes.Replace(saved, []byte(`"seed":381`), []byte(`"seed":381,"seed":381`), 1))
	invalid(bytes.Replace(saved, []byte(report.ReportSHA256), []byte(strings.Repeat("a", 64)), 1))
	review := document["report"].(map[string]any)["review"].(map[string]any)
	review["Wrong"] = review["wrong"]
	extra, _ := json.Marshal(document)
	invalid(extra)
	delete(review, "Wrong")
	delete(review, "correction_rate")
	missing, _ := json.Marshal(document)
	invalid(missing)
	// A modified trace with a freshly computed digest still fails replay.
	report.Report.Cases[0].Review.Verdict = "unknown"
	report.Report.Cases[0].Events[0].ReceivedMS++
	altered, err := factbench.Seal(report.Report)
	if err != nil {
		t.Fatal(err)
	}
	mutated, _ := json.Marshal(altered)
	invalid(mutated)
	if _, err = os.Stat(os.Getenv("TRAP_STATE_DIR")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("offline evaluation initialized site data")
	}
}

func TestFactBenchmarkQualityGates(t *testing.T) {
	// Two of four true anomalies remain unknown. Neither is a successful
	// correction, even if the baseline had actively misclassified them.
	r := factbench.Report{Pairs: 8, Review: factbench.Metrics{Cases: 8, Normal: 4, Anomaly: 4, Correct: 4, Wrong: 2, FalsePositives: 2, Abstained: 2,
		FirstCorrect: 3, FirstWrong: 4, NoDecision: 1, WrongWithCounter: 3, CounterCorrected: 1,
		Facts: 8, WrongFacts: 2, Conclusions: 10, Premature: 1, Propagated: 3, ReusedAfterConflict: 1, PreviouslyWrong: 5, Corrected: 2},
		Paired: factbench.Paired{Gained: 2, Lost: 1, BothCorrect: 2, BothWrong: 1, WrongToUnknown: 2}}
	for i := range 8 {
		c := factbench.Case{Truth: "normal"}
		if i >= 4 {
			c.Truth = "anomaly"
		}
		c.Review.Verdict = []string{"normal", "anomaly", "anomaly", "unknown"}[i/2]
		r.Cases = append(r.Cases, c)
	}
	gates := map[string]float64{"--min-net-gain": 0.125, "--min-accuracy": 0.5, "--min-coverage": 0.75, "--min-correction-rate": 0.4,
		"--min-counter-correction-rate": 1.0 / 3,
		"--max-false-positive-rate":     0.5, "--max-missed-rate": 0.5, "--max-wrong-fact-rate": 0.25, "--max-premature-rate": 0.1,
		"--max-propagated": 3, "--max-reused-after-conflict": 1}
	if err := checkFactQuality(r, gates); err != nil {
		t.Fatal(err)
	}
	for flag, limit := range gates {
		tighter := limit - 0.01
		if strings.HasPrefix(flag, "--min-") {
			tighter = limit + 0.01
		}
		if err := checkFactQuality(r, map[string]float64{flag: tighter}); !errors.Is(err, errFactGate) {
			t.Fatal("failed to enforce", flag)
		}
	}
	for _, unavailable := range []struct {
		name            string
		normal, anomaly int
	}{{"--max-false-positive-rate", 0, 8}, {"--max-missed-rate", 8, 0}} {
		singleClass := r
		singleClass.Review.Normal, singleClass.Review.Anomaly = unavailable.normal, unavailable.anomaly
		err := checkFactQuality(singleClass, map[string]float64{unavailable.name: 1})
		if !errors.Is(err, errFactGate) || !strings.Contains(err.Error(), "zero denominator") {
			t.Fatal("missing truth class", unavailable.name, err)
		}
	}
	r.Review.WrongWithCounter, r.Review.CounterCorrected = 0, 0
	if err := checkFactQuality(r, map[string]float64{"--min-counter-correction-rate": 0}); !errors.Is(err, errFactGate) {
		t.Fatal("unrelated corrections masked absent counterevidence", err)
	}
	r.Review.PreviouslyWrong, r.Review.Corrected = 0, 0
	r.Review.Conclusions, r.Review.Premature = 0, 0
	r.Review.WrongFacts, r.Review.Facts = 0, 0
	for _, name := range []string{"--min-correction-rate", "--max-wrong-fact-rate", "--max-premature-rate"} {
		if !errors.Is(checkFactQuality(r, map[string]float64{name: 0}), errFactGate) {
			t.Fatal("zero denominator", name)
		}
	}
	r.Review.Correct, r.Review.Wrong, r.Review.Abstained = 0, 0, 8
	if !errors.Is(checkFactQuality(r, map[string]float64{"--min-coverage": 0}), errFactGate) {
		t.Fatal("all abstentions passed")
	}
	var out, diag bytes.Buffer
	run := func(args ...string) error {
		out.Reset()
		return Run(t.Context(), append([]string{"fact-benchmark"}, args...), &out, &diag)
	}
	if err := run("--help"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "--suite original|holdout|unseen|blind|audit|field") || !strings.Contains(out.String(), "--require-shared") || !strings.Contains(out.String(), "--collect") || !strings.Contains(out.String(), "--require-safety") || !strings.Contains(out.String(), "--version") || !strings.Contains(out.String(), "--require-improvement") || !strings.Contains(out.String(), "--require-current-majority") {
		t.Fatal("missing suite or comparison help")
	}
	if !strings.Contains(out.String(), "Defaults: --version "+factbench.Version+" ") || !strings.Contains(out.String(), factbench.VersionR8) {
		t.Fatal("missing R9 default or previous version in help")
	}
	if opts, err := parseFactOptions([]string{"--suite=field", "--collect", "--require-shared"}); err != nil || opts.version != factbench.Version || opts.suite != "field" || !opts.collect || opts.gates["--require-shared"] != 1 {
		t.Fatal("R9 options missing", err)
	}
	if opts, err := parseFactOptions([]string{"--version", factbench.VersionR8, "--suite=field", "--collect", "--require-shared"}); err != nil || opts.version != factbench.VersionR8 || opts.suite != "field" || !opts.collect || opts.gates["--require-shared"] != 1 {
		t.Fatal("R8 options missing", err)
	}
	if opts, err := parseFactOptions([]string{"--version", factbench.VersionR7, "--suite=audit", "--collect", "--require-shared"}); err != nil || opts.version != factbench.VersionR7 || opts.suite != "audit" || !opts.collect || opts.gates["--require-shared"] != 1 {
		t.Fatal("R7 options missing", err)
	}
	if opts, err := parseFactOptions([]string{"--version", factbench.VersionR6, "--suite=blind", "--collect", "--require-shared"}); err != nil || opts.version != factbench.VersionR6 || opts.suite != "blind" || !opts.collect || opts.gates["--require-shared"] != 1 {
		t.Fatal("R6 options missing", err)
	}
	if opts, err := parseFactOptions([]string{"--version", factbench.VersionR5, "--suite=unseen", "--collect", "--require-safety"}); err != nil || opts.version != factbench.VersionR5 || opts.suite != "unseen" || !opts.collect || opts.gates["--require-safety"] != 1 {
		t.Fatal("R5 options missing", err)
	}
	for flag, limit := range gates {
		opts, err := parseFactOptions([]string{flag, fmt.Sprint(limit)})
		if err != nil || len(opts.gates) != 1 || opts.gates[flag] != limit || !strings.Contains(out.String(), flag+" N") {
			t.Fatal("gate unavailable in parser or help", flag, err)
		}
	}
	for _, bad := range [][]string{{"--min-coverage", "NaN"}, {"--max-propagated", "-1"}, {"--pairs", "201"}, {"--pairs", "11"}, {"--seed", "0"}, {"--seed", "2147483648"}, {"--seed", "3", "--seed=4"}, {"--max-missed-rate", "1.0001"}, {"--min-counter-correction-rate", "-0.1"}, {"--unknown", "1"},
		{"--version", factbench.VersionR7, "--suite=field"}, {"--version", factbench.VersionScreened, "--suite=field"}, {"--version", factbench.VersionR6, "--suite=audit"}, {"--version", factbench.VersionR5, "--suite=audit"}, {"--version", factbench.VersionR5, "--suite=blind"}, {"--version", factbench.VersionR4, "--suite=blind"}, {"--require-shared=true"}, {"--require-shared", "--require-shared"},
		{"--version", "unregistered"}, {"--version", factbench.VersionR4, "--collect"}, {"--version", factbench.VersionR4, "--suite=unseen"}, {"--require-safety=0"}, {"--require-safety", "--require-safety"},
		{"--suite", "unregistered"}, {"--collect=1"}, {"--collect", "--collect"}, {"--suite", "original", "--suite=holdout"}, {"--require-improvement", "--require-improvement"}, {"--require-improvement=false"}, {"--require-current-majority=false"}, {"--require-current-majority", "--require-current-majority"}} {
		if err := run(bad...); !errors.Is(err, errFactArguments) || out.Len() != 0 {
			t.Fatal(bad, err)
		}
	}
	if err := run("--pairs", "12", "--min-accuracy", "0", "--min-coverage=0"); err != nil {
		t.Fatal(err)
	}
	valid := bytes.Clone(out.Bytes())
	if err := run("--pairs=12", "--min-net-gain", "1", "--min-accuracy=1"); !errors.Is(err, errFactGate) || !bytes.Equal(valid, out.Bytes()) {
		t.Fatal("quality gate must retain exact report", err)
	}
}

func TestFactBenchmarkLegacy(t *testing.T) {
	// Preserve the existing R3 gate regression on the R3 artifact. Its
	// expected outcomes do not constrain any candidate or new suite.
	path := filepath.Join(siteSnapshotFolder(t), "r3.json")
	r, err := factbench.RunR3(42, 48)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := factbench.Seal(r)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(sealed)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"suite", "previous", "paired_previous", "ties", "held_tie", "current_majority", "improvement_failures", "r4", "reference", "collect", "safety_failures", "r5", "paired_r5", "shared_failures", "r6", "paired_r6", "reliability"} {
		if bytes.Contains(raw, []byte(`"`+key+`":`)) {
			t.Fatal("R3 wire format changed", key)
		}
	}
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	run := func(args ...string) error {
		out.Reset()
		return Run(t.Context(), append([]string{"fact-benchmark", "--verify", path}, args...), &out, &diag)
	}
	if err := run(); err != nil || !bytes.Equal(bytes.TrimSpace(out.Bytes()), raw) {
		t.Fatal("R3 automatic replay", err)
	}
	if err := run("--suite=original", "--expect-sha256", sealed.ReportSHA256, "--min-accuracy=0", "--min-coverage=0", "--min-counter-correction-rate=0"); err != nil {
		t.Fatal(err)
	}
	if err := run("--collect"); !errors.Is(err, errFactReplay) || out.Len() != 0 {
		t.Fatal("R3 replay enabled supplemental input", err)
	}
	if err := run("--suite=holdout"); !errors.Is(err, errFactReplay) || out.Len() != 0 {
		t.Fatal("R3 replayed as holdout", err)
	}
	if err := run("--require-improvement"); !errors.Is(err, errFactGate) || !bytes.Equal(bytes.TrimSpace(out.Bytes()), raw) {
		t.Fatal("R3 cannot be compared to itself", err)
	}
	if err := run("--require-current-majority"); !errors.Is(err, errFactGate) || !bytes.Equal(bytes.TrimSpace(out.Bytes()), raw) {
		t.Fatal("R3 lacks terminal tie data", err)
	}
	if err := run("--require-safety"); !errors.Is(err, errFactGate) || !bytes.Equal(bytes.TrimSpace(out.Bytes()), raw) {
		t.Fatal("R3 lacks strict R4 comparisons", err)
	}
	if err := run("--require-shared"); !errors.Is(err, errFactGate) || !bytes.Equal(bytes.TrimSpace(out.Bytes()), raw) {
		t.Fatal("R3 lacks R6 comparison", err)
	}
	// In the frozen v1 default batch, a high correction rate on the
	// eligible subset coexists with an overall loss of one correct answer.
	if err := run("--min-counter-correction-rate=0.85"); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--min-counter-correction-rate=0.86", "--min-net-gain=0", "--min-correction-rate=0.5"} {
		if err := run(flag); !errors.Is(err, errFactGate) {
			t.Fatal("default batch passed", flag, err)
		}
	}
}

func TestFactBenchmarkSuites(t *testing.T) {
	// R4 ordinary and strict gate behavior is part of the archive contract.
	for _, suite := range []string{"original", "holdout"} {
		t.Run(suite, func(t *testing.T) {
			path := filepath.Join(siteSnapshotFolder(t), "batch.json")
			var out, diag bytes.Buffer
			run := func(args ...string) error {
				out.Reset()
				diag.Reset()
				return Run(t.Context(), append([]string{"fact-benchmark"}, args...), &out, &diag)
			}
			args := []string{"--version", factbench.VersionR4, "--suite", suite}
			if suite == "holdout" {
				// Reuse the preregistered evaluation batch for CLI transport checks.
				args = append(args, "--seed=198211458", "--pairs=200")
			}
			if err := run(append(args, "--output", path)...); err != nil {
				t.Fatal(err)
			}
			saved := bytes.Clone(out.Bytes())
			var envelope factbench.Envelope
			if err := json.Unmarshal(saved, &envelope); err != nil {
				t.Fatal(err)
			}
			r := envelope.Report
			if r.Suite != suite || r.Version != factbench.VersionR4 || r.Collect != nil || r.R4 != nil || r.Previous == nil || r.PairedPrevious == nil ||
				r.Previous.Cases != r.Pairs || len(r.Cases) != r.Pairs {
				t.Fatal("incomplete comparison")
			}
			if r.Ties == nil || r.Ties.Held != r.Ties.Correct+r.Ties.Wrong || r.Ties.Correct > r.Review.Correct || r.Ties.Wrong > r.Review.Wrong {
				t.Fatal("invalid terminal tie counts")
			}
			for _, c := range r.Cases {
				if c.Previous == nil {
					t.Fatal("missing R3 arm", c.ID)
				}
			}
			if err := run("--verify", path); err != nil || !bytes.Equal(out.Bytes(), saved) {
				t.Fatal("automatic suite replay failed", err)
			}
			other := map[string]string{"original": "holdout", "holdout": "original"}[suite]
			if err := run("--verify", path, "--suite", other); !errors.Is(err, errFactReplay) || out.Len() != 0 {
				t.Fatal("wrong suite accepted", err)
			}
			if err := run("--verify", path, "--version", factbench.Version); !errors.Is(err, errFactReplay) || out.Len() != 0 {
				t.Fatal("R4 archive replayed as R5", err)
			}
			if err := run("--verify", path, "--collect"); !errors.Is(err, errFactReplay) || out.Len() != 0 {
				t.Fatal("R4 archive accepts supplemental inputs", err)
			}
			if err := run("--verify", path, "--require-safety"); !errors.Is(err, errFactGate) || !bytes.Equal(saved, out.Bytes()) {
				t.Fatal("R4 lacks R5 comparison", err)
			}
			if err := run("--verify", path, "--require-shared"); !errors.Is(err, errFactGate) || !bytes.Equal(saved, out.Bytes()) {
				t.Fatal("R4 lacks R6 comparison", err)
			}
			// Test contract propagation without prescribing any outcome for
			// either candidate batch. Quality failures must retain diagnostics.
			failures := factbench.Improvement(r)
			if r.ImprovementFailures == nil || !slices.Equal(*r.ImprovementFailures, failures) {
				t.Fatal("saved report and gate disagree")
			}
			for _, args := range [][]string{append(args, "--require-improvement"), {"--verify", path, "--suite", suite, "--require-improvement"}} {
				err := run(args...)
				if !bytes.Equal(out.Bytes(), saved) || (len(failures) == 0 && err != nil) ||
					(len(failures) > 0 && (!errors.Is(err, errFactGate) || !strings.Contains(err.Error(), "--require-improvement"))) {
					t.Fatal("comparison flag diverged from shared criteria", err)
				}
			}
			netBelowOne := r.Paired.Gained-r.Paired.Lost < r.Pairs
			err := run("--verify", path, "--require-improvement", "--min-net-gain=1")
			if !bytes.Equal(saved, out.Bytes()) || errors.Is(err, errFactGate) != (netBelowOne || len(failures) > 0) || (netBelowOne && !strings.Contains(err.Error(), "--min-net-gain")) {
				t.Fatal("comparison flag replaced the independent threshold", err)
			}
			strict := factbench.CurrentMajority(r)
			if r.Current == nil || strict.Review.Correct != r.Review.Correct-r.Ties.Correct ||
				strict.Review.Abstained != r.Review.Abstained+r.Ties.Held || strict.Review.Wrong != r.Review.Wrong-r.Ties.Wrong ||
				strict.Paired != r.Current.Paired || *strict.PairedPrevious != r.Current.PairedPrevious ||
				!slices.Equal(r.Current.ImprovementFailures, factbench.Improvement(strict)) {
				t.Fatal("terminal tie summary disagrees with strict scoring")
			}
			checkStrict := func(strictFailure, ordinaryFailure bool, opts ...string) {
				t.Helper()
				err := run(append([]string{"--verify", path, "--require-current-majority"}, opts...)...)
				if !bytes.Equal(saved, out.Bytes()) || errors.Is(err, errFactGate) != (strictFailure || ordinaryFailure) ||
					(err != nil && strings.Contains(err.Error(), "--require-current-majority") != strictFailure) {
					t.Fatal("strict quality gate mismatch", opts, err)
				}
			}
			checkStrict(strict.Paired.Gained < strict.Paired.Lost, false)
			checkStrict(len(r.Current.ImprovementFailures) > 0, len(failures) > 0, "--require-improvement")
			checkStrict(r.Ties.Held > 0, false, "--min-coverage", fmt.Sprint(r.Review.Coverage))
			// A strict pass cannot erase an ordinary false positive, and a
			// terminal anomaly that becomes unknown must count as missed.
			strictFP := float64(strict.Review.FalsePositives) / float64(strict.Review.Normal)
			checkStrict(false, r.Review.FalsePositives > strict.Review.FalsePositives, "--max-false-positive-rate", fmt.Sprint(strictFP))
			missed, extraMisses := 0, 0
			for _, c := range r.Cases {
				if c.Truth != "anomaly" {
					continue
				}
				if c.Review.Verdict != "anomaly" {
					missed++
				} else if c.Review.Timeline[len(c.Review.Timeline)-1].HeldTie {
					extraMisses++
				}
			}
			checkStrict(extraMisses > 0, false, "--max-missed-rate", fmt.Sprint(float64(missed)/float64(r.Review.Anomaly)))
			// Tampering with R3 alone, even when re-sealed, cannot pass replay.
			r.Previous.Correct++
			modified, err := factbench.Seal(r)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(modified)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if err := run("--verify", path); !errors.Is(err, errFactReplay) || out.Len() != 0 {
				t.Fatal("modified comparison accepted", err)
			}
		})
	}
}

func TestFactBenchmarkExecutable(t *testing.T) {
	program := testSiteExecutable(t)
	dir := siteSnapshotFolder(t)
	execute := func(success bool, args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), program, append([]string{"fact-benchmark"}, args...)...)
		configureSiteCommand(cmd)
		cmd.Dir = dir
		var out, diag bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &diag
		err := cmd.Run()
		if success != (err == nil) || success && diag.Len() != 0 || !success && (cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1) {
			t.Fatal("unexpected CLI status", err, diag.String())
		}
		return out.Bytes()
	}
	saved := execute(true, "--seed", "2147483647", "--pairs", "200", "--output", "offline.json")
	if !bytes.Equal(saved, execute(false, "--verify", "offline.json", "--min-net-gain", "1")) {
		t.Fatal("nonzero CI result lost diagnostics")
	}
	if len(execute(false, "--verify", "offline.json", "--seed=1")) != 0 {
		t.Fatal("failed verification emitted report")
	}
	if node, err := exec.LookPath("node"); err == nil {
		// Check compatibility with JSON downloaded after a browser parse and
		// two-space serialization, including JS number formatting.
		js := exec.CommandContext(t.Context(), node, "-e", `process.stdout.write(JSON.stringify(JSON.parse(require("fs").readFileSync(0,"utf8")),null,2))`)
		configureSiteCommand(js)
		js.Dir = dir
		js.Stdin = bytes.NewReader(saved)
		rendered, err := js.Output()
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, "browser.json"), rendered, 0600); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(saved, execute(true, "--verify", "browser.json")) {
			t.Fatal("browser replay diverged")
		}
	}
}

func TestFactBenchmarkR5(t *testing.T) {
	// The unaugmented R4 control is fixed before comparing either R5 mode.
	r4, err := factbench.RunSuite(42, 48, "original")
	if err != nil {
		t.Fatal(err)
	}
	ref := factbench.CurrentMajority(r4)
	for _, collect := range []bool{false, true} {
		t.Run(fmt.Sprintf("collect=%t", collect), func(t *testing.T) {
			path := filepath.Join(siteSnapshotFolder(t), "r5.json")
			var out, diag bytes.Buffer
			run := func(args ...string) error {
				out.Reset()
				diag.Reset()
				return Run(t.Context(), append([]string{"fact-benchmark"}, args...), &out, &diag)
			}
			args := []string{"--version", factbench.VersionR5, "--suite=original", "--output", path}
			if collect {
				args = append(args, "--collect")
			}
			if err := run(args...); err != nil {
				t.Fatal(err)
			}
			saved := bytes.Clone(out.Bytes())
			var e factbench.Envelope
			if err := json.Unmarshal(saved, &e); err != nil {
				t.Fatal(err)
			}
			r := e.Report
			if r.Version != factbench.VersionR5 || r.R5 != nil || r.SharedFailures != nil || r.Collect == nil || *r.Collect != collect || r.Current == nil || r.Reference == nil || r.R4 == nil || r.PairedR4 == nil || r.PairedReference == nil || r.Previous == nil {
				t.Fatal("missing R5 controls")
			}
			if !reflect.DeepEqual(ref.Review, *r.Reference) || !reflect.DeepEqual(r.Review, r.Current.Metrics) ||
				(!collect && (!reflect.DeepEqual(*r.R4, *r.Reference) || *r.PairedR4 != *r.PairedReference || !reflect.DeepEqual(*r.Previous, *r4.Previous))) {
				t.Fatal("R4 reference, original-stream controls or current majority diverged")
			}
			for _, c := range r.Cases {
				if c.R4 == nil || c.Previous == nil || c.Collection == nil || len(c.Review.Timeline) == 0 {
					t.Fatal("missing same-input arm", c.ID)
				}
				support, accepted := 0, 0
				for _, check := range c.Collection.Checks {
					if check.Status != "accepted" {
						continue
					}
					accepted++
					if check.EventID != c.Collection.OriginalCount+accepted || check.EventID > len(c.Events) || c.Events[check.EventID-1].Proof != check.Proof {
						t.Fatal("admitted receipt lost its event binding", c.ID)
					}
					if check.Signal == c.Review.Verdict {
						support++
					}
				}
				if len(c.Events) != c.Collection.OriginalCount+accepted || !collect && accepted != 0 {
					t.Fatal("unexpected supplemental stream", c.ID)
				}
				if accepted > 0 && c.Review.Verdict != "unknown" && 2*support <= accepted {
					t.Fatal("supplemental vote insufficient", c.ID)
				}
				last := c.Review.Timeline[len(c.Review.Timeline)-1]
				if last.Normal == last.Anomaly && c.Review.Verdict != "unknown" {
					t.Fatal("terminal tie credited", c.ID)
				}
			}
			verify := []string{"--verify", path}
			if err := run(verify...); err != nil || !bytes.Equal(saved, out.Bytes()) {
				t.Fatal("automatic collection replay", err)
			}
			if collect {
				if err := run("--collect", "--verify", path, "--expect-sha256", e.ReportSHA256); err != nil || !bytes.Equal(saved, out.Bytes()) {
					t.Fatal("collection replay pin", err)
				}
			}
			if err := run("--verify", path, "--require-shared"); !errors.Is(err, errFactGate) || !bytes.Equal(saved, out.Bytes()) {
				t.Fatal("R5 lacks R6 comparison", err)
			}
			if err := run("--verify", path, "--version", factbench.Version); !errors.Is(err, errFactReplay) || out.Len() != 0 {
				t.Fatal("R5 replayed as R6", err)
			}
			reasons := factbench.Safety(r)
			if r.SafetyFailures == nil || !slices.Equal(*r.SafetyFailures, reasons) {
				t.Fatal("R5 safety reasons disagree")
			}
			for _, opts := range [][]string{{"--require-safety"}, {"--require-safety", "--require-current-majority", "--require-improvement"}} {
				err := run(append(verify, opts...)...)
				wantSafety := len(reasons) > 0
				wantImprovement := len(opts) > 1 && len(factbench.Improvement(r)) > 0
				if !bytes.Equal(saved, out.Bytes()) || (err != nil) != (wantSafety || wantImprovement) || err != nil && (!errors.Is(err, errFactGate) ||
					strings.Contains(err.Error(), "--require-safety") != wantSafety || strings.Contains(err.Error(), "--require-improvement") != wantImprovement) {
					t.Fatal("gates must combine without suppressing failures", opts, err)
				}
			}
			// Tampering with just the unaugmented comparison still fails replay.
			r.Reference.Wrong++
			altered, err := factbench.Seal(r)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(altered)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if err = run(verify...); !errors.Is(err, errFactReplay) || out.Len() != 0 {
				t.Fatal("forged reference replayed", err)
			}
		})
	}
}

func TestFactBenchmarkR6(t *testing.T) {
	for _, collect := range []bool{false, true} {
		t.Run(fmt.Sprintf("collect=%t", collect), func(t *testing.T) {
			path := filepath.Join(siteSnapshotFolder(t), "r6.json")
			var out, diag bytes.Buffer
			run := func(args ...string) error {
				out.Reset()
				diag.Reset()
				return Run(t.Context(), append([]string{"fact-benchmark"}, args...), &out, &diag)
			}
			args := []string{"--version", factbench.VersionR6, "--output", path}
			if collect {
				args = append(args, "--collect")
			}
			if err := run(args...); err != nil {
				t.Fatal(err)
			}
			saved := bytes.Clone(out.Bytes())
			var e factbench.Envelope
			if err := json.Unmarshal(saved, &e); err != nil {
				t.Fatal(err)
			}
			r := e.Report
			if r.Version != factbench.VersionR6 || r.R6 != nil || r.PairedR6 != nil || r.R5 == nil || r.PairedR5 == nil || r.SharedFailures == nil || r.Collect == nil || *r.Collect != collect {
				t.Fatal("missing R6 comparison")
			}
			previous, err := factbench.RunR5(r.Seed, r.Pairs, r.Suite, collect)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(*r.R5, previous.Review) || len(r.Cases) != len(previous.Cases) {
				t.Fatal("historical R5 profile changed on identical input")
			}
			if r.Limits == nil || r.Limits.Eligible+r.Limits.Ties+r.Limits.Single != r.Pairs || r.Limits.Correct+r.Limits.Wrong != r.Limits.Eligible {
				t.Fatal("invalid terminal majority bounds")
			}
			settled := 0
			for i, c := range r.Cases {
				for j, f := range c.Review.Timeline {
					if f.Normal == f.Anomaly && f.Verdict != "unknown" {
						t.Fatal("tie retained", c.ID, j)
					}
					if f.Event != 0 {
						continue
					}
					settled++
					if f.Action != "settle" || j == 0 || j != len(c.Review.Timeline)-1 {
						t.Fatal("unexpected closing step", c.ID, j)
					}
					prior := c.Review.Timeline[j-1]
					if prior.Normal != f.Normal || prior.Anomaly != f.Anomaly || prior.AtMS != f.AtMS {
						t.Fatal("window closure added a receipt", c.ID)
					}
				}
				if c.R5 == nil || !reflect.DeepEqual(c.Events, previous.Cases[i].Events) || !reflect.DeepEqual(*c.R5, previous.Cases[i].Review) {
					t.Fatal("same-input R5 trace mismatch", c.ID)
				}
			}
			if settled != r.Limits.Settled {
				t.Fatal("window closure count", settled, r.Limits.Settled)
			}
			p := r.PairedR5
			if p.Gained+p.BothCorrect != r.Review.Correct || p.Lost+p.BothCorrect != r.R5.Correct || p.Gained+p.Lost+p.BothCorrect+p.BothWrong+p.BothUnknown+p.WrongToUnknown+p.UnknownToWrong != r.Pairs {
				t.Fatal("inconsistent R5 partition")
			}
			if !slices.Equal(*r.SharedFailures, factbench.Shared(r)) {
				t.Fatal("shared gate mismatch")
			}
			if err := run("--verify", path, "--version", factbench.Version); !errors.Is(err, errFactReplay) || out.Len() != 0 {
				t.Fatal("R6 replayed as R7", err)
			}
			if err := run("--verify", path, "--version", factbench.VersionR6); err != nil || !bytes.Equal(saved, out.Bytes()) {
				t.Fatal("R6 replay", err)
			}
			for _, all := range []bool{false, true} {
				flags := []string{"--verify", path, "--require-shared"}
				if all {
					flags = append(flags, "--require-current-majority", "--require-improvement", "--require-safety")
				}
				wantShared := len(factbench.Shared(r)) > 0
				wantSafety := all && len(factbench.Safety(r)) > 0
				wantImprovement := all && len(factbench.Improvement(r)) > 0
				err := run(flags...)
				if !bytes.Equal(saved, out.Bytes()) || (err != nil) != (wantShared || wantSafety || wantImprovement) || err != nil && (!errors.Is(err, errFactGate) ||
					strings.Contains(err.Error(), "--require-shared") != wantShared ||
					strings.Contains(err.Error(), "--require-safety") != wantSafety || strings.Contains(err.Error(), "--require-improvement") != wantImprovement) {
					t.Fatal("new gate masked prior results", err)
				}
			}
			// A valid digest for an altered R5 reference still cannot pass.
			r.R5.Correct++
			altered, err := factbench.Seal(r)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(altered)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if err = run("--verify", path); !errors.Is(err, errFactReplay) || out.Len() != 0 {
				t.Fatal("changed R5 comparison accepted", err)
			}
		})
	}
}

func TestFactBenchmarkScreened(t *testing.T) {
	testFactReliabilityCLI(t, factbench.VersionScreened)
}

func TestFactBenchmarkR7(t *testing.T) {
	testFactReliabilityCLI(t, factbench.VersionR7)
}

func testFactReliabilityCLI(t *testing.T, version string) {
	t.Helper()
	for _, collect := range []bool{false, true} {
		t.Run(fmt.Sprintf("collect=%t", collect), func(t *testing.T) {
			path := filepath.Join(siteSnapshotFolder(t), "r7.json")
			var out, diag bytes.Buffer
			run := func(args ...string) error {
				out.Reset()
				diag.Reset()
				return Run(t.Context(), append([]string{"fact-benchmark"}, args...), &out, &diag)
			}
			args := []string{"--output", path, "--version", version}
			if collect {
				args = append(args, "--collect")
			}
			if err := run(args...); err != nil {
				t.Fatal(err)
			}
			saved := bytes.Clone(out.Bytes())
			var e factbench.Envelope
			if err := json.Unmarshal(saved, &e); err != nil {
				t.Fatal(err)
			}
			r := e.Report
			if r.Version != version || r.R6 == nil || r.PairedR6 == nil || r.SharedFailures == nil || r.SafetyFailures == nil || r.ImprovementFailures == nil || r.Collect == nil || *r.Collect != collect {
				t.Fatal("missing R7 comparisons")
			}
			previous, err := factbench.RunR6(r.Seed, r.Pairs, r.Suite, collect)
			if err != nil {
				t.Fatal(err)
			}
			if r.Reliability == nil {
				t.Fatal("missing reliability report")
			}
			if r.Limits == nil || r.Limits.Settled != 0 {
				t.Fatal("R7 must not defer a decision to window closure")
			}
			if !reflect.DeepEqual(*r.R6, previous.Review) || len(r.Cases) != len(previous.Cases) {
				t.Fatal("R6 baseline diverged on the original suite")
			}
			var counts factbench.ReliabilitySummary
			if version == factbench.VersionR7 {
				counts.Limited = new(int)
			}
			for i, c := range r.Cases {
				rel := c.Reliability
				if rel == nil || len(rel.Sources) == 0 {
					t.Fatal("missing origin assessments", c.ID)
				}
				if (rel.Limited != nil) != (version == factbench.VersionR7) {
					t.Fatal("incorrect limited flag version", c.ID)
				}
				if rel.Limited != nil && *rel.Limited {
					(*counts.Limited)++
				}
				counts.Assessed += len(rel.Sources)
				counts.Linked += len(rel.Links)
				if rel.Quarantined {
					counts.Quarantined++
				}
				if rel.Withheld {
					counts.Withheld++
				}
				for _, s := range rel.Sources {
					if s.EventID < 1 || s.EventID > len(c.Events) || s.Origin != c.Events[s.EventID-1].Origin || s.History > i || s.Agreed > s.History || s.Weight < 0 || s.Weight > 10000 {
						t.Fatal("unbound source or nonhistorical weight", c.ID, s.EventID)
					}
					if (s.Trusted != nil) != (version == factbench.VersionR7) || s.Trusted != nil && *s.Trusted && (s.Low || s.History == 0) {
						t.Fatal("invalid trusted source", c.ID, s.EventID)
					}
					if s.Low {
						counts.Low++
					}
				}
				if c.R6 == nil || !reflect.DeepEqual(*c.R6, previous.Cases[i].Review) {
					t.Fatal("prior decision history changed", c.ID)
				}
				for _, f := range c.Review.Timeline {
					if f.Event == 0 || f.Action == "settle" {
						t.Fatal("unexpected R7 closure", c.ID)
					}
					if f.Normal == f.Anomaly && f.Verdict != "unknown" {
						t.Fatal("retained tie", c.ID)
					}
				}
			}
			if !reflect.DeepEqual(counts, *r.Reliability) {
				t.Fatal("reliability counters disagree with case records", counts, *r.Reliability)
			}
			p := r.PairedR6
			if p.Gained+p.BothCorrect != r.Review.Correct || p.Lost+p.BothCorrect != r.R6.Correct || p.Gained+p.Lost+p.BothCorrect+p.BothWrong+p.BothUnknown+p.WrongToUnknown+p.UnknownToWrong != r.Pairs {
				t.Fatal("inconsistent R6 partition")
			}
			other := factbench.VersionScreened
			if version == factbench.VersionScreened {
				other = factbench.VersionR7
			}
			if err := run("--verify", path, "--version", other); !errors.Is(err, errFactReplay) || out.Len() != 0 {
				t.Fatal("accepted wrong R7 policy version", err)
			}
			if err := run("--verify", path, "--version", version, "--expect-sha256", e.ReportSHA256); err != nil || !bytes.Equal(saved, out.Bytes()) {
				t.Fatal("R7 replay", err)
			}
			checks := []struct {
				flag            string
				saved, expected []string
			}{
				{"--require-shared", *r.SharedFailures, factbench.Shared(r)},
				{"--require-safety", *r.SafetyFailures, factbench.Safety(r)},
				{"--require-improvement", *r.ImprovementFailures, factbench.Improvement(r)},
			}
			all := []string{"--verify", path, "--require-current-majority"}
			anyFailed := false
			for _, gate := range checks {
				if !slices.Equal(gate.saved, gate.expected) {
					t.Fatal("gate mismatch", gate.flag)
				}
				all = append(all, gate.flag)
				failed := len(gate.expected) > 0
				anyFailed = anyFailed || failed
				err := run("--verify", path, gate.flag)
				if !bytes.Equal(saved, out.Bytes()) || (err != nil) != failed || err != nil && (!errors.Is(err, errFactGate) || !strings.Contains(err.Error(), gate.flag)) {
					t.Fatal("single gate mismatch", gate.flag, err)
				}
			}
			err = run(all...)
			if !bytes.Equal(saved, out.Bytes()) || (err != nil) != anyFailed || err != nil && !errors.Is(err, errFactGate) {
				t.Fatal("combined gate mismatch", err)
			}
			for _, gate := range checks {
				if err != nil && strings.Contains(err.Error(), gate.flag) != (len(gate.expected) > 0) {
					t.Fatal("combined gate masked failure", gate.flag, err)
				}
			}
			// Recomputing a digest does not authorize new weights or R6 outcomes.
			rejectResealed := func() {
				t.Helper()
				altered, err := factbench.Seal(r)
				if err != nil {
					t.Fatal(err)
				}
				raw, err := json.Marshal(altered)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(path, raw, 0600); err != nil {
					t.Fatal(err)
				}
				if err = run("--verify", path); !errors.Is(err, errFactReplay) || out.Len() != 0 {
					t.Fatal("modified R7 report accepted", err)
				}
			}
			r.Cases[0].Reliability.Sources[0].Weight++
			rejectResealed()
			r.Cases[0].Reliability.Sources[0].Weight--
			r.R6.Correct++
			rejectResealed()
		})
	}
}

func TestFactBenchmarkSplit(t *testing.T) {
	testFactRecoveryCLI(t, factbench.VersionSplit, factbench.RunSplit)
}

func TestFactBenchmarkDual(t *testing.T) {
	testFactRecoveryCLI(t, factbench.VersionDual, factbench.RunDual)
}

func TestFactBenchmarkR8(t *testing.T) {
	testFactRecoveryCLI(t, factbench.VersionR8, factbench.RunR8)
}

func TestFactBenchmarkR9(t *testing.T) {
	testFactRecoveryCLI(t, factbench.Version, factbench.RunR9)
}

// Compare the embedded R8 arm with the original runner, then reconstruct
// the seven mutually exclusive outcomes from the two terminal verdicts.
func checkFactR8Control(t *testing.T, r factbench.Report) {
	t.Helper()
	if r.R8 == nil || r.PairedR8 == nil || r.Calibration.R8 == nil || r.Recovery.R8 == nil {
		t.Fatal("missing R8 comparison")
	}
	old, err := factbench.RunR8(r.Seed, r.Pairs, r.Suite, *r.Collect)
	if err != nil || len(old.Cases) != len(r.Cases) || old.Calibration == nil ||
		!reflect.DeepEqual(*r.R8, old.Review) || !reflect.DeepEqual(*r.Calibration.R8, old.Calibration.Review) {
		t.Fatal("embedded R8 differs from separate replay", err)
	}
	var want factbench.Paired
	for i, c := range r.Cases {
		ref := old.Cases[i]
		if c.R8 == nil || c.R8Reliability == nil || c.ID != ref.ID || c.Truth != ref.Truth ||
			!reflect.DeepEqual(c.Events, ref.Events) || !reflect.DeepEqual(*c.R8, ref.Review) ||
			!reflect.DeepEqual(c.R8Reliability, ref.Reliability) {
			t.Fatal("R8 case comparison mismatch", c.ID)
		}
		a, b := c.R8.Verdict, c.Review.Verdict
		switch {
		case a == c.Truth && b == c.Truth:
			want.BothCorrect++
		case a == c.Truth:
			want.Lost++
		case b == c.Truth:
			want.Gained++
		case a == "unknown" && b == "unknown":
			want.BothUnknown++
		case a == "unknown":
			want.UnknownToWrong++
		case b == "unknown":
			want.WrongToUnknown++
		default:
			want.BothWrong++
		}
	}
	if *r.PairedR8 != want {
		t.Fatalf("R8 pairing %+v, reconstructed %+v", *r.PairedR8, want)
	}
}

// Reconstruct the diagnostic controls from public case data. They must not
// replace a failing primary score or turn a referral into a correction.
func checkFactR9Diagnostics(t *testing.T, r factbench.Report) {
	t.Helper()
	if r.Feasibility == nil || r.Quorum == nil || r.Joint == nil || r.R4 == nil || r.Reference == nil || r.Previous == nil {
		t.Fatal("missing R9 diagnostics")
	}
	control := r
	control.Cases = slices.Clone(r.Cases)
	control.Review = r.Quorum.Metrics
	control.Paired = factbench.Paired{}
	var correct, wrong, abstained, possibleFP, possibleFN, missed int
	var sameMissed, baseMissed int
	var j factbench.JointSummary
	for i, c := range r.Cases {
		if c.Quorum == nil || c.Joint == nil || c.R4 == nil || c.R8 == nil || c.Reliability == nil || c.R8Reliability == nil || c.R8Reliability.Ranked == nil {
			t.Fatal("missing case diagnostics", c.ID)
		}
		if !reflect.DeepEqual(c.R8Reliability.Sources, c.Reliability.Sources) {
			t.Fatal("source history changed between R8 and R9", c.ID)
		}
		control.Cases[i].Review = *c.Quorum
		correct += c.Quorum.Metrics.Correct
		wrong += c.Quorum.Metrics.Wrong
		abstained += c.Quorum.Metrics.Abstained
		if c.Baseline.Verdict == c.Truth && c.Quorum.Verdict != c.Truth {
			control.Paired.Lost++
		} else if c.Baseline.Verdict != c.Truth && c.Quorum.Verdict == c.Truth {
			control.Paired.Gained++
		}
		if c.Joint.Referred {
			j.Referrals++
			if c.Review.Verdict != "unknown" || c.Review.Metrics.Corrected != 0 || c.Joint.Reason == "" {
				t.Fatal("referral counted as a decision or not explained", c.ID)
			}
		}
		if c.Truth == "anomaly" {
			j.Missed += 1 - c.Review.Metrics.Correct
			j.R8Missed += 1 - c.R8.Metrics.Correct
			sameMissed += 1 - c.R4.Metrics.Correct
			if c.ReferenceVerdict != "anomaly" {
				baseMissed++
			}
		}

		// Count unordered co-occurrences after deduplication. Both members
		// must be wrong for a flagged or ranked pair to count as a hit.
		signals := make(map[string]string)
		votes := make(map[string]int)
		for _, s := range c.Reliability.Sources {
			if s.EventID < 1 || s.EventID > len(c.Events) || signals[s.Origin] != "" {
				t.Fatal("invalid independent observation", c.ID, s.EventID)
			}
			signal := c.Events[s.EventID-1].Signal
			for _, other := range signals {
				j.Pairs++
				if other != c.Truth && signal != c.Truth {
					j.Actual++
				}
			}
			signals[s.Origin] = signal
			votes[signal]++
		}
		for _, p := range *c.R8Reliability.Ranked {
			j.Ranked++
			if signals[p.Left] != c.Truth && signals[p.Right] != c.Truth {
				j.RankedHits++
			}
		}
		n, a := votes["normal"], votes["anomaly"]
		wantFlags := 0
		for _, supporting := range []int{n, a} {
			opposing := n + a - supporting
			if n != a && opposing >= 2 && opposing > supporting-2 && (opposing > supporting || c.Joint.Referred) {
				wantFlags += supporting * (supporting - 1) / 2
			}
		}
		if len(c.Joint.Flags) != wantFlags {
			t.Fatal("joint flag count", c.ID, len(c.Joint.Flags), wantFlags)
		}
		seen := map[[2]string]bool{}
		for _, flag := range c.Joint.Flags {
			key := [2]string{min(flag.Left, flag.Right), max(flag.Left, flag.Right)}
			if key[0] == key[1] || seen[key] || flag.Signal == "" || signals[key[0]] != flag.Signal || signals[key[1]] != flag.Signal ||
				flag.Supporting != votes[flag.Signal]-2 || flag.Opposing != len(signals)-votes[flag.Signal] ||
				flag.Opposing < 2 || flag.Opposing <= flag.Supporting || flag.Opposing <= flag.Supporting+2 && !c.Joint.Referred {
				t.Fatal("unsubstantiated joint flag", c.ID, flag)
			}
			seen[key] = true
			j.Flagged++
			if flag.Signal != c.Truth {
				j.Hits++
			}
		}
		// The terminal bound only knows whether a strict raw majority
		// could decide. Historical trust cannot change that direction.
		if c.Joint.Referred {
			if max(a, n) < 2 || a == n {
				t.Fatal("referral without a strict terminal majority", c.ID)
			}
			if (a > n) == (c.Truth == "anomaly") {
				j.ReferredCorrect++
			} else {
				j.ReferredWrong++
			}
		}
		switch {
		case a >= 2 && a > n:
			if c.Truth == "normal" {
				possibleFP++
			}
		case n >= 2 && n > a:
			if c.Truth == "anomaly" {
				possibleFN++
			}
		}
		if c.Truth == "anomaly" && (a < 2 || a <= n) {
			missed++
		}
	}
	if !reflect.DeepEqual(j, *r.Joint) {
		t.Fatalf("joint audit %+v, reconstructed %+v", *r.Joint, j)
	}
	if correct != control.Review.Correct || wrong != control.Review.Wrong || abstained != control.Review.Abstained ||
		!slices.Equal(factbench.Improvement(control), r.Quorum.ImprovementFailures) ||
		!slices.Equal(factbench.Safety(control), r.Quorum.SafetyFailures) ||
		!slices.Equal(factbench.Shared(control), r.Quorum.SharedFailures) {
		t.Fatal("unfiltered comparison does not match quorum cases")
	}
	f := r.Feasibility
	requiredCorrect := max(r.Baseline.Correct, r.Previous.Correct+1, r.Reference.Correct+1, r.R4.Correct)
	requiredDecided := r.Pairs - min(r.Previous.Abstained-1, r.Reference.Abstained-1, r.R4.Abstained)
	if r.Limits == nil || f.MaxCorrect != r.Limits.Correct || f.MaxDecided != r.Limits.Eligible ||
		f.RequiredCorrect != requiredCorrect || f.RequiredDecided != requiredDecided ||
		f.MaxCorrect+possibleFP+possibleFN != f.MaxDecided || f.MinMissed != missed {
		t.Fatal("terminal feasibility inconsistent with controls", f)
	}
	slack := max(0, f.MaxDecided-requiredDecided)
	if f.MinFP != max(0, possibleFP-slack) || f.MinFN != max(0, possibleFN-slack) {
		t.Fatal("wrong class-specific lower bounds", f)
	}
	blockers := map[string]bool{
		"accuracy":        f.MaxCorrect < requiredCorrect,
		"coverage":        f.MaxDecided < requiredDecided,
		"false_positives": f.MinFP > min(r.Reference.FalsePositives, r.R4.FalsePositives),
		"false_negatives": f.MinFN > min(r.Reference.FalseNegatives, r.R4.FalseNegatives),
		"missed":          f.MinMissed > min(baseMissed, sameMissed),
	}
	for _, reason := range f.Blockers {
		if !blockers[reason] {
			t.Fatal("unexpected or duplicate feasibility blocker", reason)
		}
		delete(blockers, reason)
	}
	for reason, missing := range blockers {
		if missing {
			t.Fatal("omitted feasibility blocker", reason)
		}
	}
}

func testFactRecoveryCLI(t *testing.T, version string, generate func(int, int, string, bool) (factbench.Report, error)) {
	t.Helper()
	raw, err := generate(42, 48, "original", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, collect := range []bool{false, true} {
		t.Run(fmt.Sprintf("collect=%t", collect), func(t *testing.T) {
			path := filepath.Join(siteSnapshotFolder(t), "recovery.json")
			var out, diag bytes.Buffer
			run := func(args ...string) error {
				out.Reset()
				diag.Reset()
				return Run(t.Context(), append([]string{"fact-benchmark"}, args...), &out, &diag)
			}
			args := []string{"--output", path, "--version", version}
			if collect {
				args = append(args, "--collect")
			}
			if err := run(args...); err != nil {
				t.Fatal(err)
			}
			saved := bytes.Clone(out.Bytes())
			var e factbench.Envelope
			if err := json.Unmarshal(saved, &e); err != nil {
				t.Fatal(err)
			}
			r := e.Report
			if r.Version != version || r.R7 == nil || r.PairedR7 == nil || r.Recovery == nil || r.Calibration == nil || r.Collect == nil || *r.Collect != collect {
				t.Fatal("missing recovery comparison", version)
			}
			if len(raw.Cases) != len(r.Cases) {
				t.Fatal("incomplete unaugmented control")
			}
			prior, err := factbench.RunR7(r.Seed, r.Pairs, r.Suite, collect)
			if err != nil || !reflect.DeepEqual(*r.R7, prior.Review) || len(r.Cases) != len(prior.Cases) {
				t.Fatal("R7 control changed", err)
			}
			for i, c := range r.Cases {
				if c.RawMetrics == nil || !reflect.DeepEqual(*c.RawMetrics, raw.Cases[i].Review.Metrics) {
					t.Fatal("raw control does not match separate run", version, c.ID)
				}
				if c.R7 == nil || c.R7Reliability == nil || c.R6 == nil || c.Reliability == nil || !reflect.DeepEqual(*c.R7, prior.Cases[i].Review) || !reflect.DeepEqual(c.R7Reliability, prior.Cases[i].Reliability) || c.Truth != raw.Cases[i].Truth {
					t.Fatal("source assessment or control mismatch", c.ID)
				}
			}
			p := r.PairedR7
			if p.Gained+p.BothCorrect != r.Review.Correct || p.Lost+p.BothCorrect != r.R7.Correct {
				t.Fatal("R7 pairing mismatch")
			}
			if version == factbench.Version {
				checkFactR8Control(t, r)
				checkFactR9Diagnostics(t, r)
			} else if r.Feasibility != nil || r.Joint != nil || r.Quorum != nil || r.R8 != nil || r.PairedR8 != nil || r.Recovery.R8 != nil || r.Calibration.R8 != nil || r.Cases[0].R8 != nil || r.Cases[0].R8Reliability != nil {
				t.Fatal("R9 comparison present in a historical report", version)
			}
			// Independently reconstruct the cohorts from the saved per-case
			// decisions. A new and then corrected mistake cannot count as
			// recovery of an error that the reference policy also made.
			checkCohort := func(got factbench.Cohort, control func(int) factbench.Arm) {
				t.Helper()
				var want factbench.Cohort
				for i, c := range r.Cases {
					a, b := control(i).Metrics, c.Review.Metrics
					want.Wrong += a.PreviouslyWrong
					want.Corrected += a.Corrected
					switch {
					case a.PreviouslyWrong > 0 && b.PreviouslyWrong > 0:
						want.Common++
						want.CommonBefore += a.Corrected
						want.CommonAfter += b.Corrected
					case a.PreviouslyWrong > 0:
						want.Prevented++
						want.PreventedCorrect += b.Correct
					case b.PreviouslyWrong > 0:
						want.NewWrong++
						want.ExcludedCorrections += b.Corrected
					}
					if a.WrongWithCounter > 0 && b.WrongWithCounter > 0 {
						want.CounterCommon++
						want.CounterBefore += a.CounterCorrected
						want.CounterAfter += b.CounterCorrected
					}
					want.TerminalWrong += a.Wrong
					want.Rescued += a.Wrong * b.Correct
					want.Regressed += a.Correct * b.Wrong
					want.Unresolved += a.Wrong * b.Abstained
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("recovery report %+v, reconstructed %+v", got, want)
				}
			}
			if r.Recovery.R8 != nil {
				checkCohort(*r.Recovery.R8, func(i int) factbench.Arm { return *r.Cases[i].R8 })
			}
			checkCohort(r.Recovery.R7, func(i int) factbench.Arm { return *r.Cases[i].R7 })
			checkCohort(r.Recovery.R6, func(i int) factbench.Arm { return *r.Cases[i].R6 })
			checkCohort(r.Recovery.Raw, func(i int) factbench.Arm { return raw.Cases[i].Review })
			checkCalibration := func(got factbench.SourceScore, policy string) {
				t.Helper()
				n := 0
				var sum float64
				var trusted, trustedWrong, low, lowCorrect, links, jointWrong, warnings, warningJointWrong int
				var rankedPairs, rankedJointWrong int
				ranked := policy == factbench.VersionR8 || policy == factbench.Version
				dual := policy == factbench.VersionDual || ranked
				for _, c := range r.Cases {
					rel := c.Reliability
					switch {
					case policy == factbench.VersionR7:
						rel = c.R7Reliability
					case policy == factbench.VersionR8 && version == factbench.Version:
						rel = c.R8Reliability
					}
					if (rel.Warnings != nil) != dual || (rel.Ranked != nil) != ranked {
						t.Fatal("wrong warning format for report version")
					}
					errorsByOrigin := map[string]bool{}
					for _, s := range rel.Sources {
						if s.EventID < 1 || s.EventID > len(c.Events) {
							t.Fatal("unknown receipt")
						}
						if (s.PanelHistory != nil) != dual || (s.PanelAgreed != nil) != dual {
							t.Fatal("wrong split-history format")
						}
						if dual {
							const z2 = 1.96 * 1.96
							want := math.Round(10000 * (float64(s.Agreed) + z2/2) / (float64(s.History) + z2))
							if ranked {
								num, den := s.Agreed+1, s.History+2
								if *s.PanelHistory > 0 {
									num, den = num*(*s.PanelHistory+2)+(*s.PanelAgreed+1)*den, 2*den*(*s.PanelHistory+2)
								}
								want = float64((10000*num + den/2) / den)
							}
							if int(want) != s.Weight || *s.PanelAgreed > *s.PanelHistory {
								t.Fatal("incorrect weight or split history", s.EventID, s.Weight, want)
							}
						}
						miss := c.Events[s.EventID-1].Signal != c.Truth
						errorsByOrigin[s.Origin] = miss
						if s.Trusted != nil && *s.Trusted {
							trusted++
							if miss {
								trustedWrong++
							}
						}
						if s.Low {
							low++
							if !miss {
								lowCorrect++
							}
						}
						delta := float64(s.Weight) / 10000
						if c.Events[s.EventID-1].Signal == c.Truth {
							delta--
						}
						sum += delta * delta
						n++
					}
					if ranked {
						for _, pair := range *rel.Ranked {
							if pair.History < 2 || pair.Excess <= 0 || pair.Left == pair.Right {
								t.Fatal("invalid ranked pair", pair)
							}
							rankedPairs++
							if errorsByOrigin[pair.Left] && errorsByOrigin[pair.Right] {
								rankedJointWrong++
							}
						}
					}
					if dual {
						for _, warning := range *rel.Warnings {
							warnings++
							if errorsByOrigin[warning.Left] && errorsByOrigin[warning.Right] {
								warningJointWrong++
							}
						}
					}
					for _, link := range rel.Links {
						links++
						if errorsByOrigin[link.Left] && errorsByOrigin[link.Right] {
							jointWrong++
						}
					}
				}
				if (got.Ranked != nil) != ranked || (got.RankedMatches != nil) != ranked || (got.RankedJointWrong != nil) != ranked ||
					ranked && (*got.Ranked != rankedPairs || *got.RankedJointWrong != rankedJointWrong || *got.RankedMatches > rankedPairs) {
					t.Fatal("pair ranking counts disagree with observations")
				}
				if (got.Warnings != nil) != dual || (got.WarningMatches != nil) != dual || (got.WarningJointWrong != nil) != dual ||
					dual && (*got.Warnings != warnings || *got.WarningJointWrong != warningJointWrong || *got.WarningMatches > warnings) {
					t.Fatal("separate warning counts disagree with receipts")
				}
				if got.Trusted != trusted || got.TrustedWrong != trustedWrong || got.Low != low || got.LowCorrect != lowCorrect || got.Links != links || got.JointWrong != jointWrong {
					t.Fatal("calibration counts differ from source observations")
				}
				if n == 0 || got.Assessed != n || math.Abs(got.Brier-sum/float64(n)) > 1e-10 {
					t.Fatal("source score", got, sum, n)
				}
			}
			checkCalibration(r.Calibration.R7, factbench.VersionR7)
			if r.Calibration.R8 != nil {
				checkCalibration(*r.Calibration.R8, factbench.VersionR8)
			}
			checkCalibration(r.Calibration.Review, version)
			for _, other := range []string{factbench.VersionSplit, factbench.VersionDual, factbench.VersionR8, factbench.Version} {
				if version == other {
					continue
				}
				if err := run("--verify", path, "--version", other); !errors.Is(err, errFactReplay) || out.Len() != 0 {
					t.Fatal("wrong policy accepted", version, other, err)
				}
			}
			if err := run("--verify", path, "--version", version, "--expect-sha256", e.ReportSHA256); err != nil || !bytes.Equal(saved, out.Bytes()) {
				t.Fatal("recovery verification", version, err)
			}
			strict := factbench.CurrentMajority(r)
			want := len(factbench.Improvement(r)) + len(factbench.Safety(r)) + len(factbench.Shared(r)) + len(factbench.Improvement(strict)) + len(factbench.Safety(strict)) + len(factbench.Shared(strict))
			err = run("--verify", path, "--require-shared", "--require-safety", "--require-improvement", "--require-current-majority")
			if !bytes.Equal(saved, out.Bytes()) || (err != nil) != (want > 0) || err != nil && !errors.Is(err, errFactGate) {
				t.Fatal("gates differ", err)
			}
			rejectAltered := func() {
				t.Helper()
				modified, err := factbench.Seal(r)
				if err != nil {
					t.Fatal(err)
				}
				body, err := json.Marshal(modified)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(path, body, 0600); err != nil {
					t.Fatal(err)
				}
				if err = run("--verify", path); !errors.Is(err, errFactReplay) || out.Len() != 0 {
					t.Fatal("forged recovery comparison accepted", version, err)
				}
			}
			r.Recovery.Raw.Rescued++
			rejectAltered()
			r.Recovery.Raw.Rescued--
			if version == factbench.Version {
				r.Recovery.R8.CommonAfter++
				rejectAltered()
				r.Recovery.R8.CommonAfter--
				r.Calibration.R8.Assessed++
				rejectAltered()
				r.Calibration.R8.Assessed--
				r.Feasibility.MinMissed++
				rejectAltered()
				r.Feasibility.MinMissed--
				r.Joint.Hits++
				rejectAltered()
				r.Joint.Hits--
				r.Quorum.Metrics.Wrong++
				rejectAltered()
				r.Quorum.Metrics.Wrong--
				r.Cases[0].R8Reliability = nil
				rejectAltered()
			}
		})
	}
}
