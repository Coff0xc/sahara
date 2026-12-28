package app

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/world"
)

func TestDeviceHandoffScenarioCLI(t *testing.T) {
	root := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	run := func(args ...string) []byte {
		t.Helper()
		var out bytes.Buffer
		if err := Run(t.Context(), args, &out, io.Discard); err != nil {
			t.Fatalf("local %s: %v", args[0], err)
		}
		if bytes.Contains(out.Bytes(), []byte("sk-sahara-")) {
			t.Fatal("unexpected secret material in command output")
		}
		return out.Bytes()
	}
	// Use a current placement for generation, keeping the published example
	// deterministic for offline synthesis and calendar regression tests.
	raw, err := os.ReadFile("../../docs/scenarios/enterprise-device-handoff.json")
	if err != nil {
		t.Fatal(err)
	}
	var input job.EnterpriseInput
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	input.StartDate = now.Format(time.DateOnly)
	input.PlacementUntil = now.AddDate(0, 0, 30)
	input.TimeZone = "UTC"
	input.BusinessDays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
	input.ScheduleDays = 14
	raw, err = json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	filename := write("input.json", raw)
	specPath := write("synthetic.json", run("scenario", "synthesize", "--input", filename))
	args := []string{"--input", "../../docs/scenarios/enterprise-device-inventory.json", "--site", input.Site, "--spec", specPath}
	var preview struct{ Approval world.Frozen }
	if err := json.Unmarshal(run(append([]string{"world", "preview"}, args...)...), &preview); err != nil {
		t.Fatal(err)
	}
	reviewed := run(append(append([]string{"world", "import"}, args...), "--approve-sha256", preview.Approval.SHA256)...)
	approved := write("reviewed.json", reviewed)
	var workflow scenario.WorkflowPreview
	if err := json.Unmarshal(run("scenario", "preview", "--spec", approved), &workflow); err != nil {
		t.Fatal(err)
	}
	if workflow.Revision != 2 || workflow.Workflow.Enterprise == nil || workflow.Workflow.Enterprise.Input.Template != job.DeviceHandoff ||
		!workflow.Workflow.Enterprise.DeviceReviewAllowed() || len(workflow.Workflow.Enterprise.Events) != 84 {
		t.Fatal("reviewed inventory missing from CLI preview")
	}
	output := filepath.Join(root, "release")
	run("scenario", "generate", "--spec", approved, "--output", output)
	bundlePath := filepath.Join(output, "bundle.json")
	bundle, err := scenario.LoadBundle(bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := scenario.BundleDigest(bundle)
	if err != nil || scenario.WorkflowDigest(bundle.Spec.Workflow) != workflow.SHA256 ||
		bundle.Spec.Workflow.Enterprise.Inventory.SHA256 != preview.Approval.SHA256 {
		t.Fatal("generated bundle changed the approved workflow")
	}
	verified := run("scenario-verify", "--bundle", bundlePath, "--gateway", filepath.Join(output, "gateway.json"))
	if !bytes.Contains(verified, []byte("bundle_sha256="+digest)) {
		t.Fatal("CLI did not confirm the canonical bundle identity")
	}
	tampered := bytes.Replace(reviewed, []byte("handoff_ready"), []byte("handoff_open"), 1)
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"scenario", "preview", "--spec", write("changed.json", tampered)}, &out, io.Discard); err == nil || out.Len() != 0 {
		t.Fatal("CLI accepted a material change to the frozen history")
	}
}
