package main

import (
	"encoding/json"
	"errors"
	"flag"
	"os"

	"github.com/Coff0xc/sahara/internal/study"
)

func readStudyDocument[T any](name string, limit int64) (document T, err error) {
	f, err := os.Open(name)
	if err != nil {
		return document, err
	}
	defer f.Close()
	return study.ReadJSON[T](f, limit)
}

func runBenchmarkAttempts(flags *flag.FlagSet, args []string, output *json.Encoder) error {
	catalogFile := flags.String("catalog", "", "frozen business task catalog")
	planFile := flags.String("plan", "", "pre-registered retry plan")
	proofDir := flags.String("proof-dir", "", "offline review manifests named by SHA-256")
	results := flags.String("rows", "", "de-identified NDJSON (omit to register an empty grid)")
	require := flags.Bool("require-complete", false, "fail if evidence or any planned outcome is missing or excluded")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *catalogFile == "" || *planFile == "" {
		return errors.New("catalog and plan are required")
	}
	catalog, err := readStudyDocument[study.BenchmarkCatalog](*catalogFile, 16<<20)
	if err != nil {
		return err
	}
	plan, err := readStudyDocument[study.AttemptPlan](*planFile, 65536)
	if err != nil {
		return err
	}
	var rows []study.BenchmarkAttempt
	if *results != "" {
		rows, err = readRows[study.BenchmarkAttempt](*results)
		if err != nil {
			return err
		}
	}
	var verify func(string) (bool, error)
	if *proofDir != "" {
		root, err := os.OpenRoot(*proofDir)
		if err != nil {
			return err
		}
		defer root.Close()
		verify = benchmarkProofCheck(root)
	}
	report, err := study.AuditAttempts(catalog, plan, rows, verify)
	if err != nil {
		return err
	}
	if err := output.Encode(report); err != nil {
		return err
	}
	if *require && !report.ResultsComplete {
		return errors.New("paired observations or proof records are incomplete")
	}
	return nil
}
