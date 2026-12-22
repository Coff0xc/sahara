package scenario

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
)

func TestPublishedTemplatesCompileForEveryWorkflowRole(t *testing.T) {
	for _, name := range []string{"artifact-search", "data-catalog"} {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile("../../docs/scenarios/" + name + ".json")
			if err != nil {
				t.Fatal(err)
			}
			spec, err := DecodeSpec(raw)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := Compile(spec, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
			if err != nil || plan.Workflow == nil || len(plan.Nodes) != 4 {
				t.Fatalf("compile: %+v %v", plan, err)
			}
			for _, test := range []struct {
				field string
				edit  func(*Spec)
			}{
				{"workflow.roles[1].id", func(s *Spec) { s.Roles[2].Kind = "web" }},
				{"workflow.links[1].to", func(s *Spec) { s.Destinations = s.Destinations[:2] }},
			} {
				modified := spec.Clone()
				test.edit(&modified)
				var field *job.DefinitionError
				if err := modified.Validate(); !errors.As(err, &field) || field.Field != test.field {
					t.Fatalf("expected %s, got %v", test.field, err)
				}
			}
		})
	}
}
