// Package workflow interprets retained, normalized workflow evidence.
package workflow

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/Coff0xc/sahara/internal/job"
)

const Version = "workflow-evidence-v2"

const (
	Display    = "display"
	Attempt    = "attempt"
	Admission  = "admission"
	Use        = "use"
	Revision   = "revision"
	Handoff    = "handoff"
	Denial     = "denial"
	Timeout    = "timeout"
	Stop       = "stop"
	Alert      = "alert"
	Selection  = "selection"
	Issuance   = "issuance"
	Redemption = "redemption"
	Receipt    = "receipt"
)

type Event struct {
	EvidenceSource  string        `json:"evidence_source"`
	ID              string        `json:"event_id"`
	Session         string        `json:"session_id"`
	Protocol        string        `json:"protocol"`
	Sequence        int           `json:"sequence"`
	Received        float64       `json:"received_at"`
	Action          string        `json:"action"`
	Signals         []string      `json:"signals"`
	Stages          []string      `json:"stages"`
	Failure         string        `json:"failure,omitempty"`
	AlertIDs        []string      `json:"alert_ids,omitempty"`
	Sensor          string        `json:"sensor_id,omitempty"`
	Node            string        `json:"node_id,omitempty"`
	ScenarioVersion string        `json:"scenario_version,omitempty"`
	RiskLevel       string        `json:"risk_level,omitempty"`
	RiskVersion     string        `json:"risk_rule_version,omitempty"`
	Business        *BusinessFact `json:"business,omitempty"`
}

// BusinessFact preserves the view delivered at the time of the operation.
type BusinessFact struct {
	Revision int              `json:"revision"`
	View     job.BusinessView `json:"view"`
}

type Edge struct {
	OriginEvent        string   `json:"origin_event_id"`
	DestinationEvent   string   `json:"destination_event_id"`
	OriginSession      string   `json:"origin_session_id"`
	DestinationSession string   `json:"destination_session_id"`
	Destination        string   `json:"destination_protocol"`
	Association        string   `json:"association"`
	PolicyWindow       string   `json:"policy_window"`
	Expires            float64  `json:"expires_at"`
	RevokedAt          *float64 `json:"revoked_at,omitempty"`
}

type Task struct {
	ID              string            `json:"task_id,omitempty"`
	Entry           string            `json:"entry"`
	Version         string            `json:"definition_version"`
	ScenarioVersion string            `json:"scenario_version"`
	RiskLevel       string            `json:"risk_level"`
	Sessions        []string          `json:"sessions"`
	Events          []Event           `json:"events"`
	Edges           []Edge            `json:"edges"`
	Stages          map[string]string `json:"stages"`
	Gaps            []string          `json:"gaps"`
}

var timelineStages = []string{Display, Attempt, Admission, Use, Selection, Revision, Handoff, Issuance, Redemption, Receipt, Denial, Timeout, Stop, Alert}

func ValidTimelineStage(stage string) bool {
	return stage == "" || slices.Contains(timelineStages, stage)
}

func EventStages(event Event) []string {
	if event.EvidenceSource == "probe_entry" && event.Action == "entry_display" {
		return []string{Display}
	}
	if event.EvidenceSource == "behavior_marker" {
		return []string{}
	}
	if event.EvidenceSource == "ssh_lifecycle" {
		if event.Failure == "timeout" {
			return []string{Timeout}
		}
		if event.Failure == "user_stopped" {
			return []string{Stop}
		}
		return []string{}
	}
	stages := []string{Attempt}
	if slices.Contains(event.Signals, job.Offered) {
		stages = append(stages, Admission)
	}
	if slices.Contains(event.Signals, job.Listed) || slices.Contains(event.Signals, job.Matched) ||
		slices.Contains(event.Signals, job.MCPJoined) || slices.Contains(event.Signals, job.SSHJoined) {
		stages = append(stages, Use)
	}
	if slices.Contains(event.Signals, job.Revised) {
		stages = append(stages, Revision)
	}
	if event.Action == job.Preview {
		stages = append(stages, Selection)
	}
	if slices.Contains(event.Signals, job.SSHOffered) || slices.Contains(event.Signals, job.MCPOffered) {
		stages = append(stages, Issuance)
	}
	if slices.Contains(event.Signals, job.SSHJoined) || slices.Contains(event.Signals, job.MCPJoined) {
		stages = append(stages, Redemption)
	}
	if slices.Contains(event.Signals, job.MCPJoined) {
		stages = append(stages, Receipt)
	}
	if slices.Contains(event.Signals, job.Denied) {
		stages = append(stages, Denial)
	}
	if event.Failure == "timeout" {
		stages = append(stages, Timeout)
	}
	if len(event.AlertIDs) > 0 {
		stages = append(stages, Alert)
	}
	return stages
}

