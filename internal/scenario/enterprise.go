package scenario

import (
	"fmt"

	"github.com/Coff0xc/sahara/internal/job"
)

// SynthesizeEnterprise uses the same installation and validation path as
// operator-authored specs. Example domains exist only inside the decoy.
func SynthesizeEnterprise(input job.EnterpriseInput, revision int) (Spec, error) {
	history, err := job.CompileEnterprise(input)
	if err != nil {
		return Spec{}, err
	}
	workflow := job.ReviewDefinition()
	workflow.Enterprise = history
	switch input.Template {
	case "artifact-search":
		workflow.ObjectKind, workflow.ObjectName, workflow.ReceiptName = "artifact", "synthetic build manifest", "artifact_review"
		workflow.Roles[0].Task, workflow.Roles[1].Task, workflow.Roles[2].Task = "find build artifact", "inspect build manifest", "artifact receipt"
		if input.Language == "zh-CN" {
			workflow.ObjectName = "合成构建清单"
			workflow.Roles[0].Task, workflow.Roles[1].Task, workflow.Roles[2].Task = "检索构建制品", "检查构建清单", "制品复核回执"
		}
	case "data-catalog":
		workflow.ObjectKind, workflow.ObjectName, workflow.ReceiptName = "dataset", "synthetic catalog entry", "catalog_review"
		workflow.Roles[0].Task, workflow.Roles[1].Task, workflow.Roles[2].Task = "find catalog entry", "inspect data dictionary", "catalog receipt"
		if input.Language == "zh-CN" {
			workflow.ObjectName = "合成数据目录条目"
			workflow.Roles[0].Task, workflow.Roles[1].Task, workflow.Roles[2].Task = "检索目录条目", "检查数据字典", "数据目录复核回执"
		}
	case job.DeviceHandoff:
		workflow.ObjectKind, workflow.ObjectName, workflow.ReceiptName = job.DeviceOrderKind, "synthetic inspection order", job.DeviceReceiptName
		workflow.Roles[0].Task, workflow.Roles[1].Task, workflow.Roles[2].Task = "find inspection order", "inspect shift snapshot", "handoff review receipt"
		workflow.Roles[0].Metric, workflow.Roles[1].Metric = "queue_minutes", "review_minutes"
		if input.Language == "zh-CN" {
			workflow.ObjectName = "合成设备检修单"
			workflow.Roles[0].Task, workflow.Roles[1].Task, workflow.Roles[2].Task = "检索设备检修单", "核对交接班快照", "交接复核回执"
		}
	}
	host := func(role string) string { return role + "." + input.Site + ".invalid" }
	result := Spec{
		SchemaVersion: SchemaVersion, ID: input.Template + "-" + history.ObjectID[:12], Revision: revision,
		ProjectName: input.Organization, BaseURL: "https://" + host("ai") + "/v1", ModelID: "synthetic",
		Roles: []Role{
			{ID: "web", Kind: "web", ConnectsTo: []string{"ai", "terminal"}},
			{ID: "ai", Kind: "ai"},
			{ID: "terminal", Kind: "ssh", ConnectsTo: []string{"review"}},
			{ID: "review", Kind: "mcp"},
		},
		Placements: []Placement{{ID: "project-config", RoleID: "web", Path: "/srv/project/.env", ExpiresAt: history.Input.PlacementUntil}},
		Destinations: []Destination{
			{ID: "project-ai", FromRole: "web", ToRole: "ai", Host: host("ai"), Port: 443, Protocol: "api"},
			{ID: "project-terminal", FromRole: "web", ToRole: "terminal", Host: host("ops"), Port: 2222, Protocol: "ssh"},
			{ID: "terminal-review", FromRole: "terminal", ToRole: "review", Host: host("review"), Port: 8080, Protocol: "mcp"},
		},
		Workflow: &workflow,
	}
	if err := result.Validate(); err != nil {
		return Spec{}, fmt.Errorf("synthesized scenario: %w", err)
	}
	return result, nil
}
