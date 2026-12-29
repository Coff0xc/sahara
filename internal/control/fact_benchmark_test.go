package control

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/factbench"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

func TestFactBenchmarkIsolationAndBinding(t *testing.T) {
	f := newControlFixture(t)
	const path = "/api/v1/ai-trials/fact-benchmark"
	const review = "/api/v1/ai-trials/fact-review"
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	auditor := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Auditor))
	in := factBenchmarkInput{Seed: 42, Pairs: 48}
	automationRequest(t, f, "POST", path, f.node, in, 401)
	automationRequest(t, f, "POST", path, analyst, in, 403)
	automationRequest(t, f, "POST", path, f.admin, map[string]any{"seed": 42, "pairs": 48, "source": "authorized"}, 422)
	automationRequest(t, f, "POST", path, f.admin, factBenchmarkInput{Seed: 42, Pairs: 201}, 422)
	automationRequest(t, f, "POST", path, f.admin, factBenchmarkInput{Seed: 42, Pairs: 48, Suite: "unknown"}, 422)
	response := f.request(t, "POST", path, auditor, in)
	var run factbench.Envelope
	if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" ||
		json.Unmarshal(response.Body.Bytes(), &run) != nil || len(run.Report.Cases) != in.Pairs {
		t.Fatal("invalid report", response.Code, response.Body.Len())
	}
	raw, err := json.Marshal(run.Report)
	if err != nil || run.ReportSHA256 != trialprotocol.HashHex(raw) {
		t.Fatal("report digest", err)
	}
	var ref factBenchmarkRef
	var request struct {
		factbench.Trace
		Benchmark factBenchmarkRef `json:"benchmark"`
	}
	for _, c := range run.Report.Cases {
		if c.Review.Metrics.Corrected == 1 {
			request.Trace = c.Review.Trace
			in.Suite = run.Report.Suite
			ref = factBenchmarkRef{in, c.ID, "review", run.ReportSHA256, run.Report.Version, run.Report.Collect}
			break
		}
	}
	if ref.CaseID == 0 {
		t.Fatal("no correction to review")
	}
	request.Benchmark = ref
	var result struct {
		Benchmark   factBenchmarkRef `json:"benchmark"`
		TraceSHA256 string           `json:"trace_sha256"`
		Assessment  factAssessment   `json:"assessment"`
	}
	body := automationRequest(t, f, "POST", review, auditor, request, 200)
	trace, _ := json.Marshal(request.Trace)
	if json.Unmarshal(body, &result) != nil || !reflect.DeepEqual(result.Benchmark, ref) || result.TraceSHA256 != trialprotocol.HashHex(trace) ||
		result.Assessment.Outcome != "reassessed" || len(result.Assessment.Withdrawn) == 0 {
		t.Fatal("correction missing from review", string(body))
	}
	request.Benchmark.Arm = "baseline"
	automationRequest(t, f, "POST", review, auditor, request, 409)
	request.Benchmark = ref
	request.Benchmark.Seed++
	automationRequest(t, f, "POST", review, auditor, request, 409)
	request.Benchmark = ref
	request.Steps = append(request.Steps, factbench.Step{Kind: "fact"})
	automationRequest(t, f, "POST", review, auditor, request, 409)
	request.Steps = request.Steps[:len(request.Steps)-1]
	request.Benchmark.ReportSHA256 = strings.Repeat("d", 64)
	automationRequest(t, f, "POST", review, auditor, request, 409)
	db := f.server.Store.DB
	var records, audits, linked int
	err = db.QueryRow(`SELECT (SELECT count(*) FROM events)+(SELECT count(*) FROM investigation_cases)+(SELECT count(*) FROM alerts),
        (SELECT count(*) FROM audit WHERE action IN ('trial_fact_benchmark','trial_fact_review')),
        (SELECT count(*) FROM audit WHERE action='trial_fact_review' AND json_extract(detail,'$.benchmark.report_sha256')=? AND json_extract(detail,'$.trace_sha256')=?)`,
		run.ReportSHA256, result.TraceSHA256).Scan(&records, &audits, &linked)
	if err != nil || records != 0 || audits != 2 || linked != 1 {
		t.Fatal("site isolation", records, audits, linked, err)
	}
	if _, err = os.Stat(filepath.Join(f.config.StateDir, "trials.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("synthetic report entered trial ledger", err)
	}
}

