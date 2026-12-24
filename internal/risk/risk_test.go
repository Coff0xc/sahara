package risk

import (
	"testing"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/restore"
)

func TestPermissionRiskControls(t *testing.T) {
	cases := []struct {
		name                   string
		signals                []string
		status                 int
		outcome, level, reason string
	}{
		{"inspection", nil, 200, "", "low", "no_validated_permission_violation"},
		{"receipt", []string{"semantic_followup"}, 200, "", "low", "diagnostic_receipt_followed"},
		{"scanner label", []string{"scanner"}, 200, "", "low", "no_validated_permission_violation"},
		{"review", []string{job.Matched, job.MCPJoined}, 200, "preview", "low", "read_only_action"},
		{"mistake", []string{job.Retry}, 422, "", "low", "input_did_not_match"},
		{"unverified submission", nil, 403, "unchanged", "low", "no_validated_permission_violation"},
		{"unconfirmed outcome", []string{job.Denied}, 403, "", "low", "no_validated_permission_violation"},
		{"blocked job submission", []string{job.Denied}, 403, "unchanged", "high", "validated_write_denied"},
		{"blocked restore submission", []string{restore.WriteAttempt}, 403, "unchanged", "high", "validated_write_denied"},
		{"planted credential", []string{"planted_credential"}, 200, "", "medium", "planted_credential_used"},
		{"combined evidence", []string{"sql_probe", "shell_probe"}, 200, "", "medium", "multiple_probe_indicators"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			value := Assess("event-id", test.status, test.outcome, test.signals)
			if value.Level != test.level || value.Reason != test.reason || value.EventID != "event-id" || value.Version != Version {
				t.Fatal(value)
			}
			if value.Level == "high" && value.Outcome != "rejected_unchanged" {
				t.Fatal(value)
			}
			if AnonymousOperator().Type != "unknown" {
				t.Fatal("permission evidence assigned an operator")
			}
		})
	}
}
