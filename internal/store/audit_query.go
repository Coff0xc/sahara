package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

var ErrAuditSnapshot = errors.New("audit checkpoint unavailable")

// AuditReview selects the console's restricted projection. Nil keeps the
// original audit export and model reconciliation contracts unchanged.
type AuditReview struct {
	ID, SceneVersion, Release int64
	Result, CallID, Snapshot  string
}

func parseAnchor(raw string) (int64, string, bool) {
	seq, sum, ok := strings.Cut(raw, ".")
	if !ok || len(sum) != 64 {
		return 0, "", false
	}
	n, err := strconv.ParseInt(seq, 10, 64)
	if err != nil || n < 1 || strconv.FormatInt(n, 10) != seq {
		return 0, "", false
	}
	_, err = hex.DecodeString(sum)
	return n, sum, err == nil && strings.ToLower(sum) == sum
}

func (q AuditReview) valid() bool {
	switch q.Result {
	case "", "success", "failure", "denied", "skipped", "pending", "recorded":
	default:
		return false
	}
	if q.Snapshot != "" {
		if _, _, ok := parseAnchor(q.Snapshot); !ok {
			return false
		}
	}
	return q.ID >= 0 && q.SceneVersion >= 0 && q.Release >= 0 && (q.CallID == "" || validModelCallID(q.CallID))
}

// The current head is verified independently on every page. Pinning membership
// to an older head keeps both backward and forward navigation stable.
func (p *AuditPage) anchor(ctx context.Context, tx *sql.Tx, snapshot string) (int64, error) {
	if snapshot == "" {
		p.Snapshot = strconv.FormatInt(p.HeadID, 10) + "." + p.HeadHash
		return p.HeadID, nil
	}
	id, hash, _ := parseAnchor(snapshot)
	var actual string
	err := tx.QueryRowContext(ctx, "SELECT hash FROM audit WHERE id=?", id).Scan(&actual)
	if errors.Is(err, sql.ErrNoRows) || err == nil && actual != hash {
		return 0, ErrAuditSnapshot
	}
	if err != nil {
		return 0, err
	}
	p.Snapshot = snapshot
	return id, nil
}

// Only explicit outcomes are successes. Approval, reservation and evidence
// access records prove their own event, never the subsequent operation.
const reviewResultSQL = `CASE
 WHEN action IN ('operator_denied','enterprise_denied','evidence_rejected') THEN 'denied'
 WHEN action IN ('model_call_reserved','review_model_pending','evidence_requested') THEN 'pending'
 WHEN action IN ('operator_login','operator_sso_login','operator_logout','swarm_published','scene_generated','scene_commits_confirmed','policy_changed','node_created','node_rotated','node_revoked','node_renamed') THEN 'success'
 WHEN action='model_call' AND json_extract(detail,'$.result') IN ('success','failure','skipped') THEN json_extract(detail,'$.result')
 WHEN action='scene_state' AND json_extract(detail,'$.change')='generation_failed' THEN 'failure'
 WHEN action='scene_state' AND json_extract(detail,'$.change') IN ('refresh','operator','preview') THEN 'success'
 WHEN action='swarm_validation_recorded' AND json_extract(detail,'$.outcome')='fail' THEN 'failure'
 WHEN action='swarm_validation_recorded' AND json_extract(detail,'$.outcome')='pass' THEN 'success'
 ELSE 'recorded' END`

// LastAttempt persists across manual changes. Never link it to a subsequent
// operator activation. Likewise a failed attempt is not the active version.
const reviewCallSQL = `CASE
 WHEN action='scene_generated' THEN json_extract(detail,'$.plan.call_id')
 WHEN action='scene_state' AND json_extract(detail,'$.change') IN ('refresh','preview','generation_failed') THEN json_extract(detail,'$.state.last_attempt.call_id')
 WHEN action IN ('model_call','model_call_reserved','review_run_committed','review_model_pending','review_model_retry') THEN json_extract(detail,'$.call_id')
 WHEN action IN ('review_local_run_committed','session_reviewed') THEN json_extract(detail,'$.model_call_id')
 END`
const reviewSceneSQL = `CASE
 WHEN action='scene_generated' THEN json_extract(detail,'$.plan.scene.version')
 WHEN action='scene_state' AND json_extract(detail,'$.change')='preview' THEN json_extract(detail,'$.state.revision')
 WHEN action='scene_state' AND json_extract(detail,'$.change') IN ('operator','refresh') THEN json_extract(detail,'$.state.active.version')
 END`

