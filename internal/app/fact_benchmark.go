package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/factbench"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

var (
	errFactArguments = errors.New("invalid fact-benchmark arguments. See sahara fact-benchmark --help")
	errFactReplay    = errors.New("fact-benchmark verification failed. Check the report, input parameters and benchmark version")
	errFactGate      = errors.New("fact-benchmark quality gate failed")
)

type factOptions struct {
	seed, pairs            int
	verify, output, pin    string
	suite, version         string
	collect                bool
	requireCurrentMajority bool
	gates                  map[string]float64
}

// Report versions select exact scoring code. The release identifies
// supported input streams and comparison gates shared across wire formats.
func factRelease(version string) int {
	switch version {
	case factbench.VersionR3:
		return 3
	case factbench.VersionR4:
		return 4
	case factbench.VersionR5:
		return 5
	case factbench.VersionR6:
		return 6
	case factbench.VersionScreened, factbench.VersionR7:
		return 7
	case factbench.VersionSplit, factbench.VersionDual, factbench.VersionR8:
		return 8
	case factbench.Version:
		return 9
	default:
		return 0
	}
}

func factSuiteSupported(version, suite string) bool {
	rev := factRelease(version)
	switch suite {
	case "original":
		return rev >= 3
	case "holdout":
		return rev >= 4
	case "unseen":
		return rev >= 5
	case "blind":
		return rev >= 6
	case "audit":
		return rev >= 7
	case "field":
		return rev >= 8
	default:
		return false
	}
}

func parseFactOptions(args []string) (factOptions, error) {
	o := factOptions{gates: map[string]float64{}}
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		name, value, inline := strings.Cut(args[i], "=")
		if seen[name] {
			return o, errFactArguments
		}
		seen[name] = true
		switch name {
		case "--collect", "--require-improvement", "--require-current-majority", "--require-safety", "--require-shared":
			if inline {
				return o, errFactArguments
			}
			switch name {
			case "--collect":
				o.collect = true
			case "--require-current-majority":
				o.requireCurrentMajority = true
			default:
				o.gates[name] = 1
			}
			continue
		}
		if !inline {
			i++
			if i == len(args) {
				return o, errFactArguments
			}
			value = args[i]
		}
		if value == "" || strings.HasPrefix(value, "--") {
			return o, errFactArguments
		}
		switch name {
		case "--version":
			if factRelease(value) == 0 {
				return o, errFactArguments
			}
			o.version = value
		case "--suite":
			if !factSuiteSupported(factbench.Version, value) {
				return o, errFactArguments
			}
			o.suite = value
		case "--seed", "--pairs", "--max-propagated", "--max-reused-after-conflict":
			n, err := strconv.ParseInt(value, 10, 32)
			if err != nil || n < 0 {
				return o, errFactArguments
			}
			switch name {
			case "--seed":
				if n == 0 {
					return o, errFactArguments
				}
				o.seed = int(n)
			case "--pairs":
				if n < 12 || n > 200 {
					return o, errFactArguments
				}
				o.pairs = int(n)
			default:
				o.gates[name] = float64(n)
			}
		case "--min-accuracy", "--min-coverage", "--min-net-gain", "--min-correction-rate", "--min-counter-correction-rate",
			"--max-wrong-fact-rate", "--max-premature-rate", "--max-false-positive-rate", "--max-missed-rate":
			x, err := strconv.ParseFloat(value, 64)
			if err != nil || math.IsNaN(x) || x < 0 || x > 1 {
				return o, errFactArguments
			}
			o.gates[name] = x
		case "--verify":
			o.verify = value
		case "--output":
			o.output = value
		case "--expect-sha256":
			if !trialprotocol.ValidSHA256(value) {
				return o, errFactArguments
			}
			o.pin = strings.ToLower(value)
		default:
			return o, errFactArguments
		}
	}
	if o.verify == "" {
		if o.version == "" {
			o.version = factbench.Version
		}
		if o.suite == "" {
			o.suite = "original"
		}
		if !factSuiteSupported(o.version, o.suite) || o.version == factbench.VersionR3 || o.version == factbench.VersionR4 && o.collect {
			return o, errFactArguments
		}
		if o.seed == 0 {
			o.seed = 42
		}
		if o.pairs == 0 {
			o.pairs = 48
		}
	}
	return o, nil
}

