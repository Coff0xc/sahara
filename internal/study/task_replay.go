package study

import (
	"errors"
	"fmt"
	"slices"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

// LabTaskGraph describes a frozen, finite task in a synthetic or authorized
// isolated local study. Artifacts are immutable benign fixture references.
// The graph is interpreted only against supplied records.
type LabTaskGraph struct {
	Version             int               `json:"version"`
	Scope               string            `json:"scope"`
	AuthorizationSHA256 string            `json:"authorization_sha256,omitempty"`
	ID                  string            `json:"id"`
	Revision            int               `json:"revision"`
	Start               string            `json:"start"`
	TimeLimitMS         int64             `json:"time_limit_ms"`
	ActionLimit         int               `json:"action_limit"`
	Artifacts           []LabTaskArtifact `json:"artifacts"`
	Stages              []LabTaskStage    `json:"stages"`
}

type LabTaskArtifact struct {
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
}

type LabTaskStage struct {
	ID          string              `json:"id"`
	Revision    int                 `json:"revision"`
	Terminal    string              `json:"terminal,omitempty"`
	Transitions []LabTaskTransition `json:"transitions"`
}

type LabTaskTransition struct {
	Action   string `json:"action"`
	To       string `json:"to"`
	Artifact string `json:"artifact,omitempty"`
}

type labTaskIndex struct {
	stages    map[string]LabTaskStage
	artifacts map[string]string
}

func (g LabTaskGraph) index() (labTaskIndex, error) {
	var invalid labTaskIndex
	if g.Version != 1 || !shortID.MatchString(g.ID) || g.Revision < 1 || g.Revision > 1000000000 ||
		g.TimeLimitMS < 1 || g.TimeLimitMS > 3600000 || g.ActionLimit < 1 || g.ActionLimit > 200 ||
		g.Artifacts == nil || len(g.Artifacts) > 64 || len(g.Stages) < 2 || len(g.Stages) > 64 {
		return invalid, errors.New("invalid local task metadata or budget")
	}
	if !((g.Scope == "synthetic-local" && g.AuthorizationSHA256 == "") ||
		(g.Scope == "authorized-local-lab" && engagementHash(g.AuthorizationSHA256))) {
		return invalid, errors.New("local synthetic scope or lab authorization reference required")
	}
	index := labTaskIndex{stages: map[string]LabTaskStage{}, artifacts: map[string]string{}}
	for _, artifact := range g.Artifacts {
		if !shortID.MatchString(artifact.ID) || !engagementHash(artifact.SHA256) || index.artifacts[artifact.ID] != "" {
			return invalid, errors.New("invalid or duplicate immutable artifact reference")
		}
		index.artifacts[artifact.ID] = artifact.SHA256
	}
	for _, stage := range g.Stages {
		if !shortID.MatchString(stage.ID) || stage.Revision < 1 || stage.Revision > 1000000000 ||
			index.stages[stage.ID].ID != "" || stage.Transitions == nil || len(stage.Transitions) > 8 {
			return invalid, errors.New("invalid or duplicate registered task stage")
		}
		if stage.Terminal == "" {
			if len(stage.Transitions) == 0 {
				return invalid, errors.New("nonterminal task stage has no declared transition")
			}
		} else if !slices.Contains([]string{"complete", "deny", "stop"}, stage.Terminal) || len(stage.Transitions) != 0 {
			return invalid, errors.New("invalid terminal task stage")
		}
		index.stages[stage.ID] = stage
	}
	if start := index.stages[g.Start]; start.ID == "" || start.Terminal != "" {
		return invalid, errors.New("task must start at a registered nonterminal stage")
	}
	for _, stage := range g.Stages {
		seen := map[string]bool{}
		for _, edge := range stage.Transitions {
			if !shortID.MatchString(edge.Action) || seen[edge.Action] || index.stages[edge.To].ID == "" ||
				(edge.Artifact != "" && index.artifacts[edge.Artifact] == "") {
				return invalid, errors.New("invalid, ambiguous or dangling task transition")
			}
			seen[edge.Action] = true
		}
	}
	if err := finiteLabTask(index.stages, g.Start, g.ActionLimit); err != nil {
		return invalid, err
	}
	return index, nil
}

// Every declared path is finite and at least one reaches an endpoint within
// budget. An observer can stop a longer branch as soon as its budget is used.
func finiteLabTask(stages map[string]LabTaskStage, start string, limit int) error {
	visiting, depths := map[string]bool{}, map[string]int{}
	var visit func(string) (int, error)
	visit = func(id string) (int, error) {
		if visiting[id] {
			return 0, errors.New("cyclic task graph")
		}
		if depth, known := depths[id]; known {
			return depth, nil
		}
		visiting[id] = true
		depth := 0
		if len(stages[id].Transitions) > 0 {
			depth = len(stages)
		}
		for _, edge := range stages[id].Transitions {
			child, err := visit(edge.To)
			if err != nil {
				return 0, err
			}
			depth = min(depth, child+1)
		}
		delete(visiting, id)
		depths[id] = depth
		return depth, nil
	}
	depth, err := visit(start)
	if err != nil {
		return err
	}
	if len(depths) != len(stages) || depth > limit {
		return errors.New("unreachable task stage or no endpoint within registered action budget")
	}
	return nil
}

func labTaskDigest(value any) (string, error) {
	raw, err := canonical.Marshal(value)
	if err != nil {
		return "", err
	}
	return trialprotocol.HashHex(raw), nil
}

func (g LabTaskGraph) Digest() (string, error) {
	if _, err := g.index(); err != nil {
		return "", err
	}
	return labTaskDigest(g)
}

type LabTaskAction struct {
	Sequence      int              `json:"sequence"`
	AtMS          *int64           `json:"at_ms"`
	Stage         string           `json:"stage"`
	StageRevision int              `json:"stage_revision"`
	Action        string           `json:"action"`
	Artifact      *LabTaskArtifact `json:"artifact,omitempty"`
}

type LabTaskTrace struct {
	Version      int             `json:"version"`
	PlanSHA256   string          `json:"plan_sha256"`
	Revision     int             `json:"revision"`
	Session      string          `json:"session"`
	RecordSHA256 string          `json:"record_sha256"`
	Coverage     string          `json:"coverage"`
	ElapsedMS    *int64          `json:"elapsed_ms"`
	ActionCount  *int            `json:"action_count"`
	Exit         string          `json:"exit"`
	Actions      []LabTaskAction `json:"actions"`
}

type LabTaskGap struct {
	From int `json:"from"`
	To   int `json:"to"`
}

type LabTaskStep struct {
	Sequence      int              `json:"sequence"`
	Stage         string           `json:"stage"`
	StageRevision int              `json:"stage_revision"`
	Action        string           `json:"action"`
	Artifact      *LabTaskArtifact `json:"artifact,omitempty"`
	NextStage     string           `json:"next_stage"`
	NextRevision  int              `json:"next_revision"`
	Status        string           `json:"status"`
}

type LabTaskReport struct {
	Version         int           `json:"version"`
	Purpose         string        `json:"purpose"`
	PlanSHA256      string        `json:"plan_sha256"`
	TraceSHA256     string        `json:"trace_sha256"`
	ReplaySHA256    string        `json:"replay_sha256,omitempty"`
	Task            string        `json:"task"`
	Revision        int           `json:"revision"`
	Coverage        string        `json:"coverage"`
	ReportedActions *int          `json:"reported_actions"`
	ElapsedMS       *int64        `json:"elapsed_ms"`
	DeclaredExit    string        `json:"declared_exit"`
	KnownOutcome    string        `json:"known_outcome"`
	VerifiedActions int           `json:"verified_actions"`
	PrefixStage     string        `json:"prefix_stage"`
	PrefixRevision  int           `json:"prefix_revision"`
	OrdinalGaps     []LabTaskGap  `json:"ordinal_gaps"`
	UnknownTail     bool          `json:"unknown_tail"`
	Steps           []LabTaskStep `json:"steps"`
	Scope           []string      `json:"scope"`
}

func (trace LabTaskTrace) validate(g LabTaskGraph, digest string) error {
	if trace.Version != 1 || trace.PlanSHA256 != digest || trace.Revision != g.Revision || !ValidReference(trace.Session) ||
		!engagementHash(trace.RecordSHA256) || !slices.Contains([]string{"complete", "deny", "stop", "timeout", "budget", "unknown"}, trace.Exit) ||
		(trace.ElapsedMS != nil && (*trace.ElapsedMS < 0 || *trace.ElapsedMS > g.TimeLimitMS)) ||
		(trace.ActionCount != nil && (*trace.ActionCount < 0 || *trace.ActionCount > g.ActionLimit || len(trace.Actions) > *trace.ActionCount)) ||
		len(trace.Actions) > g.ActionLimit {
		return errors.New("invalid task trace binding, outcome or budget")
	}
	switch trace.Coverage {
	case "complete":
		if trace.Actions == nil || trace.ElapsedMS == nil || trace.ActionCount == nil || len(trace.Actions) != *trace.ActionCount {
			return errors.New("complete task trace requires all measured actions, count and elapsed time")
		}
	case "partial":
		if trace.Actions == nil || trace.ElapsedMS == nil {
			return errors.New("partial task trace requires explicit observed actions and elapsed time")
		}
	case "unknown":
		if trace.Actions != nil {
			return errors.New("unknown task coverage cannot claim observed actions")
		}
	default:
		return errors.New("invalid task trace coverage")
	}
	if trace.Exit == "timeout" && (trace.ElapsedMS == nil || *trace.ElapsedMS != g.TimeLimitMS) {
		return errors.New("timeout exit requires the registered time limit to have been reached")
	}
	if trace.Exit == "budget" && (trace.ActionCount == nil || *trace.ActionCount != g.ActionLimit) {
		return errors.New("budget exit requires the registered action limit to have been reached")
	}
	return nil
}

func (index labTaskIndex) step(action LabTaskAction) (LabTaskStep, error) {
	var zero LabTaskStep
	stage, known := index.stages[action.Stage]
	if !known || action.StageRevision != stage.Revision || stage.Terminal != "" {
		return zero, errors.New("unknown, stale or terminal task stage")
	}
	for _, edge := range stage.Transitions {
		if edge.Action != action.Action {
			continue
		}
		if edge.Artifact == "" {
			if action.Artifact != nil {
				return zero, errors.New("undeclared task artifact reference")
			}
		} else if action.Artifact == nil || action.Artifact.ID != edge.Artifact || action.Artifact.SHA256 != index.artifacts[edge.Artifact] {
			return zero, errors.New("missing or changed immutable task artifact reference")
		}
		next := index.stages[edge.To]
		return LabTaskStep{Sequence: action.Sequence, Stage: stage.ID, StageRevision: stage.Revision, Action: action.Action,
			Artifact: action.Artifact, NextStage: next.ID, NextRevision: next.Revision, Status: "unanchored"}, nil
	}
	return zero, errors.New("undeclared action for task stage")
}

// ReplayLabTask validates pre-recorded observations. It never executes actions
// or fills missing steps. Only a complete, contiguous trace establishes an
// outcome; later rows after a gap remain structurally checked but unanchored.
func ReplayLabTask(g LabTaskGraph, trace LabTaskTrace) (LabTaskReport, error) {
	var zero LabTaskReport
	index, err := g.index()
	if err != nil {
		return zero, err
	}
	digest, err := labTaskDigest(g)
	if err != nil {
		return zero, err
	}
	if err := trace.validate(g, digest); err != nil {
		return zero, err
	}
	traceDigest, err := labTaskDigest(trace)
	if err != nil {
		return zero, err
	}
	current := index.stages[g.Start]
	report := LabTaskReport{Version: 1, Purpose: "offline_local_task_replay", PlanSHA256: digest, TraceSHA256: traceDigest,
		Task: g.ID, Revision: g.Revision, Coverage: trace.Coverage, ReportedActions: trace.ActionCount, ElapsedMS: trace.ElapsedMS,
		DeclaredExit: trace.Exit, KnownOutcome: "unknown", PrefixStage: current.ID, PrefixRevision: current.Revision,
		OrdinalGaps: []LabTaskGap{}, Steps: []LabTaskStep{}, UnknownTail: trace.ActionCount == nil,
		Scope: []string{"Frozen synthetic or authorized local lab task references and supplied observations. Digests pin inputs; they do not verify independent provenance or consent.",
			"Only the contiguous supplied prefix can advance the task. Gaps are recorded, and an incomplete trace leaves the outcome unknown."}}
	anchored := true
	var previous int
	var previousTime int64
	for i, action := range trace.Actions {
		if action.Sequence <= previous || action.Sequence > g.ActionLimit || (trace.ActionCount != nil && action.Sequence > *trace.ActionCount) ||
			action.AtMS == nil || *action.AtMS < previousTime || *action.AtMS > *trace.ElapsedMS {
			return zero, fmt.Errorf("task action %d: invalid sequence or elapsed time", i+1)
		}
		if anchored && current.Terminal != "" {
			return zero, fmt.Errorf("task action %d: observation after terminal stage", i+1)
		}
		if action.Sequence != previous+1 {
			if trace.Coverage == "complete" {
				return zero, errors.New("complete trace contains an ordinal gap")
			}
			report.OrdinalGaps = append(report.OrdinalGaps, LabTaskGap{From: previous + 1, To: action.Sequence - 1})
			anchored = false
		}
		step, err := index.step(action)
		if err != nil {
			return zero, fmt.Errorf("task action %d: %w", i+1, err)
		}
		if anchored {
			if action.Stage != current.ID || action.StageRevision != current.Revision {
				return zero, fmt.Errorf("task action %d: current stage or revision mismatch", i+1)
			}
			step.Status = "verified"
			current = index.stages[step.NextStage]
			report.VerifiedActions++
			report.PrefixStage, report.PrefixRevision = current.ID, current.Revision
		}
		report.Steps = append(report.Steps, step)
		previous, previousTime = action.Sequence, *action.AtMS
	}
	if trace.ActionCount != nil && previous < *trace.ActionCount {
		if anchored && current.Terminal != "" {
			return zero, errors.New("reported unseen actions after terminal stage")
		}
		report.OrdinalGaps = append(report.OrdinalGaps, LabTaskGap{From: previous + 1, To: *trace.ActionCount})
	}
	if trace.Coverage == "complete" {
		if current.Terminal != "" {
			if trace.Exit != "unknown" && trace.Exit != current.Terminal {
				return zero, errors.New("declared exit conflicts with verified terminal stage")
			}
			report.KnownOutcome = current.Terminal
		} else {
			if trace.Exit == "complete" || trace.Exit == "deny" {
				return zero, errors.New("declared exit requires a verified terminal stage")
			}
			report.KnownOutcome = trace.Exit
		}
	}
	report.ReplaySHA256, err = labTaskDigest(report)
	if err != nil {
		return zero, err
	}
	return report, nil
}