func (q AuditReview) where(query string, args []any) (string, []any) {
	if q.ID > 0 {
		query += " AND id=?"
		args = append(args, q.ID)
	}
	if q.Result != "" {
		query += " AND " + reviewResultSQL + "=?"
		args = append(args, q.Result)
	}
	if q.CallID != "" {
		query += " AND action IN ('scene_generated','scene_state','model_call','model_call_reserved','session_reviewed','review_run_committed','review_local_run_committed','review_model_pending','review_model_retry') AND " + reviewCallSQL + "=?"
		args = append(args, q.CallID)
	}
	if q.SceneVersion > 0 {
		query += " AND action IN ('scene_state','scene_generated') AND " + reviewSceneSQL + "=?"
		args = append(args, q.SceneVersion)
	}
	if q.Release > 0 {
		query += ` AND action IN ('swarm_published','swarm_reads_recorded') AND
  ((action='swarm_published' AND json_extract(detail,'$.revision')=?) OR
  (action='swarm_reads_recorded' AND EXISTS (SELECT 1 FROM json_each(audit.detail,'$.revisions') r WHERE r.value=?)))`
		args = append(args, q.Release, q.Release)
	}
	return query, args
}

type auditFacts struct {
	Actor     string          `json:"actor"`
	Role      string          `json:"actor_role"`
	Node      string          `json:"node_id"`
	Change    string          `json:"change"`
	Added     int64           `json:"added"`
	Revision  int64           `json:"revision"`
	Revisions []int64         `json:"revisions"`
	Nodes     int64           `json:"nodes"`
	Plan      json.RawMessage `json:"plan"`
	State     json.RawMessage `json:"state"`
	Reason    string          `json:"reason"`
}

// Never render a provider error, a response body, or a caller-supplied reason.
func projectAuditReason(row map[string]any, code string) {
	switch code {
	case "capacity", "busy", "circuit_open", "budget", "budget_unavailable", "daily_limit",
		"model_unconfigured", "invalid_config", "invalid_input", "duplicate_request",
		"canceled", "timeout", "transport", "provider_status", "provider_rejected",
		"response_read", "invalid_response", "audit_failed", "internal_error":
		row["reason"] = code
	}
}

func reviewItem(id int64, created float64, action, raw, previous, hash, result string, call sql.NullString, scene sql.NullInt64) map[string]any {
	row := map[string]any{"id": id, "created": created, "hash": hash, "previous": previous, "result": result}
	if auditActionName.MatchString(action) {
		row["action"] = action
	}
	if validModelCallID(call.String) {
		row["call_id"] = call.String
	}
	if scene.Int64 > 0 {
		row["scene_version"] = scene.Int64
	}
	var d auditFacts
	if json.Unmarshal([]byte(raw), &d) != nil {
		row["incomplete"] = true
	}
	if auditActorName.MatchString(d.Actor) {
		row["actor"] = d.Actor
		switch d.Role {
		case "admin", "administrator", "analyst", "evidence", "auditor", "publisher", "approver":
			row["actor_role"] = d.Role
		}
	}
	if searchNode.MatchString(d.Node) {
		row["node_id"] = d.Node
	}
	switch action {
	case "model_call":
		if result == "failure" || result == "skipped" {
			projectAuditReason(row, d.Reason)
		}
	case "swarm_published":
		if d.Revision > 0 {
			row["revisions"] = []int64{d.Revision}
			row["nodes"] = d.Nodes
		}
	case "swarm_reads_recorded":
		row["added"] = d.Added
		if len(d.Revisions) > 0 {
			row["revisions"] = d.Revisions
		}
	case "scene_commits_confirmed":
		row["added"] = d.Added
	case "scene_state":
		if d.Change == "generation_failed" {
			var state struct {
				Last struct {
					Reason string `json:"reason"`
				} `json:"last_attempt"`
			}
			if json.Unmarshal(d.State, &state) == nil {
				projectAuditReason(row, state.Last.Reason)
			}
		}
		switch d.Change {
		case "operator", "preview", "refresh", "generation_failed":
			row["change"] = d.Change
		}
	case "scene_generated":
		var plan struct {
			Based     int64             `json:"based_on_version"`
			Committed map[string][3]int `json:"committed_hour"`
			Review    map[string][3]int `json:"review_hour"`
		}
		if json.Unmarshal(d.Plan, &plan) != nil {
			row["incomplete"] = true
			return row
		}
		if plan.Based > 0 {
			row["based_on_version"] = plan.Based
		}
		projectCounts(row, "committed_hour", plan.Committed)
		projectCounts(row, "review_hour", plan.Review)
	}
	return row
}

func projectCounts(row map[string]any, key string, groups map[string][3]int) {
	var totals [3]int
	found := false
	for _, group := range []string{"manufacturing", "logistics", "hospitality", "support", "commerce", "operations"} {
		if counts, ok := groups[group]; ok {
			found = true
			for i, n := range counts {
				totals[i] += n
			}
		}
	}
	if found {
		row[key] = totals
	}
}
