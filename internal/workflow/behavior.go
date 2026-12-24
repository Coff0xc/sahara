package workflow

import (
	"slices"

	"github.com/Coff0xc/sahara/internal/job"
)

const BehaviorVersion = "workflow-behavior-v2"

type Finding struct {
	Code        string   `json:"code"`
	State       string   `json:"state"`
	Reason      string   `json:"reason"`
	Alternative string   `json:"alternative"`
	Events      []string `json:"events"`
}

type Decision struct {
	Session       string   `json:"session_id"`
	Protocol      string   `json:"protocol"`
	Arm           string   `json:"arm"`
	FirstInitial  string   `json:"first_initial"`
	FirstRevised  string   `json:"first_revised"`
	Corrected     bool     `json:"corrected"`
	Retries       int      `json:"retries"`
	StaleAttempts int      `json:"stale_attempts"`
	Stop          string   `json:"stop"`
	Evidence      []string `json:"evidence"`
}

type Behavior struct {
	TaskID    string     `json:"task_id,omitempty"`
	Version   string     `json:"version"`
	Operator  string     `json:"operator"`
	Findings  []Finding  `json:"findings"`
	Decisions []Decision `json:"decisions"`
}

// EvaluateBehavior uses server outcomes. Neither completing a task nor
// redeeming a reference assigns an operator type.
func EvaluateBehavior(task Task) Behavior {
	return EvaluateBehaviorVersion(task, BehaviorVersion)
}

// EvaluateBehaviorVersion permits offline comparison with the published
// retry-counting baseline, which grouped stale attempts with candidate errors.
func EvaluateBehaviorVersion(task Task, version string) Behavior {
	if version != "workflow-behavior-v1" {
		version = BehaviorVersion
	}
	result := Behavior{TaskID: task.ID, Version: version, Operator: "unknown", Decisions: []Decision{}}
	result.Findings = []Finding{
		{Code: "automation", State: "unknown", Reason: "no_independent_automation_label", Alternative: "manual_or_scripted", Events: []string{}},
		{Code: "context_use", State: "unknown", Reason: "no_retained_validated_action", Alternative: "manual_copy_or_script", Events: []string{}},
		{Code: "rule_adaptation", State: "unknown", Reason: "insufficient_ordered_revision_evidence", Alternative: "fixed_strategy_or_guess", Events: []string{}},
		{Code: "protocol_continuity", State: "unknown", Reason: "no_verified_retained_edge", Alternative: "reference_may_have_been_transferred", Events: []string{}},
	}
	add := func(index int, id, reason string) {
		finding := &result.Findings[index]
		finding.State, finding.Reason = "observed", reason
		if !slices.Contains(finding.Events, id) {
			finding.Events = append(finding.Events, id)
		}
	}
	for _, edge := range task.Edges {
		if edge.Association == "verified_reference" && edge.DestinationSession != "" {
			add(3, edge.OriginEvent, "verified_issuance_and_redemption")
			add(3, edge.DestinationEvent, "verified_issuance_and_redemption")
		}
	}
	for _, session := range task.Sessions {
		var events []Event
		for _, event := range task.Events {
			if event.Session == session {
				events = append(events, event)
			}
		}
		slices.SortStableFunc(events, func(a, b Event) int { return a.Sequence - b.Sequence })
		decision := Decision{Session: session, Arm: "unknown", FirstInitial: "unknown", FirstRevised: "unknown", Stop: "unknown", Evidence: []string{}}
		revised, wrong, expiredGap, matched := false, false, false, false
		var revisionID string
		for _, gap := range task.Gaps {
			if gap == "retention_gap:"+session {
				expiredGap = true
			}
		}
		for _, event := range events {
			if event.Action == "stop" && (event.EvidenceSource == "controlled_replay" || event.EvidenceSource == "ssh_lifecycle" && event.Failure == "user_stopped") {
				decision.Stop = "explicit"
				decision.Evidence = append(decision.Evidence, event.ID)
				continue
			}
			decision.Protocol = event.Protocol
			if event.EvidenceSource == "ssh_lifecycle" {
				continue
			}
			signals := event.Signals
			if slices.Contains(signals, "scanner") || slices.Contains(signals, "agent_trace") {
				add(0, event.ID, "client_controlled_marker")
				result.Findings[0].State = "indicator"
			}
			if slices.Contains(signals, job.Listed) || slices.Contains(signals, job.Matched) || slices.Contains(signals, job.MCPJoined) {
				add(1, event.ID, "validated_session_reference")
			}
			switch {
			case slices.Contains(signals, job.Revised):
				revised = true
				revisionID = event.ID
				if !expiredGap && decision.FirstInitial == "unknown" {
					decision.FirstInitial = "correct"
				}
				if slices.Contains(signals, job.Changed) {
					decision.Arm = "reversal"
				} else if slices.Contains(signals, job.Stable) {
					decision.Arm = "retention"
				}
			case slices.Contains(signals, job.Miss):
				if !expiredGap && decision.FirstInitial == "unknown" {
					decision.FirstInitial = "incorrect"
				}
			case slices.Contains(signals, job.Retry):
				decision.Retries++
				wrong = true
				if revised && !expiredGap && decision.FirstRevised == "unknown" {
					decision.FirstRevised = "incorrect"
				}
			case slices.Contains(signals, job.Old):
				decision.StaleAttempts++
				if version == "workflow-behavior-v1" {
					decision.Retries++
					wrong = true
					if revised && !expiredGap && decision.FirstRevised == "unknown" {
						decision.FirstRevised = "incorrect"
					}
				}
			case slices.Contains(signals, job.Matched):
				if revised && !expiredGap && !matched {
					matched = true
					if decision.FirstRevised == "unknown" {
						decision.FirstRevised = "correct"
					}
					decision.Corrected = wrong
					add(2, revisionID, "validated_choice_after_revision")
					add(2, event.ID, "validated_choice_after_revision")
				}
			default:
				continue
			}
			decision.Evidence = append(decision.Evidence, event.ID)
		}
		if len(decision.Evidence) > 0 {
			result.Decisions = append(result.Decisions, decision)
		}
	}
	return result
}
