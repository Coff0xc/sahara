package opsreport

import (
	"errors"
	"fmt"
	"strings"
)

// The wire identifiers are stable across languages. Only allowlisted
// presentation strings change; database values never become report labels.
var englishSections = map[string]string{
	"events":             "Retained activity and evidence",
	"protocol_http":      "Protocols and services",
	"risk_high":          "Risk and operations",
	"evidence_requested": "Audited actions",
	"alerts_open":        "Current alerts and cases",
	"delivery_pending":   "Current notification status",
	"requests_pending":   "Current unexpired evidence requests",
}

var englishMetrics = map[string]string{
	"events": "Interactions", "sessions": "Sessions", "nodes": "Nodes with interactions",
	"evidence": "With encrypted evidence", "assessed": "With a recognized risk level",
	"unassessed": "Unknown risk", "ssh_closed": "SSH closures (counted separately)", "agent": "Internal agent events (counted separately)",
	"protocol_http": "HTTP (other)", "protocol_ssh": "SSH", "protocol_mcp": "Identifiable MCP", "protocol_ai_api": "AI API",
	"protocol_redis": "Redis", "protocol_mysql": "MySQL", "protocol_ftp": "FTP", "protocol_smtp": "SMTP", "protocol_other": "Other or unknown",
	"risk_high": "High risk", "risk_medium": "Medium risk", "risk_low": "Low risk", "denied": "Including verified write denials",
	"alerts_new": "Alerts created", "notifications_new": "Notification jobs created",
	"cases_new": "Cases created", "cases_closed": "Case closure actions",
	"evidence_requested": "Access requested", "evidence_approved": "Requests approved", "evidence_rejected": "Requests denied",
	"evidence_revoked": "Approvals revoked", "operator_denied": "Operator access denied", "retention_pruned": "Retention cleanups",
	"alerts_open": "Unacknowledged alerts", "alerts_acknowledged": "Acknowledged alerts", "alerts_closed": "Closed alerts",
	"alerts_unknown": "Other alert states", "queue_unassigned": "Unassigned cases", "queue_assigned": "Open assigned cases", "queue_closed": "Closed cases",
	"delivery_pending": "Pending", "delivery_sending": "Sending", "delivery_delivered": "Endpoint reported success",
	"delivery_dead_letter": "Dead letters", "delivery_replay_approval": "Awaiting replay approval", "delivery_canceled": "Canceled",
	"delivery_retraction_pending": "Retraction in progress", "delivery_retraction_failed": "Retraction failed",
	"delivery_retracted": "Retracted", "delivery_unknown": "Other or unknown",
	"requests_pending": "Pending", "requests_approved": "Approved", "requests_rejected": "Denied",
	"requests_revoked": "Revoked", "requests_unknown": "Unknown",
}

func englishReport(r Report) (Report, error) {
	r.Sections = append([]Section(nil), r.Sections...)
	for i := range r.Sections {
		section := &r.Sections[i]
		if len(section.Rows) == 0 {
			return Report{}, errors.New("empty report section")
		}
		section.Title = englishSections[section.Rows[0].ID]
		section.Rows = append([]Metric(nil), section.Rows...)
		for j := range section.Rows {
			row := &section.Rows[j]
			row.Label = englishMetrics[row.ID]
			if row.Label == "" || section.Title == "" {
				return Report{}, errors.New("missing report translation")
			}
		}
	}
	comparison := "The comparison covers the same number of preceding local days. Deletions and late arrivals can affect either period."
	if c := r.Window.Calendar; c != nil {
		comparison = fmt.Sprintf("The previous complete period had %d days and this period had %d. Count changes are current minus previous. Durations, retention and delayed delivery can differ.", c.PreviousDays, r.Window.Days)
	}
	r.Notes = []string{
		"Interactions use the time the control server recorded them. Separate AI logs, raw traffic and undelivered node data are excluded. A date with no visible interactions might have missing data.",
		"Not all admission refusals are recorded. The acceptance rate, uptime and completeness of collection are unknown.",
		"Risk shares use decisions recognized by the current rule version. Encrypted evidence may be unreadable. A share with a zero denominator is unknown.",
		"Each interaction counts under one protocol. Only identifiable MCP recovery actions and workflow receipts have a separate category. Other MCP requests may count as HTTP.",
		comparison,
		"Snapshots show all retained state at generation time. Endpoint success does not prove downstream action. Each request and decision counts separately and may fall in a different period.",
	}
	if c := r.Window.Calendar; c != nil && len(c.SkippedDates) > 0 {
		r.Notes = append(r.Notes, "The timezone skipped these dates in the two periods. They are excluded from day totals and dates with no events. "+strings.Join(c.SkippedDates, ", ")+".")
	}
	if r.Window.Partial {
		r.Notes = append([]string{"Today is included up to generation time. The comparison uses complete days."}, r.Notes...)
	}
	if r.Earliest == nil || r.Earliest.After(r.Window.PreviousStart) {
		r.Notes = append(r.Notes, "No retained interaction reaches the start of the comparison period. The server cannot distinguish a later deployment, no activity and expired records.")
	}
	return r, nil
}
