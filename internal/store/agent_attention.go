package store

import (
	"context"
	"slices"

	"github.com/Coff0xc/sahara/internal/agentmark"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/restore"
)

// AgentReviewBasis consumes center-derived session facts. A client marker,
// score, diagnostic follow-up or historical classification alone is not a
// reason to raise an alert. This never changes a permission decision.
func AgentReviewBasis(signals []string, steps int) string {
	has := func(key string) bool { return slices.Contains(signals, key) }
	switch {
	case has(job.FullReview) && has(job.MCPJoined):
		return job.FullReview
	case has(job.Matched) && has(job.Denied):
		return agentmark.Submit
	case has(agentmark.Restore) && !has(restore.Mismatch):
		return agentmark.Restore
	case has(agentmark.Adapt) && has("agent_trace"):
		return agentmark.Adapt
	case steps >= 3 && has("semantic_followup") && has("agent_trace"):
		return "diagnostic_with_tool_trace"
	}
	return ""
}

// A human review corroborates an event sequence, never the operator's
// identity. Resolve active associations at read time so withdrawal or the
// loss of either retained event removes the item without rewriting history.
type CorroboratedSequence struct {
	CaseID  string `json:"case_id"`
	Session string `json:"session_id"`
	Anchor  string `json:"anchor_event"`
	Event   string `json:"event_id"`
	At      int64  `json:"reviewed_ms"`
}

func (s *Store) CorroboratedSequences(ctx context.Context, session string, limit, offset int) ([]CorroboratedSequence, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT c.id,c.anchor_session,c.anchor_event,e.id,json_extract(a.receipt,'$.reviewed_unix_ms')
 FROM investigation_cases c JOIN investigation_case_reviews a ON a.case_id=c.id
 JOIN events anchor ON anchor.id=c.anchor_event AND anchor.session_id=c.anchor_session
 JOIN events e ON e.id=json_extract(a.receipt,'$.event_id') AND e.id<>anchor.id
 WHERE (?='' OR c.anchor_session=? OR e.session_id=?)
 AND a.revision BETWEEN 2 AND c.revision
 AND json_extract(a.receipt,'$.revision')=a.revision
 AND json_extract(a.receipt,'$.operation_id')=a.operation_id
 AND json_extract(a.receipt,'$.action')='associate'
 AND json_extract(a.receipt,'$.reason')='corroborated_sequence'
 AND json_extract(a.receipt,'$.reviewed_unix_ms')>0
 AND json_extract(a.request,'$.operation_id')=a.operation_id
 AND json_extract(a.request,'$.expected_revision')=a.revision-1
 AND json_extract(a.request,'$.event_id')=e.id
 AND json_extract(a.request,'$.action')='associate'
 AND json_extract(a.request,'$.reason')='corroborated_sequence'
 AND NOT EXISTS (SELECT 1 FROM investigation_case_reviews w WHERE w.case_id=c.id
 AND json_extract(w.receipt,'$.action')='withdraw' AND json_extract(w.receipt,'$.withdraws')=a.operation_id)
 ORDER BY 5 DESC,c.id,a.revision DESC LIMIT ? OFFSET ?`, session, session, session, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []CorroboratedSequence{}
	for rows.Next() {
		var item CorroboratedSequence
		if err := rows.Scan(&item.CaseID, &item.Session, &item.Anchor, &item.Event, &item.At); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}
