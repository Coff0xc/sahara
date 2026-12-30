package scenario

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
)

func TestReviewTemplateProjections(t *testing.T) {
	start := time.Date(2027, 3, 12, 0, 0, 0, 0, time.UTC)
	for _, language := range []string{"zh-CN", "en"} {
		for _, name := range []string{"stock-transfer", "returns-review", "invoice-match", "quality-release", "model-evaluation", "inference-capacity"} {
			t.Run(language+"/"+name, func(t *testing.T) {
				input := job.EnterpriseInput{
					Version: 1, Site: "local", Organization: "Synthetic Demo", Industry: "technology", Size: "small", Region: "local",
					Language: language, Template: name, Seed: 43, StartDate: start.Format(time.DateOnly), TimeZone: "UTC",
					BusinessDays: []string{"fri"}, ScheduleDays: 1, SnapshotMins: 5, MaxEvents: 87,
					PlacementUntil: start.AddDate(0, 0, 30), Rolling: true,
				}
				spec, err := SynthesizeEnterprise(input, 1)
				if err != nil {
					t.Fatal(err)
				}
				raw, err := json.Marshal(spec)
				if err != nil {
					t.Fatal(err)
				}
				decoded, err := DecodeSpec(raw)
				if err != nil || !reflect.DeepEqual(spec, decoded) {
					t.Fatal("template did not round-trip", err)
				}
				if preview, err := PreflightRelease(decoded, start); err != nil || !preview.PlacementWindowValid {
					t.Fatal("invalid deployment window", err)
				}
				plan, err := Compile(decoded, start)
				if err != nil || len(plan.Nodes) != 4 || plan.Workflow == nil || !plan.Workflow.Allows("http", "ssh") ||
					!plan.Workflow.Allows("ssh", "mcp") || plan.Workflow.Permission != "preview_only" {
					t.Fatal("missing read-only deployment path", err)
				}
				e := decoded.Workflow.Enterprise
				at := start.Add(9*time.Hour + 4*time.Minute)
				live, rev := e.ProjectAt("http", at)
				ssh, old := e.ProjectAt("ssh", at)
				mcp, current := e.ProjectAt("mcp", at)
				if old != 1 || rev != 2 || current != rev || !reflect.DeepEqual(live, mcp) ||
					live.CanPreview() || !ssh.CanPreview() || live.Record == nil || ssh.Record == nil {
					t.Fatal("expected a live withdrawal and an older approved snapshot")
				}
				if len(live.Record.Steps) != 6 || live.Record.Steps[3].Reason != "visible" ||
					live.Record.Steps[5].Reason == "visible" || ssh.Record.Steps[5].Reason != "visible" {
					t.Fatal("discrepancy and receipt visibility diverged from the revision")
				}
				view, _ := e.ProjectAt("http", start.Add(10*time.Hour))
				m := make(map[string]int)
				for _, measure := range view.Record.Measures {
					m[measure.Metric] = measure.Value
				}
				if len(m) < 3 || view.Record.Permission != "preview_only" || view.Record.Steps[5].Reason != "visible" {
					t.Fatal("missing read-only review measures", m)
				}
				switch name {
				case "stock-transfer":
					if m["units"] != m["received_units"]+m["in_transit"]+m["returned_units"] || m["returned_units"] == 0 {
						t.Fatal(m)
					}
				case "returns-review":
					if m["on_hand"] != m["opening_units"]+m["returned_units"] {
						t.Fatal(m)
					}
				case "invoice-match":
					if m["invoice_cents"] == 0 || m["invoice_cents"] != m["received_units"]*m["unit_cents"] || m["invoice_cents"] != m["expected_cents"] {
						t.Fatal(m)
					}
					for _, measure := range live.Record.Measures {
						if measure.Metric == "invoice_cents" && measure.Value != 0 {
							t.Fatal("withdrawn review must not show a settled amount")
						}
					}
				case "quality-release":
					if m["sample_units"] != m["passed_units"]+m["rework_units"] {
						t.Fatal(m)
					}
				case "model-evaluation":
					if m["test_cases"] != m["passed_cases"]+m["failed_cases"] {
						t.Fatal(m)
					}
				case "inference-capacity":
					if m["replicas"] != m["busy_replicas"]+m["idle_replicas"] {
						t.Fatal(m)
					}
				}
				expired, _ := e.ProjectAt("http", e.HistoryEnd)
				if expired.CanPreview() || expired.Record != nil && len(expired.Record.Measures) != 0 {
					t.Fatal("measures leaked beyond the placement")
				}
			})
		}
	}
}
