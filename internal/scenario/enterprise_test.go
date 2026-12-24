package scenario

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
)

func TestSyntheticEnterpriseRelease(t *testing.T) {
	for _, template := range []string{"artifact-search", "data-catalog"} {
		t.Run(template, func(t *testing.T) {
			example, err := os.ReadFile("../../docs/scenarios/enterprise-" + template + ".json")
			if err != nil {
				t.Fatal(err)
			}
			var input job.EnterpriseInput
			if err := json.Unmarshal(example, &input); err != nil {
				t.Fatal(err)
			}
			original, err := SynthesizeEnterprise(input, 1)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.MarshalIndent(original, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := DecodeSpec(raw)
			if err != nil || !reflect.DeepEqual(decoded, original) {
				t.Fatalf("frozen plan did not round-trip: %v", err)
			}
			newRelease, err := SynthesizeEnterprise(input, 2)
			if err != nil || WorkflowDigest(newRelease.Workflow) != WorkflowDigest(original.Workflow) {
				t.Fatalf("business history changed with deployment revision: %v", err)
			}
			changedInput := input
			changedInput.Seed++
			changed, err := SynthesizeEnterprise(changedInput, 2)
			if err != nil || WorkflowDigest(changed.Workflow) == WorkflowDigest(original.Workflow) ||
				changed.Workflow.Enterprise.ObjectID != original.Workflow.Enterprise.ObjectID {
				t.Fatalf("seed change did not preserve ID and change history: %v", err)
			}
			changedInput = input
			changedInput.Site = "different-site"
			changed, err = SynthesizeEnterprise(changedInput, 1)
			if err != nil || changed.Workflow.Enterprise.ObjectID == original.Workflow.Enterprise.ObjectID {
				t.Fatalf("object ID not isolated by site: %v", err)
			}
			clone := original.Clone()
			clone.Workflow.Enterprise.Events[3].Kind = "unrecorded"
			if err := clone.Validate(); err == nil || original.Validate() != nil {
				t.Fatalf("tamper detection or clone isolation failed: %v", err)
			}
			input.MaxEvents = 1
			if _, err := SynthesizeEnterprise(input, 1); err == nil {
				t.Fatal("calendar exceeded event budget")
			}
			history := original.Workflow.Enterprise
			var approval time.Time
			for index, event := range history.Events {
				if event.Kind == "approved" && approval.IsZero() {
					approval = event.At
					if index < 2 || history.Events[index-1].Revision != 0 ||
						!event.At.After(history.Events[index-1].At) || event.Previous != history.Events[index-1].ID {
						t.Fatal("approval had no earlier successful source")
					}
				}
			}
			at := approval.Add(4 * time.Minute)
			http, revision := history.ProjectAt("http", at)
			mcp, mcpRevision := history.ProjectAt("mcp", at)
			ssh, sshRevision := history.ProjectAt("ssh", at)
			if approval.IsZero() || mcp.ContentSHA256 != http.ContentSHA256 ||
				http.Status != "withdrawn" || revision != 2 || mcpRevision != revision ||
				ssh.Status != "approved" || sshRevision != 1 || ssh.Edition != 42 || ssh.Record == nil || ssh.Record.Permission != "preview_only" ||
				ssh.MaxStalenessSecond != 360 || !ssh.SnapshotAt.Equal(approval) {
				t.Fatalf("unexpected projections: http=%+v ssh=%+v mcp=%+v", http, ssh, mcp)
			}
			seventhMinute, nextRevision := history.ProjectAt("ssh", approval.Add(7*time.Minute))
			if seventhMinute.ContentSHA256 != http.ContentSHA256 || nextRevision != revision {
				t.Fatal("SSH refresh did not converge on the live fact")
			}
			end, _ := history.ProjectAt("http", history.HistoryEnd)
			if end.Status != "unavailable" {
				t.Fatal("expired schedule remained available")
			}
		})
	}
}
