package main

import (
	"encoding/json"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

func runClassification(in io.Reader, out io.Writer, now time.Time) int {
	report, err := enterprise.ReadClassification(in, now)
	view := struct {
		Source          string `json:"source"`
		FieldAuthorized bool   `json:"field_authorized"`
		enterprise.ClassificationReport
	}{"synthetic", false, report}
	if err != nil || json.NewEncoder(out).Encode(view) != nil {
		return 2
	}
	if report.Quarantined > 0 || len(report.Gaps) > 0 || report.MonitorFailures > 0 {
		return 1
	}
	return 0
}
