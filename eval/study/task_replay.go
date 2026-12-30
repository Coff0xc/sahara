package main

import (
	"encoding/json"
	"errors"
	"flag"

	"github.com/Coff0xc/sahara/internal/study"
)

func runTaskReplay(flags *flag.FlagSet, args []string, output *json.Encoder) error {
	planFile := flags.String("plan", "", "frozen finite local lab task graph")
	traceFile := flags.String("trace", "", "prerecorded de-identified lab trace (omit to review the plan digest)")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *planFile == "" {
		return errors.New("local lab task plan is required")
	}
	graph, err := readStudyDocument[study.LabTaskGraph](*planFile, 1<<20)
	if err != nil {
		return err
	}
	if *traceFile == "" {
		digest, err := graph.Digest()
		if err != nil {
			return err
		}
		return output.Encode(struct {
			Version    int    `json:"version"`
			Scope      string `json:"scope"`
			Task       string `json:"task"`
			Revision   int    `json:"revision"`
			PlanSHA256 string `json:"plan_sha256"`
		}{Version: 1, Scope: graph.Scope, Task: graph.ID, Revision: graph.Revision, PlanSHA256: digest})
	}
	trace, err := readStudyDocument[study.LabTaskTrace](*traceFile, 1<<20)
	if err != nil {
		return err
	}
	report, err := study.ReplayLabTask(graph, trace)
	if err != nil {
		return err
	}
	return output.Encode(report)
}
