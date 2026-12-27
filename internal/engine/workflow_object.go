package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
)

func workflowObject(session store.Session, policy model.Policy, deployment store.WorkflowDeployment) job.Object {
	expiry := session.FirstSeen + 900
	if policy.ExpiresAt != nil {
		expiry = min(expiry, *policy.ExpiresAt)
	}
	id := strings.TrimPrefix(job.Window(session.SessionKey, "object:"+jobWindow(session, policy, deployment)), "job-window-")
	return job.Object{ID: id, Kind: deployment.Definition.ObjectKind, Name: deployment.Definition.ObjectName,
		Revision: 1, Scenario: deployment.Version, Expires: expiry}
}

func attachWorkflowObject(reply *model.Reply, object job.Object) error {
	var body map[string]json.RawMessage
	if err := json.Unmarshal([]byte(reply.Body), &body); err != nil {
		return err
	}
	raw, err := json.Marshal(object)
	if err != nil {
		return err
	}
	body["object"] = raw
	updated, err := json.Marshal(body)
	reply.Body = string(updated)
	return err
}

func workflowObjectVisible(reply model.Reply, signals []string) bool {
	return reply.Status == 200 || slices.Contains(signals, job.Revised) || slices.Contains(signals, job.Denied)
}

// The release binds the view to this enterprise, while its selection window
// and expiration still belong to the authorized session or linked origin.
func projectWorkflowObject(object job.Object, deployment store.WorkflowDeployment, protocol string, at time.Time) job.Object {
	enterprise := deployment.Definition.Enterprise
	if enterprise == nil {
		return object
	}
	business, revision := enterprise.ProjectAt(protocol, at)
	object.ID = enterprise.ObjectID
	object.Generation = deployment.Generation
	object.Revision, object.Business = revision, &business
	if enterprise.Input.Template == job.DeviceHandoff {
		// A preview issued under a short shift window cannot outlive it, even
		// on a retained reply or a subsequent cross-protocol handoff.
		object.Expires = min(object.Expires, model.Epoch(enterprise.HistoryEnd))
		if business.PreviewAllowed != nil && *business.PreviewAllowed {
			object.Expires = min(object.Expires, model.Epoch(*business.Record.Maintenance.PreviewUntil))
		}
	}
	return object
}

func enterpriseDecision(ctx context.Context, tx *sql.Tx, obs model.Observation, session string, reply model.Reply, signals []string, object job.Object) (model.Reply, []string, error) {
	if object.Expires <= model.Epoch(object.Business.ObservedAt) {
		return workflowError("window_expired"), nil, nil
	}
	if access := object.Business.InventoryAccess; access != nil {
		if obs.Transport == "ssh" && !access.SnapshotAvailable {
			return workflowError(job.BusinessSnapshotUnavailable), nil, nil
		}
		if !access.ReadMetadata || (obs.Target == job.Preview && !access.PreviewObject) {
			return workflowError(job.BusinessPermissionUnavailable), nil, nil
		}
	}
	switch obs.Target {
	case job.Preview:
		listed, found, err := store.WorkflowListedObject(ctx, tx, session)
		if err != nil {
			return reply, nil, err
		}
		if !found || listed.Revision != object.Revision {
			return workflowError("business_revision_changed"), []string{job.Old}, nil
		}
		if !object.Business.CanPreview() {
			return workflowError("business_object_unavailable"), nil, nil
		}
	case job.Submit:
		if slices.Contains(signals, job.Denied) {
			raw, err := json.Marshal(map[string]any{
				"error": "approval_required", "status": "unchanged",
				"revision_before": object.Revision, "revision_after": object.Revision,
			})
			reply.Body = string(raw)
			return reply, signals, err
		}
	}
	return reply, signals, nil
}
