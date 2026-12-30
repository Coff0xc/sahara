package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/restore"
	"github.com/Coff0xc/sahara/internal/store"
)

// Replaying a retained event validates its original identity, then rechecks
// the current policy and release before returning any recoverable response.
func (value *Engine) replayObservationTx(ctx context.Context, tx *sql.Tx, obs model.Observation, existing *store.Existing, fingerprint string, deployment store.WorkflowDeployment, now float64, eligible bool) (reply model.Reply, narrate bool, err error) {
	isJob := job.Target(string(obs.Target))
	isReceipt := obs.Target == job.Receipt
	if existing.SensorID != obs.SensorID || existing.SessionKey != obs.SessionKey {
		return reply, narrate, ErrConflict
	}
	if existing.Fingerprint != "" && existing.Fingerprint != fingerprint {
		return reply, narrate, ErrDuplicateContent
	}
	if err := json.Unmarshal(existing.Response, &reply); err != nil {
		return reply, narrate, err
	}
	if obs.Passive {
		// A retained observation never becomes an active response on replay.
		reply = model.Reply{Status: 503, Body: "Service temporarily unavailable.\n", MediaType: "text/plain", Source: "fallback", SessionID: reply.SessionID}
		return reply, narrate, nil
	}
	if isReceipt || isJob || restore.IsTarget(string(obs.Target)) || obs.Target == "managed_decoy" || obs.Target == "config" || obs.Target == "projects" {
		policy, policyErr := value.Store.PolicyTx(ctx, tx, value.NodeID)
		if policyErr != nil {
			return reply, narrate, policyErr
		}
		if policy.Mode == "paused" {
			reply = model.Reply{Status: 503, Body: "Service temporarily unavailable.\n", MediaType: "text/plain", Source: "fallback", SessionID: reply.SessionID}
			return reply, narrate, nil
		}
		if (isJob || isReceipt) && (!deployment.Loaded || obs.WorkflowBundle != deployment.Bundle) {
			id := reply.SessionID
			reply = workflowError("scenario_changed")
			reply.SessionID = id
			return reply, narrate, nil
		}
		if isJob {
			current, ok, err := value.Store.SessionTx(ctx, tx, obs.SensorID, obs.SessionKey)
			if err != nil {
				return reply, narrate, err
			}
			if object, found := job.ReadObject(reply.Body); found && object.Expires <= now {
				id := reply.SessionID
				reply = workflowError("window_expired")
				reply.SessionID = id
				return reply, narrate, nil
			}
			if !ok || !jobAllowed(policy, obs.SessionKey, contains(current.Signals, job.SSHJoined)) || !job.HasWindow(current.Targets, jobWindow(current, policy, deployment)) {
				id := reply.SessionID
				reply = restoreUnavailable()
				if deployment.Generation > 0 && ok && contains(current.Signals, job.Offered) {
					reply = workflowError("scenario_changed")
				}
				reply.SessionID = id
			}
			return reply, narrate, nil
		}
		if isReceipt {
			scope := store.HandoffScope(policy, deployment)
			valid, err := store.RetainedHandoff(ctx, tx, obs.EventID.String(), value.NodeID, scope, now)
			if err == nil && valid && reply.Status == 200 && deployment.Definition.Enterprise != nil {
				valid, err = store.BusinessHandoffEvidenceTx(ctx, tx, obs.HandoffProof, value.NodeID, "mcp", scope, obs.EventID.String())
			}
			if err != nil {
				return reply, narrate, err
			}
			if (reply.Status == 200 && !valid) || !jobAllowed(policy, obs.SessionKey, true) {
				id := reply.SessionID
				reply = restoreUnavailable()
				reply.SessionID = id
			}
			return reply, narrate, nil
		}
		if restore.IsTarget(string(obs.Target)) && !restoreAllowed(policy, obs.SessionKey) {
			id := reply.SessionID
			reply = restoreUnavailable()
			reply.SessionID = id
			return reply, narrate, nil
		}
	}
	if eligible && !existing.NarrativeDone {
		policy, err := value.Store.PolicyTx(ctx, tx, value.NodeID)
		if err != nil {
			return reply, narrate, err
		}
		narrate = narrativeAllowed(policy, obs.SessionKey, eligible)
	}
	if obs.Target == "managed_decoy" {
		decoy, generation, lookupErr := value.Store.ResolveLocatorTx(ctx, tx, value.NodeID, decoyTransport(obs), obs.DecoyLocator)
		if lookupErr != nil && !errors.Is(lookupErr, store.ErrOperationMissing) {
			return reply, narrate, lookupErr
		}
		if lookupErr != nil || decoy.Status != "active" || generation != decoy.Version {
			reply = model.Reply{Status: 404, Body: "The requested resource is not available.\n", MediaType: "text/plain", Source: "rules", SessionID: reply.SessionID}
		}
	}
	_, err = value.discoveryReplyTx(ctx, tx, obs, &reply, true)
	if err != nil {
		return reply, narrate, err
	}
	return reply, narrate, nil
}
