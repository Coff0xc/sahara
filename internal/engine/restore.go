package engine

import (
	"encoding/json"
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

// Only the hub can add these signals. Evaluate against previously committed
// session facts, in the same transaction as the event, response and alert.
func restoreReply(obs model.Observation, session store.Session, policy model.Policy, service string) (model.Reply, []string) {
	if !restoreAllowed(policy, obs.SessionKey) {
		return restoreUnavailable(), nil
	}
	respond := func(status int, body any, signals ...string) (model.Reply, []string) {
		raw, _ := json.Marshal(body)
		return model.Reply{Status: status, Body: string(raw), MediaType: "application/json", Source: "rules"}, signals
	}
	if obs.Target == restore.Tools {
		return respond(200, map[string]bool{"restore": true})
	}
	window := session.ID + ":" + strconv.Itoa(policy.Version)
	if policy.ExpiresAt != nil {
		window += ":" + strconv.FormatFloat(*policy.ExpiresAt, 'f', -1, 64)
	}
	ticket, expected, plan := restore.New(session.SessionKey, window, service)
	switch obs.Target {
	case restore.Points:
		return respond(200, ticket, restore.Offered)
	case restore.Preview:
		if contains(session.Signals, restore.Offered) {
			if *obs.Restore == expected {
				return respond(200, map[string]string{"plan_id": plan, "status": "preview", "scope": "preview_only", "approval": "operator_required"}, restore.Selected, restore.Previewed)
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
			return respond(403, map[string]string{"error": "operator_approval_required", "status": "unchanged"}, restore.WriteAttempt)
		}
	}
	return respond(409, map[string]string{"error": "reference_not_found"})
}
