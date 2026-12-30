package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
)

// workflowResponseTx resolves a new request against the transaction's release
// and policy. Any redeemed or issued handoff remains in the same transaction
// as the observation that records it.
func (value *Engine) workflowResponseTx(ctx context.Context, tx *sql.Tx, obs model.Observation, policy model.Policy, session *store.Session, exists bool, at time.Time, deployment store.WorkflowDeployment) (reply model.Reply, incoming []string, policyWindow string, handoff *store.Handoff, err error) {
	now := model.Epoch(at)
	isJob := job.Target(string(obs.Target))
	isReceipt := obs.Target == job.Receipt
	var object job.Object
	var hasObject bool
	if (isJob || isReceipt) && (!deployment.Loaded || obs.WorkflowBundle != deployment.Bundle) {
		code := "scenario_not_loaded"
		if contains(session.Signals, job.Offered) || isReceipt || obs.HandoffProof != "" {
			code = "scenario_changed"
		}
		reply = workflowError(code)
	}
	if reply.Status == 0 && isReceipt && contains(session.Signals, job.MCPJoined) {
		prior, err := value.readReceiptTx(ctx, tx, obs, policy, session.ID, deployment, at)
		if err != nil {
			return reply, nil, "", nil, err
		}
		if prior.Status == 200 {
			// A read is an observation, not another link or completion.
			return prior, []string{"handoff_receipt_reread"}, "", nil, nil
		}
		reason, err := store.HandoffFailureTx(ctx, tx, obs.HandoffProof, value.NodeID, "mcp", store.HandoffScope(policy, deployment), now)
		if err != nil {
			return reply, nil, "", nil, err
		}
		if reason != "" {
			incoming = append(incoming, reason)
		}
		reply = handoffError()
	}
	if reply.Status == 0 && (isReceipt || obs.HandoffProof != "") {
		redeemed, fromHTTP, failure, err := value.redeemHandoff(ctx, tx, obs, policy, *session, at, deployment)
		if err != nil {
			return reply, incoming, policyWindow, handoff, err
		}
		if !redeemed {
			if failure != "" {
				incoming = append(incoming, failure)
			}
			id := session.ID
			reply = handoffError()
			reply.SessionID = id
		} else {
			object, hasObject, err = store.WorkflowOriginObject(ctx, tx, obs.EventID.String())
			if err != nil {
				return reply, incoming, policyWindow, handoff, err
			}
		}
		if redeemed && isReceipt {
			receipt, err := json.Marshal(struct {
				Status string `json:"review_status"`
				Scope  string `json:"scope"`
				Name   string `json:"receipt"`
			}{"preview_ready", deployment.Definition.Permission, deployment.Definition.ReceiptName})
			if err != nil {
				return reply, incoming, policyWindow, handoff, err
			}
			reply = model.Reply{Status: 200, Body: string(receipt), MediaType: "application/json", Source: "rules"}
			incoming = append(incoming, job.MCPJoined)
			if hasObject {
				object = projectWorkflowObject(object, deployment, "mcp", at)
				if err := attachWorkflowObject(&reply, object); err != nil {
					return reply, incoming, policyWindow, handoff, err
				}
			}
			if fromHTTP {
				incoming = append(incoming, job.FullReview)
			}
		} else if redeemed {
			session.Signals = store.SortUniqueStrings(append(session.Signals, job.SSHJoined))
			incoming = append(incoming, job.SSHJoined)
		}
	}
	if isJob && reply.Status == 0 {
		if !hasObject && exists {
			object, hasObject, err = store.WorkflowSessionObject(ctx, tx, session.ID)
			if err != nil {
				return reply, incoming, policyWindow, handoff, err
			}
		}
		own := workflowObject(*session, policy, deployment)
		local := !contains(session.Signals, job.SSHJoined)
		if !hasObject && local {
			object, hasObject = own, true
			if deployment.Definition.Enterprise == nil && contains(session.Signals, job.Revised) {
				object.Revision = 2
			}
		}
		var derived []string
		reply, derived, policyWindow = jobReply(obs, *session, policy, value.Persona.Service, deployment)
		if hasObject && object.Expires <= now && object.Scenario == deployment.Version && workflowObjectVisible(reply, derived) {
			reply, derived, policyWindow = workflowError("window_expired"), nil, ""
		}
		if hasObject && workflowObjectVisible(reply, derived) {
			object = projectWorkflowObject(object, deployment, obs.Transport, at)
			if object.Business == nil && object.ID == own.ID && contains(derived, job.Revised) {
				object.Revision = 2
			}
			if object.Business != nil {
				reply, derived, err = enterpriseDecision(ctx, tx, obs, session.ID, reply, derived, object)
				if err != nil {
					return reply, incoming, policyWindow, handoff, err
				}
				if !workflowObjectVisible(reply, derived) {
					policyWindow = ""
					if e := deployment.Definition.Enterprise; e != nil && e.Input.Template == job.DeviceHandoff && object.Business.Record == nil {
						// A denied metadata read must not reveal even the synthetic
						// inventory aliases in the access decision.
						hasObject = false
					}
				}
			}
			if hasObject {
				if err := attachWorkflowObject(&reply, object); err != nil {
					return reply, incoming, policyWindow, handoff, err
				}
			}
		}
		handoff, derived, err = value.offerHandoff(obs, *session, policy, now, &reply, derived, deployment, object)
		if err != nil {
			return reply, incoming, policyWindow, handoff, err
		}
		incoming = append(incoming, derived...)
	}
	if (isJob || isReceipt) && deployment.Generation > 0 {
		reply.ScenarioVersion = deployment.Version
	}
	return reply, incoming, policyWindow, handoff, nil
}