func TestFactBenchmarkVersionedReview(t *testing.T) {
	f := newControlFixture(t)
	const endpoint = "/api/v1/ai-trials/fact-review"
	var in struct {
		factbench.Trace
		Benchmark factBenchmarkRef `json:"benchmark"`
	}
	old, err := factbench.RunR3(42, 48)
	if err != nil {
		t.Fatal(err)
	}
	in.Trace = old.Cases[3].Review.Trace
	// This pin belongs to the archived Chrome download from R3. The
	// original reference lacks both version and suite.
	in.Benchmark = factBenchmarkRef{factBenchmarkInput: factBenchmarkInput{Seed: 42, Pairs: 48}, CaseID: 4, Arm: "review", ReportSHA256: "84009ec85a83a5929d3100cfe17930988006a4821bf61472ef67ca7febc2f676"}
	automationRequest(t, f, "POST", endpoint, f.admin, in, 200)
	in.Benchmark.Arm = "previous"
	automationRequest(t, f, "POST", endpoint, f.admin, in, 409)
	report, err := factbench.Run(42, 48)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := factbench.Seal(report)
	if err != nil {
		t.Fatal(err)
	}
	in.Benchmark.Version, in.Benchmark.Suite, in.Benchmark.ReportSHA256 = report.Version, report.Suite, sealed.ReportSHA256
	automationRequest(t, f, "POST", endpoint, f.admin, in, 200)
	in.Benchmark.Suite = "holdout"
	automationRequest(t, f, "POST", endpoint, f.admin, in, 409)
	in.Benchmark.Suite = report.Suite
	in.Benchmark.Version = ""
	automationRequest(t, f, "POST", endpoint, f.admin, in, 409)
}

func TestFactBenchmarkIndependentEvidence(t *testing.T) {
	f := newControlFixture(t)
	const endpoint = "/api/v1/ai-trials/fact-benchmark"
	const review = "/api/v1/ai-trials/fact-review"
	for _, collect := range []bool{false, true} {
		in := factBenchmarkInput{Seed: 85, Pairs: 20, Suite: "unseen"}
		body := map[string]any{"version": factbench.VersionR5, "suite": in.Suite, "pairs": in.Pairs, "seed": in.Seed, "collect": collect}
		var saved factbench.Envelope
		resp := automationRequest(t, f, "POST", endpoint, f.admin, body, 200)
		if err := json.Unmarshal(resp, &saved); err != nil {
			t.Fatal(err)
		}
		r, err := factbench.RunR5(in.Seed, in.Pairs, in.Suite, collect)
		if err != nil {
			t.Fatal(err)
		}
		expected, err := factbench.Seal(r)
		if err != nil || !reflect.DeepEqual(saved, expected) {
			t.Fatal("API and offline reports differ", err)
		}
		c := r.Cases[0]
		var request struct {
			factbench.Trace
			Benchmark factBenchmarkRef `json:"benchmark"`
		}
		for name, arm := range map[string]factbench.Arm{"r4": *c.R4, "previous": *c.Previous, "review": c.Review, "baseline": c.Baseline} {
			request.Trace = arm.Trace
			request.Benchmark = factBenchmarkRef{in, c.ID, name, saved.ReportSHA256, r.Version, r.Collect}
			automationRequest(t, f, "POST", review, f.admin, request, 200)
			request.Benchmark.Collect = nil
			automationRequest(t, f, "POST", review, f.admin, request, 409)
			other := !collect
			request.Benchmark.Collect = &other
			automationRequest(t, f, "POST", review, f.admin, request, 409)
		}
		for _, version := range []string{"unknown", factbench.VersionR4} {
			body["version"] = version
			automationRequest(t, f, "POST", endpoint, f.admin, body, 422)
		}
		var count int
		err = f.server.Store.DB.QueryRow(`SELECT count(*) FROM audit WHERE action='trial_fact_benchmark'
     AND json_extract(detail,'$.report_sha256')=? AND json_extract(detail,'$.collect')=?
     AND json_extract(detail,'$.collection.reserve_sha256')=?`, saved.ReportSHA256, collect, r.Collection.ReserveSHA256).Scan(&count)
		if err != nil || count != 1 {
			t.Fatalf("Missing audited evidence selection: %v (%d)", err, count)
		}
	}
}

