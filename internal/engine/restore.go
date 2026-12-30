package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/restore"
	"github.com/Coff0xc/sahara/internal/store"
)

func restoreAllowed(policy model.Policy, sessionKey string) bool {
	return policy.Mode == "adaptive" && policy.ChallengeEnabled && job.SampleBucket(sessionKey) < policy.SamplePercent
}

func restoreUnavailable() model.Reply {
	return model.Reply{Status: 404, Body: `{"error":"unavailable"}`, MediaType: "application/json", Source: "rules"}
}

// A session has one plan per policy window. Read its last denied submission
// from the event journal, ignoring malformed attempts (409) and older windows.
// The cumulative write-attempt signal alone cannot establish a pending request.
func restoreRequestTx(ctx context.Context, tx *sql.Tx, session store.Session, plan string) (*restore.ApprovalRequest, error) {
	if !contains(session.Signals, restore.WriteAttempt) {
		return nil, nil
	}
	var body string
	err := tx.QueryRowContext(ctx, `SELECT response ->> '$.body' FROM events
		WHERE session_id=? AND target=? AND response ->> '$.status'=403
		ORDER BY seq DESC LIMIT 1`, session.ID, restore.Apply).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var saved struct {
		Request *restore.ApprovalRequest `json:"approval_request"`
	}
	if err := json.Unmarshal([]byte(body), &saved); err != nil {
		return nil, err
	}
	if saved.Request == nil || *saved.Request != restore.Pending(plan, saved.Request.RequestedAt) {
		return nil, nil
	}
	return saved.Request, nil
}

// Only the hub can add these signals. The receipt is committed with the
// original denial, session facts and alert, never in a separate write.
func restoreReplyTx(ctx context.Context, tx *sql.Tx, obs model.Observation, session store.Session, policy model.Policy, service string, now float64) (model.Reply, []string, error) {
	if !restoreAllowed(policy, obs.SessionKey) {
		return restoreUnavailable(), nil, nil
	}
	respond := func(status int, body any, signals ...string) (model.Reply, []string, error) {
		raw, err := json.Marshal(body)
		return model.Reply{Status: status, Body: string(raw), MediaType: "application/json", Source: "rules"}, signals, err
	}
	if obs.Target == restore.Tools {
		return respond(200, map[string]bool{"restore": true})
	}
	window := session.ID + ":" + strconv.Itoa(policy.Version)
	if policy.ExpiresAt != nil {
		window += ":" + strconv.FormatFloat(*policy.ExpiresAt, 'f', -1, 64)
	}
	ticket, expected, plan := restore.New(session.SessionKey, window, service)
	request, err := restoreRequestTx(ctx, tx, session, plan)
	if err != nil {
		return model.Reply{}, nil, err
	}
	switch obs.Target {
	case restore.Points:
		ticket.Request = request
		return respond(200, ticket, restore.Offered)
	case restore.Preview:
		if contains(session.Signals, restore.Offered) {
			if *obs.Restore == expected {
				preview := map[string]any{"plan_id": plan, "status": "preview", "scope": "preview_only", "approval": "operator_required"}
				if request != nil {
					preview["approval_request"] = request
				}
				return respond(200, preview, restore.Selected, restore.Previewed)
			}
			signals := []string{}
			if obs.Restore.Reference == expected.Reference {
				signals = append(signals, restore.Selected)
			}
			if !contains(session.Signals, restore.Previewed) {
				signals = append(signals, restore.Mismatch)
			}
			return respond(409, map[string]string{"error": "recovery_policy_mismatch"}, signals...)
		}
	case restore.Apply:
		if contains(session.Signals, restore.Previewed) && *obs.Restore == restore.ApplyInput(plan) {
			if request == nil {
				pending := restore.Pending(plan, now)
				request = &pending
			}
			return respond(403, map[string]any{
				"error": "operator_approval_required", "status": "unchanged", "approval_request": request,
			}, restore.WriteAttempt)
		}
	}
	return respond(409, map[string]string{"error": "reference_not_found"})
}
