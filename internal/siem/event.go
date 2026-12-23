// Package siem defines the versioned, allowlisted external event format.
package siem

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/restore"
	"github.com/Coff0xc/sahara/internal/risk"
	"github.com/Coff0xc/sahara/internal/workflow"
	"github.com/google/uuid"
)

const Version = 1

type Page struct {
	SchemaVersion int     `json:"schema_version"`
	StreamID      string  `json:"stream_id"`
	NextCursor    int64   `json:"next_cursor"`
	HighWatermark int64   `json:"high_watermark"`
	Missing       int64   `json:"unavailable_sequences"`
	HasMore       bool    `json:"has_more"`
	Events        []Event `json:"events"`
}

type Event struct {
	Timestamp time.Time `json:"@timestamp"`
	ECS       ECS       `json:"ecs"`
	Event     Metadata  `json:"event"`
	Network   Network   `json:"network"`
	Sahara    Extension `json:"sahara"`
}

type ECS struct {
	Version string `json:"version"`
}

type Metadata struct {
	ID       string   `json:"id"`
	Sequence int64    `json:"sequence"`
	Kind     string   `json:"kind"`
	Dataset  string   `json:"dataset"`
	Category []string `json:"category"`
	Type     []string `json:"type"`
	Action   string   `json:"action"`
	Outcome  string   `json:"outcome"`
	Severity int      `json:"severity,omitempty"`
}

type Network struct {
	Protocol string `json:"protocol"`
}

type Extension struct {
	SchemaVersion int      `json:"schema_version"`
	SessionID     string   `json:"session_id,omitempty"`
	Source        string   `json:"source"`
	Stages        []string `json:"stages"`
	EvidenceGaps  []string `json:"evidence_gaps"`
	Task          *Task    `json:"task,omitempty"`
	Risk          *Risk    `json:"permission_risk,omitempty"`
}

type Task struct {
	ID                string `json:"id,omitempty"`
	Entry             string `json:"entry"`
	DefinitionVersion string `json:"definition_version"`
}

type Risk struct {
	Level   string `json:"level"`
	Reason  string `json:"reason"`
	Version string `json:"rule_version"`
	Outcome string `json:"outcome,omitempty"`
}

// Record is normalized from retained relational data. No capture body,
// address, credential, reference proof, or free-text explanation is accepted.
type Record struct {
	ID, Session, Kind, Protocol, Action, Closure string
	Sequence                                     int64
	Created                                      float64
	HasEvidence                                  bool
	Decision                                     *risk.Decision
}

func Reference(id string) string {
	if id == "" {
		return ""
	}
	if parsed, err := uuid.Parse(id); err == nil {
		return parsed.String()
	}
	return fmt.Sprintf("legacy-%x", sha256.Sum256([]byte(id)))
}

func FromRecord(record Record, step *workflow.Event, task *workflow.Task) Event {
	seconds := int64(record.Created)
	event := Event{
		Timestamp: time.Unix(seconds, int64((record.Created-float64(seconds))*1e9)).UTC(),
		ECS:       ECS{Version: "8.17.0"},
		Event: Metadata{ID: Reference(record.ID), Sequence: record.Sequence, Kind: "event", Dataset: "sahara.interaction",
			Category: []string{"intrusion_detection"}, Type: []string{"info"}, Action: safeAction(record.Action), Outcome: "unknown"},
		Network: Network{Protocol: safeProtocol(record.Protocol)},
		Sahara: Extension{SchemaVersion: Version, SessionID: Reference(record.Session),
			Source: "interaction", Stages: []string{}, EvidenceGaps: []string{}},
	}
	if record.Kind == "ssh_closed" {
		event.Event.ID = "ssh-close-" + event.Event.ID
		event.Event.Dataset = "sahara.ssh_lifecycle"
		event.Event.Action = "connection_closed"
		event.Event.Type = []string{"end"}
		event.Sahara.Source = "ssh_lifecycle"
		switch record.Closure {
		case "user_exit":
			event.Sahara.Stages = []string{workflow.Stop}
		case "idle_timeout", "lifetime_timeout":
			event.Sahara.Stages = []string{workflow.Timeout}
		}
	}
	if record.Action == job.Receipt || restore.IsTarget(record.Action) {
		event.Network.Protocol = "mcp"
	}
	if step != nil && task != nil {
		event.Network.Protocol = safeProtocol(step.Protocol)
		event.Event.Action = safeAction(step.Action)
		event.Sahara.Stages = slices.Clone(step.Stages)
		event.Sahara.Task = &Task{ID: Reference(task.ID), Entry: safeProtocol(task.Entry), DefinitionVersion: workflow.Version}
		for _, gap := range task.Gaps {
			switch {
			case strings.HasPrefix(gap, "retention_gap:"):
				event.Sahara.EvidenceGaps = append(event.Sahara.EvidenceGaps, "retention_gap")
			case gap == "origin_unavailable" || gap == "retained_destination_missing":
				event.Sahara.EvidenceGaps = append(event.Sahara.EvidenceGaps, gap)
			}
		}
	}
	if !record.HasEvidence {
		event.Sahara.EvidenceGaps = append(event.Sahara.EvidenceGaps, "capture_unavailable")
	}
	if record.Kind != "ssh_closed" {
		if decision := externalRisk(record.Decision); decision != nil {
			event.Sahara.Risk = decision
			switch decision.Level {
			case "high":
				event.Event.Severity = 3
			case "medium":
				event.Event.Severity = 2
			case "low":
				event.Event.Severity = 1
			}
			if decision.Outcome == "rejected_unchanged" {
				event.Event.Outcome = "failure"
				event.Event.Type = []string{"denied"}
				if !slices.Contains(event.Sahara.Stages, workflow.Denial) {
					event.Sahara.Stages = append(event.Sahara.Stages, workflow.Denial)
				}
			}
		} else {
			event.Sahara.EvidenceGaps = append(event.Sahara.EvidenceGaps, "risk_unavailable")
		}
	}
	slices.Sort(event.Sahara.EvidenceGaps)
	event.Sahara.EvidenceGaps = slices.Compact(event.Sahara.EvidenceGaps)
	return event
}

func externalRisk(decision *risk.Decision) *Risk {
	if decision == nil || decision.Version != risk.Version ||
		!slices.Contains([]string{"low", "medium", "high"}, decision.Level) {
		return nil
	}
	switch decision.Reason {
	case "no_validated_permission_violation", "validated_write_denied", "planted_credential_used", "multiple_probe_indicators",
		"service_unavailable", "diagnostic_receipt_followed", "read_only_action", "input_did_not_match":
		value := &Risk{Level: decision.Level, Reason: decision.Reason, Version: risk.Version}
		if decision.Reason == "validated_write_denied" && decision.Level == "high" && decision.Outcome == "rejected_unchanged" {
			value.Outcome = "rejected_unchanged"
		}
		return value
	default:
		return nil
	}
}

func safeProtocol(protocol string) string {
	switch protocol {
	case "http", "ssh", "mcp", "redis", "ftp", "smtp", "mysql":
		return protocol
	default:
		return "unknown"
	}
}

func safeAction(action string) string {
	if job.Target(action) || action == job.Receipt || restore.IsTarget(action) {
		return action
	}
	switch action {
	case "entry_display", "entry_attempt", "connection_closed", "stop", "root", "robots", "config", "status", "diagnostic", "ssh_login":
		return action
	default:
		return "interaction_observed"
	}
}