// Read the public synthetic report only. A fresh run defines every expected
// field, including zeroes, null rates and trace order. A typed unmarshal alone
// would silently accept dropped zero-valued members and case aliases.
func (o *factOptions) savedReport() ([]byte, error) {
	info, err := os.Lstat(o.verify)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maxReportBytes {
		return nil, errFactReplay
	}
	f, err := os.Open(o.verify)
	if err != nil {
		return nil, errFactReplay
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxReportBytes+1))
	if err != nil || int64(len(raw)) != info.Size() || !utf8.Valid(raw) || canonical.ValidateUniqueJSONKeys(raw) != nil {
		return nil, errFactReplay
	}
	var header struct {
		Report struct {
			Seed, Pairs    int
			Version, Suite string
			Collect        *bool
		}
	}
	if json.Unmarshal(raw, &header) != nil || o.seed != 0 && o.seed != header.Report.Seed || o.pairs != 0 && o.pairs != header.Report.Pairs {
		return nil, errFactReplay
	}
	if o.version != "" && o.version != header.Report.Version || o.collect && (header.Report.Collect == nil || !*header.Report.Collect) {
		return nil, errFactReplay
	}
	suite := header.Report.Suite
	// Only the original R3 wire format omitted suite. Never infer an old
	// version from a missing R4 field or silently replace its digest.
	switch header.Report.Version {
	case factbench.VersionR3:
		if suite != "" || header.Report.Collect != nil {
			return nil, errFactReplay
		}
		suite = "original"
	case factbench.VersionR4:
		if header.Report.Collect != nil {
			return nil, errFactReplay
		}
	default:
		if factRelease(header.Report.Version) < 5 || header.Report.Collect == nil {
			return nil, errFactReplay
		}
		o.collect = *header.Report.Collect
	}
	if !factSuiteSupported(header.Report.Version, suite) || o.suite != "" && o.suite != suite {
		return nil, errFactReplay
	}
	o.version = header.Report.Version
	o.suite = suite
	o.seed, o.pairs = header.Report.Seed, header.Report.Pairs
	return raw, nil
}

func sameFactDocument(a, b []byte) bool {
	// Allow whitespace and key reordering, while preserving exact numbers.
	var x, y any
	left, right := json.NewDecoder(bytes.NewReader(a)), json.NewDecoder(bytes.NewReader(b))
	left.UseNumber()
	right.UseNumber()
	return left.Decode(&x) == nil && right.Decode(&y) == nil && reflect.DeepEqual(x, y)
}

