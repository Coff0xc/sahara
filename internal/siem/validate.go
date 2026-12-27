package siem

import (
	"regexp"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/risk"
	"github.com/Coff0xc/sahara/internal/workflow"
	"github.com/google/uuid"
)

var legacyRef = regexp.MustCompile("^legacy-[0-9a-f]{64}$")

func validReference(ref string) bool {
	id, err := uuid.Parse(ref)
	return err == nil && id.String() == ref || legacyRef.MatchString(ref)
}

// ValidExternal checks the v1 value allowlists again at a receiving boundary.
// Consumers re-encode the typed event, discarding unknown optional fields.
func ValidExternal(e Event) bool {
	m, s := e.Event, e.Sahara
	if e.Timestamp.IsZero() || e.ECS.Version != "8.17.0" || s.SchemaVersion != Version ||
		m.Kind != "event" || m.Sequence < 1 || m.Dataset != "sahara."+s.Source ||
		!slices.Equal(m.Category, []string{"intrusion_detection"}) || len(m.Type) != 1 ||
		safeProtocol(e.Network.Protocol) != e.Network.Protocol || safeAction(m.Action) != m.Action ||
		s.SessionID != "" && !validReference(s.SessionID) {
		return false
	}
	switch s.Source {
	case "interaction":
		if !validReference(m.ID) || m.Type[0] != "info" && m.Type[0] != "denied" {
			return false
		}
	case "ssh_lifecycle":
		ref, ok := strings.CutPrefix(m.ID, "ssh-close-")
		if !ok || !validReference(ref) || m.Type[0] != "end" || s.Risk != nil {
			return false
		}
	default:
		return false
	}
	if t := s.Task; t != nil && (t.DefinitionVersion != workflow.Version ||
		safeProtocol(t.Entry) != t.Entry || t.ID != "" && !validReference(t.ID)) {
		return false
	}
	for _, stage := range s.Stages {
		if stage == "" || !workflow.ValidTimelineStage(stage) {
			return false
		}
	}
	for _, gap := range s.EvidenceGaps {
		switch gap {
		case "capture_unavailable", "risk_unavailable", "retention_gap", "origin_unavailable", "retained_destination_missing":
		default:
			return false
		}
	}
	severity, outcome := 0, "unknown"
	if r := s.Risk; r != nil {
		normalized := externalRisk(&risk.Decision{Level: r.Level, Reason: r.Reason, Version: r.Version, Outcome: r.Outcome})
		if normalized == nil || *normalized != *r {
			return false
		}
		severity = map[string]int{"low": 1, "medium": 2, "high": 3}[r.Level]
		if r.Outcome == "rejected_unchanged" {
			outcome = "failure"
		}
	}
	return m.Severity == severity && m.Outcome == outcome && (m.Type[0] == "denied") == (outcome == "failure")
}
