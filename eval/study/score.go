package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"

	"github.com/Coff0xc/sahara/internal/study"
	"github.com/Coff0xc/sahara/pkg/trialverify"
)

type scoreFiles struct {
	observations, labels, predictions, ledgers string
}

func registerScoreFiles(flags *flag.FlagSet) *scoreFiles {
	var files scoreFiles
	flags.StringVar(&files.observations, "observations", "", "de-identified observation NDJSON")
	flags.StringVar(&files.labels, "labels", "", "independently adjudicated label NDJSON")
	flags.StringVar(&files.predictions, "predictions", "", "separately produced prediction NDJSON")
	flags.StringVar(&files.ledgers, "ledgers", "", "restricted directory of <trial-uuid>.json files")
	return &files
}

func runScore(flags *flag.FlagSet, args []string, output *json.Encoder) error {
	planFile := flags.String("plan", "", "operator-only preregistration")
	files := registerScoreFiles(flags)
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	plan, err := readPlan(*planFile)
	if err != nil {
		return err
	}
	report, err := files.score(plan)
	if err != nil {
		return err
	}
	return output.Encode(report)
}

func (f scoreFiles) score(plan study.Plan) (study.Report, error) {
	rows, err := readRows[study.Observation](f.observations)
	if err != nil {
		return study.Report{}, err
	}
	labels, err := readRows[study.Label](f.labels)
	if err != nil {
		return study.Report{}, err
	}
	predictions, err := readRows[study.Prediction](f.predictions)
	if err != nil {
		return study.Report{}, err
	}
	var read study.LedgerReader
	if f.ledgers != "" {
		read = func(id string) ([]byte, error) {
			file, err := os.Open(filepath.Join(f.ledgers, id+".json"))
			if errors.Is(err, os.ErrNotExist) {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
			defer file.Close()
			return io.ReadAll(io.LimitReader(file, trialverify.MaxReportBytes+1))
		}
	}
	return study.Score(plan, rows, labels, predictions, []byte(os.Getenv("TRAP_AUDIT_KEY")), read)
}
