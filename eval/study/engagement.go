package main

import (
	"encoding/json"
	"errors"
	"flag"
	"os"

	"github.com/Coff0xc/sahara/internal/study"
)

func runEngagementScore(flags *flag.FlagSet, args []string, output *json.Encoder) error {
	planFile := flags.String("plan", "", "registered synthetic or authorized local lab engagement plan")
	rowsFile := flags.String("rows", "", "de-identified offline NDJSON (omit to review the empty plan)")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *planFile == "" {
		return errors.New("engagement plan is required")
	}
	plan, err := readStudyDocument[study.EngagementPlan](*planFile, 2<<20)
	if err != nil {
		return err
	}
	var rows []study.EngagementTrial
	if *rowsFile != "" {
		file, err := os.Open(*rowsFile)
		if err != nil {
			return err
		}
		defer file.Close()
		rows, err = study.ReadEngagementRows(file)
		if err != nil {
			return err
		}
	}
	report, err := study.ScoreEngagement(plan, rows)
	if err != nil {
		return err
	}
	return output.Encode(report)
}