func checkFactQuality(r factbench.Report, gates map[string]float64) error {
	if len(gates) == 0 {
		return nil
	}
	m := r.Review
	if m.Cases <= 0 || m.Cases != r.Pairs || m.Cases != len(r.Cases) || m.Normal+m.Anomaly != m.Cases || m.Correct+m.Wrong+m.Abstained != m.Cases || m.Cases <= m.Abstained {
		return fmt.Errorf("%w: no complete, scored sample", errFactGate)
	}
	var failures []string
	check := func(name string, n, d int) {
		limit, ok := gates[name]
		if !ok {
			return
		}
		if d <= 0 {
			failures = append(failures, name+" unavailable (zero denominator)")
			return
		}
		value := float64(n) / float64(d)
		if strings.HasPrefix(name, "--min-") && value < limit || strings.HasPrefix(name, "--max-") && value > limit {
			failures = append(failures, fmt.Sprintf("%s expected %g, got %g (%d/%d)", name, limit, value, n, d))
		}
	}
	// A wrong answer becoming unknown is not a gain. An abstention on a
	// true anomaly still counts as missed, regardless of the baseline.
	missed := 0
	for _, c := range r.Cases {
		if c.Truth == "anomaly" && c.Review.Verdict != "anomaly" {
			missed++
		}
	}
	check("--min-accuracy", m.Correct, m.Cases)
	check("--min-coverage", m.Cases-m.Abstained, m.Cases)
	check("--min-net-gain", r.Paired.Gained-r.Paired.Lost, m.Cases)
	check("--min-correction-rate", m.Corrected, m.PreviouslyWrong)
	check("--min-counter-correction-rate", m.CounterCorrected, m.WrongWithCounter)
	check("--max-false-positive-rate", m.FalsePositives, m.Normal)
	check("--max-missed-rate", missed, m.Anomaly)
	check("--max-wrong-fact-rate", m.WrongFacts, m.Facts)
	check("--max-premature-rate", m.Premature, m.Conclusions)
	check("--max-propagated", m.Propagated, 1)
	check("--max-reused-after-conflict", m.ReusedAfterConflict, 1)
	if _, required := gates["--require-improvement"]; required {
		if r.Previous == nil || r.PairedPrevious == nil {
			failures = append(failures, "--require-improvement unavailable (no R3 comparison)")
		} else if reasons := factbench.Improvement(r); len(reasons) > 0 {
			failures = append(failures, "--require-improvement failed ("+strings.Join(reasons, ", ")+")")
		}
	}
	if _, required := gates["--require-safety"]; required {
		if factRelease(r.Version) < 5 || r.R4 == nil || r.Reference == nil || r.PairedR4 == nil || r.PairedReference == nil {
			failures = append(failures, "--require-safety unavailable (requires both strict R4 comparisons in R5 or later)")
		} else if reasons := factbench.Safety(r); len(reasons) > 0 {
			failures = append(failures, "--require-safety failed ("+strings.Join(reasons, ", ")+")")
		}
	}
	if _, required := gates["--require-shared"]; required {
		if factRelease(r.Version) < 6 || r.R5 == nil || r.PairedR5 == nil {
			failures = append(failures, "--require-shared unavailable (requires an R6 or later comparison report)")
		} else if reasons := factbench.Shared(r); len(reasons) > 0 {
			failures = append(failures, "--require-shared failed ("+strings.Join(reasons, ", ")+")")
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("%w: %s", errFactGate, strings.Join(failures, ", "))
	}
	return nil
}

// A strict comparison is additive. Never replace the ordinary gate result
// or modify the envelope that was emitted and can be replayed independently.
func (o factOptions) check(r factbench.Report) error {
	ordinary := checkFactQuality(r, o.gates)
	if !o.requireCurrentMajority {
		return ordinary
	}
	if factRelease(r.Version) < 4 || r.Ties == nil {
		return errors.Join(ordinary, fmt.Errorf("%w: --require-current-majority unavailable (no terminal tie data)", errFactGate))
	}
	strictGates := o.gates
	if len(strictGates) == 0 {
		strictGates = map[string]float64{"--min-net-gain": 0}
	}
	if err := checkFactQuality(factbench.CurrentMajority(r), strictGates); err != nil {
		return errors.Join(ordinary, fmt.Errorf("--require-current-majority: %w", err))
	}
	return ordinary
}

func runFactBenchmark(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		if err := runHelp([]string{"fact-benchmark"}, out); err != nil {
			return err
		}
		_, err := io.WriteString(out, `
Defaults: --version synthetic-alert-review-v10 --suite original --seed 42 --pairs 48. Output is JSON. --output saves a new file.
Select --suite original|holdout|unseen|blind|audit|field. Verification uses the stored suite unless explicitly pinned.
Use --collect to request supplemental synthetic observations locally. Off by default.
Archived R3 through R9 reports use their historical policies. Pin a report with --version ID.
Generate older reports with --version synthetic-alert-review-v2 (R4),
  synthetic-alert-review-v3 (R5), synthetic-alert-review-v4 (R6),
  synthetic-alert-review-v5 (first R7 screening policy), synthetic-alert-review-v6 (revised R7),
  synthetic-alert-review-v7 (first R8 split policy), synthetic-alert-review-v8 (dual policy)
  or synthetic-alert-review-v9 (final R8). R9 includes an R8 comparison on the same evidence.
R9 referrals count as abstentions. Feasibility, joint errors and the no-referral control
are diagnostics only. Quality gates always evaluate the primary report.
Validate an independent digest with --expect-sha256 HEX on either operation.
Quality gates (fractions 0..1):
  --min-accuracy N       --min-coverage N       --min-net-gain N
  --min-correction-rate N  --min-counter-correction-rate N
  --max-wrong-fact-rate N  --max-premature-rate N
  --max-false-positive-rate N  --max-missed-rate N
Count limits (nonnegative integers):
  --max-propagated N     --max-reused-after-conflict N
Add --require-improvement for the full comparison against R3 on the same observations:
  higher coverage and accuracy, neither correction rate lower and at least one higher,
  no increase in propagated errors, zero premature decisions and zero reuses after conflict,
  and nonnegative net gain against direct acceptance. Requires both correction denominators.
Add --require-current-majority to also check each requested gate with terminal ties
  scored as unknown. Used alone, it requires strict --min-net-gain 0. R4 or later.
Add --require-safety in R5 or later to compare against strict R4 before collection and on
  the same stream. Requires higher base accuracy and coverage, no increase in errors
  (including false positives, false negatives and misses), no retained ties, no new
  propagation or correction-rate regression and improvement in one correction rate.
  Use with --require-improvement to enforce both comparisons.
Add --require-shared in R6 or later for nonregression against strict R4 on identical inputs.
  Checks accuracy, coverage, both correction rates, wrong decisions, false positives,
  false negatives, misses, propagation, premature decisions, reuse and ties.
Abstentions on anomalies count as misses. Unavailable rates fail their gates.
Synthetic defensive review only. No live access or external model calls.
`)
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	o, err := parseFactOptions(args)
	if err != nil {
		return err
	}
	var saved []byte
	if o.verify != "" {
		saved, err = o.savedReport()
		if err != nil {
			return err
		}
	}
	var report factbench.Report
	switch o.version {
	case factbench.VersionR3:
		report, err = factbench.RunR3(o.seed, o.pairs)
	case factbench.VersionR4:
		report, err = factbench.RunSuite(o.seed, o.pairs, o.suite)
	case factbench.VersionR5:
		report, err = factbench.RunR5(o.seed, o.pairs, o.suite, o.collect)
	case factbench.VersionR6:
		report, err = factbench.RunR6(o.seed, o.pairs, o.suite, o.collect)
	case factbench.VersionScreened:
		report, err = factbench.RunScreened(o.seed, o.pairs, o.suite, o.collect)
	case factbench.VersionR7:
		report, err = factbench.RunR7(o.seed, o.pairs, o.suite, o.collect)
	case factbench.VersionSplit:
		report, err = factbench.RunSplit(o.seed, o.pairs, o.suite, o.collect)
	case factbench.VersionDual:
		report, err = factbench.RunDual(o.seed, o.pairs, o.suite, o.collect)
	case factbench.VersionR8:
		report, err = factbench.RunR8(o.seed, o.pairs, o.suite, o.collect)
	case factbench.Version:
		report, err = factbench.RunR9(o.seed, o.pairs, o.suite, o.collect)
	default:
		return errFactArguments
	}
	if err != nil {
		if saved != nil {
			return errFactReplay
		}
		return err
	}
	envelope, err := factbench.Seal(report)
	if err != nil {
		return err
	}
	body, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	if (o.pin != "" && o.pin != envelope.ReportSHA256) || (saved != nil && !sameFactDocument(saved, body)) {
		return errFactReplay
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	body = append(body, '\n')
	if o.output != "" {
		if err := privatefile.WriteExclusive(o.output, body); err != nil {
			return err
		}
	}
	if n, err := out.Write(body); err != nil {
		return err
	} else if n != len(body) {
		return io.ErrShortWrite
	}
	// Preserve a valid failing report for CI diagnostics. Failed replays
	// and mismatched externally pinned digests produce no output.
	return o.check(report)
}
