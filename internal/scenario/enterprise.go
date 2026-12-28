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
	domain, _ := job.FindDomain(input.Template)
	workflow := domain.Definition(input.Language)
	workflow.Enterprise = history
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