func TestFactBenchmarkSettledReview(t *testing.T) {
	f := newControlFixture(t)
	const endpoint = "/api/v1/ai-trials/fact-benchmark"
	const review = "/api/v1/ai-trials/fact-review"
	for _, collect := range []bool{false, true} {
		in := factBenchmarkInput{Seed: 26941, Pairs: 80, Suite: "blind"}
		body := map[string]any{"version": factbench.VersionR6, "seed": in.Seed, "pairs": in.Pairs, "suite": in.Suite, "collect": collect}
		var e factbench.Envelope
		if err := json.Unmarshal(automationRequest(t, f, "POST", endpoint, f.admin, body, 200), &e); err != nil {
			t.Fatal(err)
		}
		r := e.Report
		if r.Version != factbench.VersionR6 || r.Collect == nil || *r.Collect != collect || r.R5 == nil || r.Limits == nil || r.SharedFailures == nil {
			t.Fatal("lost comparisons")
		}
		local, err := factbench.RunR6(in.Seed, in.Pairs, in.Suite, collect)
		if err != nil || !reflect.DeepEqual(local, r) {
			t.Fatal("wire mismatch", err)
		}
		var request struct {
			factbench.Trace
			Benchmark factBenchmarkRef `json:"benchmark"`
		}
		bound := false
		for _, c := range r.Cases {
			if len(c.Review.Timeline) == len(c.Events) {
				continue
			}
			last := c.Review.Timeline[len(c.Events)]
			if last.Action != "settle" || last.Event != 0 || last.Verdict != c.Review.Verdict {
				t.Fatal(last)
			}
			for arm, trace := range map[string]factbench.Trace{"review": c.Review.Trace, "r5": c.R5.Trace, "r4": c.R4.Trace} {
				request.Trace = trace
				request.Benchmark = factBenchmarkRef{in, c.ID, arm, e.ReportSHA256, r.Version, r.Collect}
				automationRequest(t, f, "POST", review, f.admin, request, 200)
				request.Benchmark.Version = factbench.VersionR5
				automationRequest(t, f, "POST", review, f.admin, request, 409)
			}
			bound = true
			break
		}
		if !bound {
			t.Fatal("close frame not exercised")
		}
		var n int
		err = f.server.Store.DB.QueryRow(`SELECT count(*) FROM audit WHERE action='trial_fact_benchmark'
          AND json_extract(detail,'$.report_sha256')=? AND json_extract(detail,'$.limits.settled')=?
          AND json_extract(detail,'$.r5_same_correct')=? AND json_type(detail,'$.shared_failures')='array'`,
			e.ReportSHA256, r.Limits.Settled, r.R5.Correct).Scan(&n)
		if err != nil || n != 1 {
			t.Fatal("missing audit record", n, err)
		}
		body["version"] = factbench.VersionR5
		automationRequest(t, f, "POST", endpoint, f.admin, body, 422)
	}
}

func TestFactBenchmarkReliabilityBinding(t *testing.T) {
	f := newControlFixture(t)
	const run = "/api/v1/ai-trials/fact-benchmark"
	const check = "/api/v1/ai-trials/fact-review"
	in := factBenchmarkInput{Seed: 667, Pairs: 48, Suite: "audit"}
	for _, v := range []string{factbench.VersionScreened, factbench.VersionR7, factbench.VersionSplit, factbench.VersionDual, factbench.VersionR8, factbench.Version} {
		params := map[string]any{"seed": in.Seed, "pairs": in.Pairs, "suite": in.Suite, "version": v, "collect": true}
		var result factbench.Envelope
		if err := json.Unmarshal(automationRequest(t, f, "POST", run, f.admin, params, 200), &result); err != nil {
			t.Fatal(err)
		}
		r := result.Report
		if r.Version != v || r.R6 == nil || r.PairedR6 == nil || r.Reliability == nil || r.Reliability.Assessed < r.Pairs ||
			(r.Reliability.Limited != nil) != (v != factbench.VersionScreened) {
			t.Fatalf("incomplete %s evidence", v)
		}
		c := r.Cases[0]
		if c.Reliability == nil || c.Reliability.Sources[0].History != 0 {
			t.Fatal("cross-request training")
		}
		var req struct {
			factbench.Trace
			Benchmark factBenchmarkRef `json:"benchmark"`
		}
		arms := map[string]factbench.Arm{"review": c.Review, "r6": *c.R6}
		if v == factbench.Version || v == factbench.VersionR8 || v == factbench.VersionDual || v == factbench.VersionSplit {
			if c.R7 == nil || r.R7 == nil || r.Recovery == nil || r.Calibration == nil || r.PairedR7 == nil || c.RawMetrics == nil || c.R7Reliability == nil {
				t.Fatal("missing R8 controls")
			}
			arms["r7"] = *c.R7
			var n int
			err := f.server.Store.DB.QueryRow(`SELECT count(*) FROM audit WHERE action='trial_fact_benchmark'
				AND json_extract(detail,'$.report_sha256')=? AND json_extract(detail,'$.r7_same_correct')=?
				AND json_extract(detail,'$.recovery.r7.common')=? AND json_extract(detail,'$.calibration.review.assessed')=?`,
				result.ReportSHA256, r.R7.Correct, r.Recovery.R7.Common, r.Calibration.Review.Assessed).Scan(&n)
			if err != nil || n != 1 {
				t.Fatal(n, err)
			}
		}
		if v == factbench.Version {
			if r.R8 == nil || c.R8 == nil || r.PairedR8 == nil || r.Recovery.R8 == nil || r.Calibration.R8 == nil || c.R8Reliability == nil || c.Quorum == nil || r.Quorum == nil || c.Joint == nil || r.Joint == nil || r.Feasibility == nil {
				t.Fatal("missing R9 controls")
			}
			arms["r8"], arms["quorum"] = *c.R8, *c.Quorum
			var n int
			err := f.server.Store.DB.QueryRow(`SELECT count(*) FROM audit WHERE action='trial_fact_benchmark'
				AND json_extract(detail,'$.report_sha256')=? AND json_extract(detail,'$.r8_same_correct')=?
				AND json_extract(detail,'$.joint.hits')=? AND json_extract(detail,'$.feasibility.max_decided')=?
				AND json_extract(detail,'$.quorum.metrics.correct')=?`, result.ReportSHA256, r.R8.Correct, r.Joint.Hits, r.Feasibility.MaxDecided, r.Quorum.Metrics.Correct).Scan(&n)
			if err != nil || n != 1 {
				t.Fatal(n, err)
			}
		}
		for name, arm := range arms {
			req.Trace = arm.Trace
			req.Benchmark = factBenchmarkRef{in, c.ID, name, result.ReportSHA256, r.Version, r.Collect}
			automationRequest(t, f, "POST", check, f.admin, req, 200)
			if v == factbench.Version {
				req.Benchmark.Version = factbench.VersionScreened
			} else {
				req.Benchmark.Version = factbench.Version
			}
			automationRequest(t, f, "POST", check, f.admin, req, 409)
		}
		var records int
		err := f.server.Store.DB.QueryRow(`SELECT count(*) FROM audit WHERE action='trial_fact_benchmark'
          AND json_extract(detail,'$.report_sha256')=? AND json_extract(detail,'$.reliability.assessed')=?
          AND json_extract(detail,'$.r6_same_correct')=?`, result.ReportSHA256, r.Reliability.Assessed, r.R6.Correct).Scan(&records)
		if err != nil || records != 1 {
			t.Fatal(records, err)
		}
		params["version"] = factbench.VersionR6
		automationRequest(t, f, "POST", run, f.admin, params, 422)
	}
}

