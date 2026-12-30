package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/world"
)

func workflowAccessFailure(access *world.WorkflowState, destination string) string {
	if access == nil {
		return ""
	}
	if destination == "ssh" && !access.SnapshotAvailable {
		return job.BusinessSnapshotUnavailable
	}
	if destination == "mcp" && (!access.ReadMetadata || !access.ReviewReceipt) {
		return job.ReviewPermissionUnavailable
	}
	return ""
}

func handoffError() model.Reply {
	return model.Reply{Status: 409, MediaType: "application/json", Source: "rules", Body: `{"error":"review_reference_unavailable"}`}
}

// Only a current, retained receipt can be re-read. The proof is checked
// against the original recipient even when the new RPC has a fresh event ID.
func (e *Engine) readReceiptTx(ctx context.Context, tx *sql.Tx, obs model.Observation, policy model.Policy, sessionID string, deployment store.WorkflowDeployment, at time.Time) (model.Reply, error) {
	if e.NodeID == "" || !jobAllowed(policy, obs.SessionKey, true) ||
		(e.HandoffFailure != nil && e.HandoffFailure(e.NodeID, "mcp") != "") {
		return model.Reply{}, nil
	}
	scope := store.HandoffScope(policy, deployment)
	event, raw, err := store.ReceiptForSessionTx(ctx, tx, obs.HandoffProof, e.NodeID, scope, sessionID, model.Epoch(at))
	if err != nil || event == "" {
		return model.Reply{}, err
	}
	if enterprise := deployment.Definition.Enterprise; enterprise != nil {
		if obs.Evidence == "" || workflowAccessFailure(enterprise.Inventory.WorkflowState(), "mcp") != "" {
			return model.Reply{}, nil
		}
		if enterprise.Input.Template == job.DeviceHandoff {
			if visible, _ := enterprise.ProjectAt("mcp", at); !visible.CanPreview() {
				return model.Reply{}, nil
			}
		}
		ok, err := store.BusinessHandoffEvidenceTx(ctx, tx, obs.HandoffProof, e.NodeID, "mcp", scope, event)
		if err != nil || !ok {
			return model.Reply{}, err
		}
	}
	var reply model.Reply
	if err := json.Unmarshal([]byte(raw), &reply); err != nil {
		return model.Reply{}, err
	}
	if reply.SessionID != sessionID || reply.Status != 200 || reply.Validate() != nil {
		return model.Reply{}, nil
	}
	return reply, nil
}

func (e *Engine) redeemHandoff(ctx context.Context, tx *sql.Tx, obs model.Observation, policy model.Policy, session store.Session, at time.Time, deployment store.WorkflowDeployment) (bool, bool, string, error) {
	now := model.Epoch(at)
	if e.NodeID == "" || (obs.JobPolicyVersion > 0 && obs.JobPolicyVersion != policy.Version) || !jobAllowed(policy, obs.SessionKey, true) {
		return false, false, "", nil
	}
	destination := "ssh"
	if obs.Target == job.Receipt {
		destination = "mcp"
		if contains(session.Signals, job.MCPJoined) {
			return false, false, "", nil
		}
	} else if contains(session.Signals, job.Offered) {
		return false, false, "", nil
	}
	scope := store.HandoffScope(policy, deployment)
	if enterprise := deployment.Definition.Enterprise; enterprise != nil {
		if workflowAccessFailure(enterprise.Inventory.WorkflowState(), destination) != "" {
			return false, false, "", nil
		}
		if enterprise.Input.Template == job.DeviceHandoff {
			visible, _ := enterprise.ProjectAt(destination, at)
			if !visible.CanPreview() {
				// A closed window must not consume a reference. Keep the
				// existing expiry/revocation distinction in the audit trail.
				failure, err := store.HandoffFailureTx(ctx, tx, obs.HandoffProof, e.NodeID, destination, scope, now)
				return false, false, failure, err
			}
		}
	}
	if e.HandoffFailure != nil && e.HandoffFailure(e.NodeID, destination) != "" {
		return false, false, "", nil
	}
	if deployment.Definition.Enterprise != nil {
		retained, err := store.BusinessHandoffEvidenceTx(ctx, tx, obs.HandoffProof, e.NodeID, destination, scope, "")
		if err != nil {
			return false, false, "", err
		}
		if !retained || obs.Evidence == "" {
			failure, err := store.HandoffFailureTx(ctx, tx, obs.HandoffProof, e.NodeID, destination, scope, now)
			return false, false, failure, err
		}
	}
	redeemed, fromHTTP, err := store.RedeemHandoff(ctx, tx, obs.HandoffProof, e.NodeID, destination, scope, obs.EventID.String(), now)
	if err != nil || redeemed {
		return redeemed, fromHTTP, "", err
	}
	failure, err := store.HandoffFailureTx(ctx, tx, obs.HandoffProof, e.NodeID, destination, scope, now)
	return false, false, failure, err
}

func (e *Engine) offerHandoff(obs model.Observation, session store.Session, policy model.Policy, now float64, reply *model.Reply, signals []string, deployment store.WorkflowDeployment, object job.Object) (*store.Handoff, []string, error) {
	if !obs.WorkflowChain || e.NodeID == "" || !slices.Contains(signals, job.Matched) || contains(session.Signals, job.Matched) {
		return nil, signals, nil
	}
	destination, signal := "ssh", job.SSHOffered
	if obs.Transport == "ssh" {
		destination, signal = "mcp", job.MCPOffered
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(reply.Body), &body); err != nil {
		return nil, nil, err
	}
	failure := ""
	switch {
	case object.ID == "":
		failure = "object_unavailable"
	case !deployment.Definition.Allows(obs.Transport, destination):
		failure = "capability_missing"
	case object.Business != nil:
		failure = workflowAccessFailure(object.Business.InventoryAccess, destination)
	}
	if failure == "" && e.HandoffFailure != nil {
		failure = e.HandoffFailure(e.NodeID, destination)
	}
	if failure != "" {
		body["handoff_unavailable"] = true
		body["handoff_failure"] = failure
		slog.Debug("workflow_handoff_unavailable", "destination", destination, "node_id", e.NodeID)
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		reply.Body = string(encoded)
		return nil, signals, nil
	}
	// Domain separation keeps this reference distinct from job and plan IDs.
	ref := strings.TrimPrefix(job.Window(session.SessionKey, "handoff:"+session.ID+":"+obs.EventID.String()), "job-window-")
	proof, _ := job.HandoffProof(ref)
	expires := min(now+600, object.Expires)
	if policy.ExpiresAt != nil {
		expires = min(expires, *policy.ExpiresAt)
	}
	body["handoff"] = map[string]any{"reference": ref, "protocol": destination, "scope": "preview_only", "expires_in_seconds": max(0, int(expires-now))}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, nil, err
	}
	reply.Body = string(encoded)
	return &store.Handoff{Proof: proof, NodeID: e.NodeID, Destination: destination, Scope: store.HandoffScope(policy, deployment), Origin: obs.EventID.String(), Expires: expires, FromHTTP: obs.Transport == "http" || contains(session.Signals, job.SSHJoined)}, append(signals, signal), nil
}
