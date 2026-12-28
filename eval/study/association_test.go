package main

import (
	"bytes"
	"encoding/json"
	"io"
	"testing"

	"github.com/Coff0xc/sahara/internal/workflow"
)

func TestAssociationArchivedTruthAndTiming(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"association", "--rounds", "10"}, &out); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Scope            string
		WorkflowVersion  string `json:"workflow_version"`
		Build            map[string]string
		Cases            []map[string]string
		Source, Workflow associationScore
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Scope != "synthetic_offline_only" || len(report.Cases) != 26 || report.WorkflowVersion != workflow.Version || len(report.Build["binary_sha256"]) != 64 {
		t.Fatal(report)
	}
	for _, arm := range []associationScore{report.Source, report.Workflow} {
		if arm.Applicable != 24 || arm.NA != 2 || arm.Failed != 0 || arm.MedianNS <= 0 || arm.P95NS < arm.MedianNS ||
			arm.CorrectLinks+arm.CorrectSeparation+arm.WrongLinks+arm.Missed+arm.Unknown+arm.Failed != arm.Applicable {
			t.Fatal(arm)
		}
	}
	source, task := report.Source, report.Workflow
	if source.CorrectLinks != 6 || source.WrongLinks != 5 || source.Missed != 5 || source.Unknown != 4 ||
		task.CorrectLinks != 10 || task.CorrectSeparation != 8 || task.WrongLinks != 0 || task.Missed != 0 || task.Unknown != 6 || task.UnknownPositive != 5 {
		t.Fatal(source, task)
	}
	if report.Cases[25]["workflow"] != "unknown" || report.Cases[23]["workflow"] != "unknown" {
		t.Fatal(report.Cases)
	}
	if err := run([]string{"association", "--rounds", "0"}, io.Discard); err == nil {
		t.Fatal("invalid rounds accepted")
	}
	if _, _, err := prepareAssociationCases(associationInputs, []byte("{}")); err == nil {
		t.Fatal("missing truth ignored")
	}
}