type Summary struct {
	Entries          map[string]int            `json:"entries"`
	ObservedStages   map[string]map[string]int `json:"observed_stages"`
	UnknownFragments int                       `json:"unknown_fragments"`
}

func Summarize(tasks []Task) Summary {
	result := Summary{Entries: map[string]int{"http": 0, "ssh": 0}, ObservedStages: map[string]map[string]int{}}
	for _, task := range tasks {
		if task.ID == "" {
			result.UnknownFragments++
			continue
		}
		result.Entries[task.Entry]++
		counts := result.ObservedStages[task.Entry]
		if counts == nil {
			counts = map[string]int{}
			result.ObservedStages[task.Entry] = counts
		}
		for stage, state := range task.Stages {
			if state == "observed" {
				counts[stage]++
			}
		}
	}
	return result
}

func Build(events []Event, edges []Edge, missing map[string]bool) []Task {
	return buildTasks(events, edges, missing, false)
}

// BuildForTimeline shares all graph and evidence rules with Build. These
// temporary tasks have only observed stages and no outer ordering. Project
// them immediately into the sorted list. Use Build for investigation details.
func BuildForTimeline(events []Event, edges []Edge, missing map[string]bool) []Task {
	return buildTasks(events, edges, missing, true)
}

// Index only named handoff endpoints. A retained session can outlive the
// particular event that issued or redeemed a reference. Legacy normalized
// pairs without event IDs only carry the previously verified session link.
func handoffOwners(events []Event, edges []Edge) map[string]string {
	owners := make(map[string]string)
	for _, edge := range edges {
		if edge.Association == "verified_reference" {
			if edge.OriginEvent != "" {
				owners[edge.OriginEvent] = ""
			}
			if edge.DestinationEvent != "" {
				owners[edge.DestinationEvent] = ""
			}
		}
	}
	if len(owners) == 0 {
		return nil
	}
	ambiguous := map[string]bool{}
	for _, event := range events {
		previous, needed := owners[event.ID]
		if !needed || ambiguous[event.ID] {
			continue
		}
		if previous != "" && previous != event.Session {
			owners[event.ID] = ""
			ambiguous[event.ID] = true
			continue
		}
		owners[event.ID] = event.Session
	}
	return owners
}

