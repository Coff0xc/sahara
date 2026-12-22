package scenario

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/Coff0xc/sahara/internal/job"
)

type WorkflowPreview struct {
	ScenarioID string         `json:"scenario_id"`
	Revision   int            `json:"revision"`
	SHA256     string         `json:"workflow_sha256"`
	Workflow   job.Definition `json:"workflow"`
}

func WorkflowDigest(definition *job.Definition) string {
	if definition == nil {
		return ""
	}
	encoded, _ := json.Marshal(definition)
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}

func PreviewWorkflow(spec Spec) (WorkflowPreview, error) {
	if err := spec.Validate(); err != nil {
		return WorkflowPreview{}, err
	}
	definition := spec.Workflow
	if definition == nil {
		review := job.ReviewDefinition()
		definition = &review
	}
	return WorkflowPreview{spec.ID, spec.Revision, WorkflowDigest(definition), definition.Clone()}, nil
}

func CompareWorkflows(left, right WorkflowPreview) ([]string, error) {
	if left.ScenarioID != right.ScenarioID {
		return nil, errors.New("workflow comparison requires the same scenario ID")
	}
	changes := []string{}
	fields := []struct {
		name string
		a, b any
	}{
		{"version", left.Workflow.Version, right.Workflow.Version},
		{"permission", left.Workflow.Permission, right.Workflow.Permission},
		{"object_kind", left.Workflow.ObjectKind, right.Workflow.ObjectKind},
		{"object_name", left.Workflow.ObjectName, right.Workflow.ObjectName},
		{"receipt_name", left.Workflow.ReceiptName, right.Workflow.ReceiptName},
		{"roles", left.Workflow.Roles, right.Workflow.Roles},
		{"stages", left.Workflow.Stages, right.Workflow.Stages},
		{"links", left.Workflow.Links, right.Workflow.Links},
	}
	for _, field := range fields {
		if !reflect.DeepEqual(field.a, field.b) {
			changes = append(changes, field.name)
		}
	}
	return changes, nil
}
