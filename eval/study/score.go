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

func runScore(flags *flag.FlagSet, args []string, output *json.Encoder) error {
	planFile := flags.String("plan", "", "operator-only preregistration")
	observations := flags.String("observations", "", "de-identified observation NDJSON")
	labelsFile := flags.String("labels", "", "independently adjudicated label NDJSON")
	predictionsFile := flags.String("predictions", "", "separately produced prediction NDJSON")
	ledgers := flags.String("ledgers", "", "restricted directory of <trial-uuid>.json files")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	plan, err := readPlan(*planFile)
	if err != nil {
		return err
	}
	rows, err := readRows[study.Observation](*observations)
	if err != nil {
		return err
	}
	labels, err := readRows[study.Label](*labelsFile)
	if err != nil {
		return err
	}
	predictions, err := readRows[study.Prediction](*predictionsFile)
	if err != nil {
		return err
	}
	var read study.LedgerReader
	if *ledgers != "" {
		read = func(id string) ([]byte, error) {
			file, err := os.Open(filepath.Join(*ledgers, id+".json"))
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
	report, err := study.Score(plan, rows, labels, predictions, []byte(os.Getenv("TRAP_AUDIT_KEY")), read)
	if err != nil {
		return err
	}
	return output.Encode(report)
}