// Independently walk all arms. The reviewer never receives case truth.
// Its conflict lineage must agree with the score.
func TestFactBenchmarkTraceParity(t *testing.T) {
	for _, in := range []factBenchmarkInput{{1, 200, "original"}, {42, 200, "original"}, {999, 200, "original"}, {2147483647, 200, "original"}, {198211458, 200, "holdout"}, {2050051453, 200, "unseen"}, {52691, 200, "blind"}, {973157, 200, "audit"}, {731, 200, "field"}} {
		seed := in.Seed
		var historical factbench.Report
		if in.Suite != "unseen" && in.Suite != "blind" && in.Suite != "audit" && in.Suite != "field" {
			var err error
			historical, err = factbench.RunSuite(seed, in.Pairs, in.Suite)
			if err != nil {
				t.Fatal(err)
			}
		}
		for _, collect := range []bool{false, true} {
			report, err := factbench.RunR9(seed, in.Pairs, in.Suite, collect)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range report.Cases {
				arms := map[string]factbench.Arm{"r8": *c.R8, "quorum": *c.Quorum, "r7": *c.R7, "r6": *c.R6, "r5": *c.R5, "baseline": c.Baseline, "review": c.Review, "previous": *c.Previous, "strictR4": *c.R4}
				if in.Suite != "unseen" && in.Suite != "blind" && in.Suite != "audit" && in.Suite != "field" && !collect {
					// Include the historical (tie-retaining) arm in addition to strict R4.
					arms["r4Published"] = historical.Cases[c.ID-1].Review
				}
				for name, arm := range arms {
					trace := factTrace{Source: arm.Trace.Source, Steps: arm.Trace.Steps}
					a, bad := trace.assess()
					reuses := 0
					for _, decision := range a.Conclusions {
						if len(decision.Conflicted) > 0 {
							reuses++
						}
					}
					if bad != 0 || len(a.Conclusions) != arm.Metrics.Conclusions || reuses != arm.Metrics.ReusedAfterConflict {
						t.Fatalf("seed %d case %d %s %s invalid step %d, %d decisions, %d contested, metrics %+v", seed, c.ID, c.Scenario, name, bad, len(a.Conclusions), reuses, arm.Metrics)
					}
				}
			}
		}
	}
}
