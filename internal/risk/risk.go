// Package risk rates observed permission boundaries independently of identity.
package risk

import (
	"slices"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/restore"
)

const Version = "permission-risk-v1"

type Decision struct {
	Version  string `json:"version"`
	Level    string `json:"level"`
	Priority string `json:"priority"`
	Reason   string `json:"reason"`
	Source   string `json:"source"`
	EventID  string `json:"event_id,omitempty"`
	Outcome  string `json:"outcome,omitempty"`
}

type Operator struct {
	Type   string `json:"type"`
	Source string `json:"source"`
}

func AnonymousOperator() Operator {
	return Operator{Type: "unknown", Source: "no_independent_label"}
}

func LegacyAlert() Decision {
	return Decision{Version: "legacy", Level: "unknown", Priority: "review", Reason: "legacy_alert_without_decision", Source: "historical_alert"}
}

// Assess uses signals assigned by the engine and the final response. Cumulative
// signal scores and legacy classification labels cannot raise severity.
func Assess(eventID string, status int, outcome string, signals []string) Decision {
	result := Decision{Version: Version, Level: "low", Priority: "observe", Reason: "no_validated_permission_violation", Source: "center_event", EventID: eventID}
	has := func(signal string) bool { return slices.Contains(signals, signal) }
	switch {
	case status == 403 && outcome == "unchanged" && (has(job.Denied) || has(restore.WriteAttempt)):
		result.Level, result.Priority, result.Reason = "high", "prioritize_review", "validated_write_denied"
		result.Outcome = "rejected_unchanged"
	case has("planted_credential"):
		result.Level, result.Priority, result.Reason = "medium", "review", "planted_credential_used"
	case has("sql_probe") && has("shell_probe"):
		result.Level, result.Priority, result.Reason = "medium", "review", "multiple_probe_indicators"
	case status == 503:
		result.Reason = "service_unavailable"
	case has("semantic_followup"):
		result.Reason = "diagnostic_receipt_followed"
	case has(job.Matched) || has(job.MCPJoined) || has(restore.Previewed):
		result.Reason = "read_only_action"
	case has(job.Miss) || has(job.Retry) || has(restore.Mismatch):
		result.Reason = "input_did_not_match"
	}
	return result
}
