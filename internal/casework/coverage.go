package casework

import "slices"

// Counts describe retained case rows only. Unknown numbers of rejected,
// expired or missing observations cannot be inferred from a snapshot.
type StageCounts struct {
	Observed     int `json:"observed"`
	Accepted     int `json:"accepted"`
	Visible      int `json:"visible"`
	SourceLinked int `json:"source_linked"`
	Decisions    int `json:"decisions"`
	Reviewed     int `json:"reviewed"`
}

type CoveredEvent struct {
	ID           string   `json:"event_id"`
	Session      string   `json:"session_id"`
	Sequence     int      `json:"sequence"`
	Received     int64    `json:"received_unix_ms"`
	Stages       []string `json:"stages"`
	Decision     string   `json:"decision"`
	Source       string   `json:"source"`
	Relationship string   `json:"relationship"`
	Review       string   `json:"review"`
}

type EvidenceCoverage struct {
	Case     Case           `json:"case"`
	Scope    string         `json:"scope"`
	Stages   StageCounts    `json:"stages"`
	Events   []CoveredEvent `json:"events"`
	Handoffs []Edge         `json:"verified_handoffs"`
	Gaps     []Gap          `json:"gaps"`
	Reviews  []Review       `json:"reviews"`
}

// Coverage separates independently established handoffs from human
// associations. A withdrawn association never confers evidence.
func Coverage(s Snapshot) EvidenceCoverage {
	c := EvidenceCoverage{Case: s.Case, Scope: "retained_case_events", Events: []CoveredEvent{}, Handoffs: s.Edges, Gaps: s.Gaps, Reviews: s.Reviews}
	withdrawn := map[string]bool{}
	reviewed := map[string]string{}
	for _, r := range s.Reviews {
		if r.Action == "withdraw" {
			withdrawn[r.Withdraws] = true
		}
	}
	for _, r := range s.Reviews {
		if r.Action == "associate" && withdrawn[r.ID] {
			if reviewed[r.Event] == "" {
				reviewed[r.Event] = "withdrawn"
			}
		} else if r.Event != "" {
			reviewed[r.Event] = r.Action
		}
	}
	edge := map[string]bool{}
	for _, e := range s.Edges {
		edge[e.Origin], edge[e.Destination] = true, true
	}
	missing := map[string]bool{}
	noDecision := map[string]bool{}
	for _, g := range s.Gaps {
		switch g.Code {
		case "sealed_excerpt_unavailable":
			missing[g.Event] = true
		case "permission_decision_missing":
			noDecision[g.Event] = true
		}
	}
	for i, f := range slices.Concat(s.Facts, s.Related) {
		row := CoveredEvent{ID: f.ID, Session: f.Session, Sequence: f.Sequence, Received: f.Received, Stages: f.Stages, Decision: f.Decision, Review: reviewed[f.ID], Source: "sealed_reference", Relationship: "unconfirmed"}
		switch {
		case edge[f.ID]:
			row.Relationship = "verified_handoff"
		case i >= len(s.Facts):
			row.Relationship = "manual_association"
		case f.ID == s.Case.Anchor:
			row.Relationship = "anchor"
		}
		if missing[f.ID] {
			row.Source = "unavailable"
		} else {
			c.Stages.SourceLinked++
		}
		if noDecision[f.ID] || f.Decision == "" || f.Decision == "unknown" {
			row.Decision = "unknown"
		} else {
			c.Stages.Decisions++
		}
		switch row.Review {
		case "":
			row.Review = "unknown"
		case "withdrawn":
		default:
			c.Stages.Reviewed++
		}
		c.Events = append(c.Events, row)
	}
	c.Stages.Observed = len(c.Events)
	c.Stages.Accepted = len(c.Events)
	c.Stages.Visible = len(c.Events)
	return c
}
