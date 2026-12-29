package control

import (
	"database/sql"
	"net/http"
	"slices"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/factbench"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

type factBenchmarkInput struct {
	Seed  int    `json:"seed"`
	Pairs int    `json:"pairs"`
	Suite string `json:"suite,omitempty"`
}

// A reference only binds a synthetic trace to a reproducible benchmark arm.
// There is no external report, agent execution or authorization implied.
type factBenchmarkRef struct {
	factBenchmarkInput
	CaseID       int    `json:"case_id"`
	Arm          string `json:"arm"`
	ReportSHA256 string `json:"report_sha256"`
	Version      string `json:"version,omitempty"`
	Collect      *bool  `json:"collect,omitempty"`
}

func (ref factBenchmarkRef) matches(trace factTrace) bool {
	if trace.Source != "synthetic" || ref.CaseID < 1 || ref.CaseID > ref.Pairs || !trialprotocol.ValidSHA256(ref.ReportSHA256) {
		return false
	}
	var report factbench.Report
	var err error
	switch ref.Version {
	case "", factbench.VersionR3:
		if ref.Collect != nil || ref.Arm == "r4" || ref.Suite != "" || ref.Arm == "previous" {
			return false
		}
		report, err = factbench.RunR3(ref.Seed, ref.Pairs)
	case factbench.VersionR4:
		if ref.Collect != nil || ref.Arm == "r4" {
			return false
		}
		report, err = factbench.RunSuite(ref.Seed, ref.Pairs, ref.Suite)
	case factbench.Version, factbench.VersionR8, factbench.VersionSplit, factbench.VersionDual, factbench.VersionR7, factbench.VersionScreened, factbench.VersionR6, factbench.VersionR5:
		if ref.Collect == nil {
			return false
		}
		if ref.Version == factbench.VersionR5 {
			report, err = factbench.RunR5(ref.Seed, ref.Pairs, ref.Suite, *ref.Collect)
		} else if ref.Version == factbench.VersionR6 {
			report, err = factbench.RunR6(ref.Seed, ref.Pairs, ref.Suite, *ref.Collect)
		} else if ref.Version == factbench.VersionScreened {
			report, err = factbench.RunScreened(ref.Seed, ref.Pairs, ref.Suite, *ref.Collect)
		} else if ref.Version == factbench.VersionR7 {
			report, err = factbench.RunR7(ref.Seed, ref.Pairs, ref.Suite, *ref.Collect)
		} else if ref.Version == factbench.VersionSplit {
			report, err = factbench.RunSplit(ref.Seed, ref.Pairs, ref.Suite, *ref.Collect)
		} else if ref.Version == factbench.VersionDual {
			report, err = factbench.RunDual(ref.Seed, ref.Pairs, ref.Suite, *ref.Collect)
		} else if ref.Version == factbench.VersionR8 {
			report, err = factbench.RunR8(ref.Seed, ref.Pairs, ref.Suite, *ref.Collect)
		} else {
			report, err = factbench.RunR9(ref.Seed, ref.Pairs, ref.Suite, *ref.Collect)
		}
	default:
		return false
	}
	if err != nil {
		return false
	}
	run, err := factbench.Seal(report)
	if err != nil || run.ReportSHA256 != ref.ReportSHA256 {
		return false
	}
	c := report.Cases[ref.CaseID-1]
	// Resolve against the replayed report itself. Older reports lack
	// later controls, and an unknown name must never fall back to baseline.
	arm := map[string]*factbench.Arm{
		"baseline": &c.Baseline, "review": &c.Review, "previous": c.Previous,
		"r4": c.R4, "r5": c.R5, "r6": c.R6, "r7": c.R7, "r8": c.R8, "quorum": c.Quorum,
	}[ref.Arm]
	if arm == nil {
		return false
	}
	expected := arm.Trace
	return c.ID == ref.CaseID && expected.Source == trace.Source &&
		slices.EqualFunc(expected.Steps, trace.Steps, func(a, b factbench.Step) bool {
			return a.Kind == b.Kind && a.Target == b.Target && a.Proof == b.Proof && slices.Equal(a.Uses, b.Uses)
		})
}

func (s *Server) runFactBenchmark(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var in struct {
		factBenchmarkInput
		Version string `json:"version,omitempty"`
		Collect bool   `json:"collect"`
	}
	if !api.DecodeJSON(w, r, &in, 1024) {
		return
	}
	if in.Suite == "" {
		in.Suite = "original"
	}
	var report factbench.Report
	var err error
	switch {
	case in.Version == factbench.VersionR4 && !in.Collect:
		report, err = factbench.RunSuite(in.Seed, in.Pairs, in.Suite)
	case in.Version == factbench.VersionR5:
		report, err = factbench.RunR5(in.Seed, in.Pairs, in.Suite, in.Collect)
	case in.Version == factbench.VersionR6:
		report, err = factbench.RunR6(in.Seed, in.Pairs, in.Suite, in.Collect)
	case in.Version == factbench.VersionScreened:
		report, err = factbench.RunScreened(in.Seed, in.Pairs, in.Suite, in.Collect)
	case in.Version == factbench.VersionR7:
		report, err = factbench.RunR7(in.Seed, in.Pairs, in.Suite, in.Collect)
	case in.Version == factbench.VersionSplit:
		report, err = factbench.RunSplit(in.Seed, in.Pairs, in.Suite, in.Collect)
	case in.Version == factbench.VersionDual:
		report, err = factbench.RunDual(in.Seed, in.Pairs, in.Suite, in.Collect)
	case in.Version == factbench.VersionR8:
		report, err = factbench.RunR8(in.Seed, in.Pairs, in.Suite, in.Collect)
	case in.Version == "" || in.Version == factbench.Version:
		report, err = factbench.RunR9(in.Seed, in.Pairs, in.Suite, in.Collect)
	default:
		api.Error(w, 422, "invalid_fact_benchmark")
		return
	}
	if err != nil {
		api.Error(w, 422, "invalid_fact_benchmark")
		return
	}
	run, err := factbench.Seal(report)
	if err != nil {
		s.storageError(w, err)
		return
	}
	// No synthetic events enter site timelines, alerts, or the AI trial ledger.
	if err := s.Store.Write(r.Context(), func(tx *sql.Tx) error {
		detail := map[string]any{
			"source": "synthetic", "report_sha256": run.ReportSHA256, "version": report.Version,
			"seed": report.Seed, "pairs": report.Pairs, "baseline_correct": report.Baseline.Correct,
			"review_correct": report.Review.Correct, "review_abstained": report.Review.Abstained,
			"suite": report.Suite, "previous_correct": report.Previous.Correct, "held_tie": report.Ties.Held,
			"improvement_failures":      *report.ImprovementFailures,
			"current_majority_correct":  report.Current.Metrics.Correct,
			"current_majority_failures": report.Current.ImprovementFailures,
		}
		if report.Collection != nil {
			detail["collect"] = *report.Collect
			detail["collection"] = report.Collection
			detail["safety_failures"] = *report.SafetyFailures
			if report.R5 != nil {
				detail["shared_failures"] = *report.SharedFailures
				detail["r5_same_correct"] = report.R5.Correct
				detail["limits"] = report.Limits
				if report.R6 != nil {
					detail["reliability"] = report.Reliability
					detail["r6_same_correct"] = report.R6.Correct
					if report.R7 != nil {
						detail["r7_same_correct"] = report.R7.Correct
						if report.R8 != nil {
							detail["r8_same_correct"] = report.R8.Correct
							detail["joint"] = report.Joint
							detail["feasibility"] = report.Feasibility
							detail["quorum"] = report.Quorum
						}
						detail["recovery"] = report.Recovery
						detail["calibration"] = report.Calibration
					}
				}
			}
			detail["r4_same_correct"] = report.R4.Correct
			detail["r4_original_correct"] = report.Reference.Correct
		}
		return s.Store.Audit(r.Context(), tx, "trial_fact_benchmark", detail)
	}); err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, http.StatusOK, run)
}
