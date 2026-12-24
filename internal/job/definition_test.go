package job

import (
	"errors"
	"testing"
)

func TestWorkflowDefinitionValidation(t *testing.T) {
	d := ReviewDefinition()
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		field  string
		change func(*Definition)
	}{
		{"workflow.stages[0].role", func(d *Definition) { d.Stages[0].Role = "unknown" }},
		{"workflow.roles[1].capabilities", func(d *Definition) { d.Roles[1].Capabilities = nil }},
		{"workflow.stages[0].next", func(d *Definition) { d.Stages[0].Next = d.Stages[0].ID }},
		{"workflow.stages[0].operation", func(d *Definition) { d.Stages[0].Operation = "exec" }},
		{"workflow.links[1].capability", func(d *Definition) { d.Links[1].Capability = "write" }},
		{"workflow.links[1].to", func(d *Definition) { d.Links[1].To, d.Links[1].Capability = "web-open", "open" }},
		{"workflow.permission", func(d *Definition) { d.Permission = "write" }},
	} {
		t.Run(test.field, func(t *testing.T) {
			modified := d.Clone()
			test.change(&modified)
			var invalid *DefinitionError
			if err := modified.Validate(); !errors.As(err, &invalid) || invalid.Field != test.field {
				t.Fatalf("expected %s, got %v", test.field, err)
			}
		})
	}
}

func TestWorkflowDisplayLabelsSupportInternationalScripts(t *testing.T) {
	d := ReviewDefinition()
	d.ObjectName = "合成天气数据集"
	d.Roles[0].Task = "Rapport météo"
	d.Roles[1].Task = "مراجعة النسخ"
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	d.Roles[0].Task = "locale\u202Espoof"
	if err := d.Validate(); err == nil {
		t.Fatal("directional control was accepted")
	}
}
