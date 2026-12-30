package main

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/study"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

const labTaskPlanPath = "testdata/lab-task-plan.json"
const labTaskTracePath = "testdata/lab-task-trace.json"

func labTaskFixtures(t *testing.T) (study.LabTaskGraph, study.LabTaskTrace) {
	t.Helper()
	graph, err := readStudyDocument[study.LabTaskGraph](labTaskPlanPath, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	trace, err := readStudyDocument[study.LabTaskTrace](labTaskTracePath, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return graph, trace
}

func TestLabTaskReplayFixture(t *testing.T) {
	var output bytes.Buffer
	if err := run([]string{"task-replay", "--plan", labTaskPlanPath}, &output); err != nil {
		t.Fatal(err)
	}
	_, trace := labTaskFixtures(t)
	var plan struct {
		PlanSHA256 string `json:"plan_sha256"`
	}
	if err := json.Unmarshal(output.Bytes(), &plan); err != nil || plan.PlanSHA256 != trace.PlanSHA256 {
		t.Fatalf("fixture plan digest: %+v, %v", plan, err)
	}
	args := []string{"task-replay", "--plan", labTaskPlanPath, "--trace", labTaskTracePath}
	output.Reset()
	if err := run(args, &output); err != nil {
		t.Fatal(err)
	}
	var result study.LabTaskReport
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.KnownOutcome != "complete" || result.VerifiedActions != 2 || result.PrefixStage != "completed" ||
		len(result.OrdinalGaps) != 0 || result.UnknownTail || len(result.Steps) != 2 || result.Steps[0].NextRevision != 2 ||
		result.Steps[1].Status != "verified" || result.TraceSHA256 == "" {
		t.Fatalf("unexpected replay: %+v", result)
	}
	digest := result.ReplaySHA256
	result.ReplaySHA256 = ""
	encoded, err := canonical.Marshal(result)
	if err != nil || digest != trialprotocol.HashHex(encoded) {
		t.Fatalf("unexpected replay digest: %s, %v", digest, err)
	}
	var again bytes.Buffer
	if err := run(args, &again); err != nil || !bytes.Equal(again.Bytes(), output.Bytes()) {
		t.Fatalf("replay not deterministic: %v", err)
	}
}

func TestLabTaskReplayValidationAndGaps(t *testing.T) {
	graph, trace := labTaskFixtures(t)
	partial := trace
	partial.Coverage = "partial"
	partial.Actions = slices.Clone(trace.Actions[1:])
	report, err := study.ReplayLabTask(graph, partial)
	if err != nil || report.KnownOutcome != "unknown" || report.VerifiedActions != 0 || report.PrefixStage != "inspect" ||
		len(report.OrdinalGaps) != 1 || report.OrdinalGaps[0] != (study.LabTaskGap{From: 1, To: 1}) ||
		len(report.Steps) != 1 || report.Steps[0].Status != "unanchored" {
		t.Fatalf("inferred a missing task stage: %+v, %v", report, err)
	}
	partial.Coverage = "complete"
	if _, err := study.ReplayLabTask(graph, partial); err == nil {
		t.Fatal("accepted incomplete trace as complete")
	}
	for name, change := range map[string]func(*study.LabTaskTrace){
		"stale revision": func(r *study.LabTaskTrace) { r.Actions[1].StageRevision-- },
		"wrong stage":    func(r *study.LabTaskTrace) { r.Actions[1].Stage = "inspect" },
		"artifact": func(r *study.LabTaskTrace) {
			artifact := *r.Actions[0].Artifact
			artifact.SHA256 = strings.Repeat("a", 64)
			r.Actions[0].Artifact = &artifact
		},
		"false exit": func(r *study.LabTaskTrace) { r.Exit = "deny" },
		"time": func(r *study.LabTaskTrace) {
			excess := graph.TimeLimitMS + 1
			r.ElapsedMS = &excess
		},
	} {
		t.Run(name, func(t *testing.T) {
			bad := trace
			bad.Actions = slices.Clone(trace.Actions)
			change(&bad)
			if _, err := study.ReplayLabTask(graph, bad); err == nil {
				t.Fatal("accepted invalid task trace")
			}
		})
	}
	cycle := graph
	cycle.Stages = slices.Clone(graph.Stages)
	cycle.Stages[1].Transitions = slices.Clone(graph.Stages[1].Transitions)
	cycle.Stages[1].Transitions[0].To = graph.Start
	if _, err := cycle.Digest(); err == nil {
		t.Fatal("accepted cyclic task graph")
	}
	graph.ActionLimit = 1 // The stop branch is still reachable within budget.
	trace.PlanSHA256, err = graph.Digest()
	if err != nil {
		t.Fatal(err)
	}
	count := 1
	trace.Actions, trace.ActionCount, trace.Exit = trace.Actions[:1], &count, "budget"
	report, err = study.ReplayLabTask(graph, trace)
	if err != nil || report.KnownOutcome != "budget" || report.PrefixStage != "integrity" {
		t.Fatalf("bounded partial task: %+v, %v", report, err)
	}
	raw, err := os.ReadFile(labTaskPlanPath)
	if err != nil {
		t.Fatal(err)
	}
	bad := strings.Replace(string(raw), `"to"`, `"To"`, 1)
	if _, err := study.ReadJSON[study.LabTaskGraph](strings.NewReader(bad), 1<<20); err == nil {
		t.Fatal("accepted noncanonical transition field")
	}
}
