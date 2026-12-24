package main

import (
	"encoding/json"
	"errors"
	"flag"
	"os"

	"github.com/Coff0xc/sahara/internal/study"
)

func runCutover(flags *flag.FlagSet, args []string, output *json.Encoder) error {
	planFile := flags.String("plan", "", "preregistered plan for the candidate and site")
	policyFile := flags.String("policy", "", "approved cutover budgets")
	scoredFile := flags.String("study-report", "", "private study score output")
	recoveryFile := flags.String("recovery", "", "sanitized recovery readings for the same candidate and site")
	analystFile := flags.String("analyst-responses", "", "private paired investigator responses")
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
	recovery, err := readCutoverDocument[study.RecoveryEvidence](*recoveryFile)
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
	report, err := study.AssessCutover(plan, *policy, scored, recovery, responses)
	if err != nil {
		return err
	}
	if err := output.Encode(report); err != nil {
		return err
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
