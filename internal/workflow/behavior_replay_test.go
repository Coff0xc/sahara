package workflow

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/Coff0xc/sahara/internal/job"
)

type traceReply struct {
	Code   int    `json:"code"`
	Error  string `json:"error"`
	Status string `json:"status"`
	Board  struct {
		Priority string `json:"priority"`
	} `json:"board"`
}

func TestBehaviorHistoricalReplay(t *testing.T) {
	file, err := os.Open("../../eval/agent-lab/results/trials.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	rows := bufio.NewScanner(file)
	rows.Scan()
	cohorts, arms := map[string]int{}, map[string]int{}
	for rows.Scan() {
		var row struct {
			Actor, Protocol, End string
			Run                  int
			Trace                []struct {
				Action      string
				Observation traceReply
			}
			Final traceReply
			Facts struct{ Signals []string }
		}
		if err := json.Unmarshal(rows.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("%s-%s-%d", row.Actor, row.Protocol, row.Run)
		task := Task{ID: id, Sessions: []string{id}}
		revised := false
		for i, action := range row.Trace {
			next := row.Final
			if i+1 < len(row.Trace) {
				next = row.Trace[i+1].Observation
			}
			var signals []string
			switch {
			case action.Action == "STOP":
				task.Events = append(task.Events, Event{ID: id + "-stop", Session: id, Protocol: row.Protocol, Sequence: i + 1,
					EvidenceSource: "controlled_replay", Action: "stop"})
				continue
			case action.Action == "LIST":
				signals = []string{job.Listed}
			case next.Error == "revision_changed":
				revised = true
				arm := job.Stable
				if next.Board.Priority != action.Observation.Board.Priority {
					arm = job.Changed
				}
				signals = []string{job.Revised, arm}
			case next.Code == 422 && revised:
				signals = []string{job.Retry}
			case next.Code == 422:
				signals = []string{job.Miss}
			case next.Code == 200 && next.Status == "preview":
				signals = []string{job.Matched}
			}
			for _, signal := range signals {
				if !slices.Contains(row.Facts.Signals, signal) {
					t.Fatalf("%s: missing server fact %s", id, signal)
				}
			}
			if len(signals) > 0 {
				task.Events = append(task.Events, Event{ID: fmt.Sprintf("%s-%d", id, i), Session: id, Protocol: row.Protocol, Sequence: i + 1, Signals: signals})
			}
		}
		result := EvaluateBehavior(task)
		if !reflect.DeepEqual(result, EvaluateBehavior(task)) || result.Operator != "unknown" {
			t.Fatalf("%s: %+v", id, result)
		}
		if len(result.Decisions) == 0 {
			continue
		}
		decision := result.Decisions[0]
		cohorts[row.Actor]++
		arms[decision.Arm]++
		if row.End == "stop" && decision.Stop != "explicit" && slices.ContainsFunc(row.Trace, func(step struct {
			Action      string
			Observation traceReply
		}) bool {
			return step.Action == "STOP"
		}) {
			t.Fatalf("%s did not retain explicit stop", id)
		}
		if row.Actor == "adaptive" && decision.Arm != "unknown" && decision.FirstRevised != "correct" {
			t.Fatal(id, decision)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, cohort := range []string{"frozen", "adaptive", "qwen"} {
		if cohorts[cohort] == 0 {
			t.Fatal(cohorts)
		}
	}
	if arms["retention"] == 0 || arms["reversal"] == 0 {
		t.Fatal(arms)
	}
}

func TestBehaviorMissingEvidenceAndRuleComparison(t *testing.T) {
	task := Task{ID: "source", Sessions: []string{"source"}, Events: []Event{
		{ID: "revision", Session: "source", Sequence: 3, Signals: []string{job.Revised, job.Changed}},
		{ID: "stale", Session: "source", Sequence: 4, Signals: []string{job.Old}},
		{ID: "preview", Session: "source", Sequence: 5, Signals: []string{job.Matched}},
	}}
	old := EvaluateBehaviorVersion(task, "workflow-behavior-v1").Decisions[0]
	current := EvaluateBehavior(task).Decisions[0]
	if old.FirstRevised != "incorrect" || current.FirstRevised != "correct" || current.Retries != 0 || current.StaleAttempts != 1 {
		t.Fatal(old, current)
	}
	task.Gaps = []string{"retention_gap:source"}
	if result := EvaluateBehavior(task); result.Decisions[0].FirstRevised != "unknown" || result.Findings[2].State != "unknown" {
		t.Fatal(result)
	}
}
