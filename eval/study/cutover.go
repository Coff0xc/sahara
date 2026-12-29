package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"

	"github.com/Coff0xc/sahara/eval/recovery"
	"github.com/Coff0xc/sahara/internal/study"
)

func runCutover(flags *flag.FlagSet, args []string, output *json.Encoder) error {
	planFile := flags.String("plan", "", "preregistered plan for the candidate and site")
	policyFile := flags.String("policy", "", "approved cutover budgets")
	scoredFile := flags.String("study-report", "", "preview only, cannot satisfy the normal-traffic gate")
	recoveryFile := flags.String("recovery", "", "sanitized recovery readings for the same candidate and site")
	analystFile := flags.String("analyst-responses", "", "private paired investigator responses")
	files := registerScoreFiles(flags)
	analystFiles := registerAnalystEvidenceFlags(flags)
	siteRoot := flags.String("site-root", "", "site evidence directory for the three field exercises")
	pins := flags.String("site-pins", "", "independently approved manifest digests outside site-root")
	key := flags.String("site-review-key", "", "trusted reviewer public key outside site-root")
	budgetFile := flags.String("enterprise-budget", "", "preregistered enterprise study exposure and roster pins")
	walkFile := flags.String("enterprise-walkthroughs", "", "de-identified walkthrough NDJSON")
	requireReady := flags.Bool("require-ready", false, "return an error if a cutover criterion is outstanding")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	plan, err := readPlan(*planFile)
	if err != nil {
		return err
	}
	policy, err := readCutoverDocument[study.CutoverPolicy](*policyFile)
	if err != nil || policy == nil {
		return errors.New("a readable cutover policy is required")
	}
	scored, err := readCutoverDocument[study.Report](*scoredFile)
	if err != nil {
		return err
	}
	if *files != (scoreFiles{}) {
		if scored != nil || files.observations == "" || files.labels == "" || files.predictions == "" || files.ledgers == "" {
			return errors.New("supply all four raw study inputs without --study-report")
		}
		info, err := os.Stat(files.ledgers)
		if err != nil || !info.IsDir() {
			return errors.New("a readable ledger directory is required")
		}
		computed, err := files.score(plan)
		if err != nil {
			return err
		}
		scored = &computed
	}
	register, err := analystFiles.read(plan.Build)
	if err != nil {
		return err
	}
	var field *study.SiteEvidence
	if *siteRoot != "" || *pins != "" || *key != "" {
		raw, code, err := recovery.VerifySite(*siteRoot, *pins, *key, plan.Environment, plan.Build, policy.BinarySHA256)
		if err != nil {
			return err
		}
		evidence, err := study.ReadJSON[study.SiteEvidence](bytes.NewReader(raw), 1<<20)
		expected, valid := map[string]int{"verified": 0, "failed": 1, "pending": 2}[evidence.Status]
		if err != nil || !valid || expected != code {
			return errors.New("invalid site identity, trust source or verifier response")
		}
		field = &evidence
	}
	readings, err := readCutoverDocument[study.RecoveryEvidence](*recoveryFile)
	if err != nil {
		return err
	}
	var responses []study.AnalystResult
	if *analystFile != "" {
		responses, err = readRows[study.AnalystResult](*analystFile)
		if err != nil {
			return err
		}
	}
	inputs := study.CutoverInputs{Report: scored, Recovery: readings, Analysts: responses, Register: register, Field: field}
	var report study.CutoverReport
	var document any
	if *budgetFile != "" || *walkFile != "" {
		if *budgetFile == "" || *walkFile == "" {
			return errors.New("both enterprise budget and walkthrough inputs are required")
		}
		budget, err := readCutoverDocument[study.EnterpriseStudyBudget](*budgetFile)
		if err != nil {
			return err
		}
		walks, err := readRows[study.Walkthrough](*walkFile)
		if err != nil {
			return err
		}
		full, err := study.AssessEnterpriseStudy(plan, *policy, inputs, *budget, walks)
		if err != nil {
			return err
		}
		report, document = full.CutoverReport, full
	} else {
		report, err = study.AssessCutover(plan, *policy, inputs)
		if err != nil {
			return err
		}
		document = report
	}
	if err := output.Encode(document); err != nil {
		return err
	}
	if report.FieldStatus == "failed" {
		return errors.New("site evidence failed verification")
	}
	if *requireReady && report.Status != "criteria_met" {
		return errors.New("cutover criteria remain outstanding")
	}
	return nil
}

func readCutoverDocument[T any](path string) (*T, error) {
	if path == "" {
		return nil, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	document, err := study.ReadJSON[T](file, 4<<20)
	return &document, err
}