func buildTasks(events []Event, edges []Edge, missing map[string]bool, timeline bool) []Task {
	bySession := map[string]*Task{}
	for _, event := range events {
		// A session's membership is known before its root is proved. Allocate
		// a Task only for a resolved root after the graph has been validated.
		bySession[event.Session] = nil
	}
	parents := map[string]string{}
	brokenOrigin := map[string]bool{}
	owners := handoffOwners(events, edges)
	endpointGap := func(edge Edge) string {
		if edge.OriginEvent == "" && edge.DestinationEvent == "" {
			return ""
		}
		if edge.OriginEvent == "" || owners[edge.OriginEvent] != edge.OriginSession {
			return "origin_missing"
		}
		if edge.DestinationEvent == "" || owners[edge.DestinationEvent] != edge.DestinationSession {
			return "destination_missing"
		}
		return ""
	}
	for _, edge := range edges {
		from, to := edge.OriginSession, edge.DestinationSession
		_, destinationRetained := bySession[to]
		if edge.Association != "verified_reference" || to == "" || !destinationRetained || brokenOrigin[to] {
			continue
		}
		_, originRetained := bySession[from]
		if from == "" || !originRetained || endpointGap(edge) != "" || (parents[to] != "" && parents[to] != from) {
			// A missing parent must not remove its retained child. Conflicting
			// parents must never be resolved by the order of the input rows.
			delete(parents, to)
			brokenOrigin[to] = true
			continue
		}
		parents[to] = from
	}
	// Legacy or incomplete imports can contain cycles. No member of a
	// cycle establishes an independent root or a verified handoff.
	visited := map[string]string{}
	for start := range parents {
		at := start
		for parents[at] != "" && visited[at] == "" {
			visited[at] = start
			at = parents[at]
		}
		if visited[at] == start {
			for parents[at] != "" {
				next := parents[at]
				delete(parents, at)
				brokenOrigin[at] = true
				at = next
			}
		}
	}
	for _, event := range events {
		if slices.Contains(event.Signals, job.SSHJoined) || slices.Contains(event.Signals, job.MCPJoined) {
			brokenOrigin[event.Session] = parents[event.Session] == ""
		}
	}
	// The validated parent forest has no cycles. Resolve each session once,
	// caching every node along its path, and collect membership directly from
	// the distinct sessions instead of repeatedly scanning a task's members.
	roots := make(map[string]string, len(bySession))
	var path []string
	for session := range bySession {
		root := session
		for {
			if resolved, ok := roots[root]; ok {
				root = resolved
				break
			}
			path = append(path, root)
			if parents[root] == "" {
				break
			}
			root = parents[root]
		}
		for _, unresolved := range path {
			roots[unresolved] = root
		}
		path = path[:0]
		task := bySession[root]
		if task == nil {
			task = &Task{
				Entry: "unknown", Version: Version, ScenarioVersion: "unknown", RiskLevel: "unknown",
				Sessions: []string{}, Events: []Event{}, Edges: []Edge{}, Gaps: []string{},
				Stages: map[string]string{},
			}
			bySession[root] = task
		}
		task.Sessions = append(task.Sessions, session)
		if missing[session] {
			task.Gaps = append(task.Gaps, "retention_gap:"+session)
		}
	}
	for _, event := range events {
		root := roots[event.Session]
		task := bySession[root]
		event.Stages = EventStages(event)
		for _, stage := range event.Stages {
			task.Stages[stage] = "observed"
		}
		task.Events = append(task.Events, event)
		if event.Session == root && (event.Action == job.Open || event.EvidenceSource == "probe_entry") && task.ID == "" && !brokenOrigin[root] &&
			(event.Protocol == "http" || event.Protocol == "ssh") {
			task.ID, task.Entry = event.Session, event.Protocol
		}
		if (task.ScenarioVersion == "unknown" && event.ScenarioVersion != "") ||
			(event.Session == root && slices.Contains(event.Signals, job.Offered) && !slices.Contains(event.Signals, job.SSHJoined)) {
			if event.ScenarioVersion != "" {
				task.ScenarioVersion = event.ScenarioVersion
			}
		}
		if riskRank(event.RiskLevel) > riskRank(task.RiskLevel) {
			task.RiskLevel = event.RiskLevel
		}
	}
	for _, edge := range edges {
		root, retained := roots[edge.OriginSession]
		if !retained {
			continue
		}
		task := bySession[root]
		if edge.Association == "verified_reference" {
			if gap := endpointGap(edge); gap != "" {
				edge.Association = gap
			} else if edge.DestinationSession == "" || parents[edge.DestinationSession] != edge.OriginSession {
				edge.Association = "destination_missing"
			}
		}
		task.Edges = append(task.Edges, edge)
		if edge.Association == "verified_reference" && edge.DestinationSession != "" {
			task.Stages[Handoff] = "observed"
		} else if edge.Association == "origin_missing" {
			task.Gaps = append(task.Gaps, "retained_origin_missing")
		} else if edge.Association == "investigation_review" {
			task.Gaps = append(task.Gaps, "investigation_review_required")
		} else if edge.DestinationEvent != "" {
			task.Gaps = append(task.Gaps, "retained_destination_missing")
		}
	}
	// Once broken and cyclic edges have been removed, every remaining
	// parent mapping contributes one non-root session, never a separate task.
	result := make([]Task, 0, len(bySession)-len(parents))
	for session, task := range bySession {
		if task == nil {
			continue
		}
		if task.ID == "" || brokenOrigin[session] {
			task.Gaps = append(task.Gaps, "origin_unavailable")
		}
		if !timeline {
			for _, stage := range timelineStages {
				if task.Stages[stage] == "" {
					task.Stages[stage] = "unknown"
				}
			}
		}
		slices.SortStableFunc(task.Events, func(a, b Event) int {
			if order := cmp.Compare(a.Received, b.Received); order != 0 {
				return order
			}
			if order := cmp.Compare(a.Session, b.Session); order != 0 {
				return order
			}
			return cmp.Compare(a.Sequence, b.Sequence)
		})
		slices.Sort(task.Sessions)
		slices.Sort(task.Gaps)
		task.Gaps = slices.Compact(task.Gaps)
		result = append(result, *task)
	}
	if !timeline {
		slices.SortFunc(result, func(a, b Task) int {
			return slices.Compare(a.Sessions, b.Sessions)
		})
	}
	return result
}

func riskRank(level string) int {
	switch level {
	case "high":
		return 3
	case "medium":
		return 2
	case "low":
		return 1
	default:
		return 0
	}
}

func MetricLines(value Summary) []string {
	lines := []string{
		"# TYPE sahara_workflow_tasks_retained gauge",
		"# TYPE sahara_workflow_tasks_observed_stage gauge",
		"# TYPE sahara_workflow_fragments_unknown_origin gauge",
		fmt.Sprintf("sahara_workflow_fragments_unknown_origin %d", value.UnknownFragments),
	}
	for _, entry := range []string{"http", "ssh"} {
		lines = append(lines, fmt.Sprintf("sahara_workflow_tasks_retained{entry=%q} %d", entry, value.Entries[entry]))
		for _, stage := range []string{Display, Attempt, Admission, Use, Revision, Handoff, Denial, Timeout, Alert} {
			lines = append(lines, fmt.Sprintf("sahara_workflow_tasks_observed_stage{entry=%q,stage=%q} %d", entry, stage, value.ObservedStages[entry][stage]))
		}
	}
	return lines
}
