package engine

import (
	"encoding/json"
	"slices"
	"strings"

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
