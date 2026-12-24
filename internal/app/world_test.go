package app

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/world"
)

func TestWorldCommandsReviewImportAndVerifyBundle(t *testing.T) {
	ctx := t.Context()
	scratch := t.TempDir()
	run := func(args ...string) []byte {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if err := Run(ctx, args, &stdout, &stderr); err != nil {
			t.Fatalf("%v: %v %s", args, err, stderr.String())
		}
		return stdout.Bytes()
	}
	save := func(name string, content []byte) string {
		t.Helper()
		file := filepath.Join(scratch, name)
		if err := os.WriteFile(file, content, 0o600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	reject := func(args ...string) {
		t.Helper()
		var stdout bytes.Buffer
		if err := Run(ctx, args, &stdout, io.Discard); err == nil || stdout.Len() != 0 {
			t.Fatalf("invalid import returned an output: %v", err)
		}
	}
	enterpriseFixture := "../../docs/scenarios/enterprise-artifact-search.json"
	data, err := os.ReadFile(enterpriseFixture)
	if err != nil {
		t.Fatal(err)
	}
	var setup job.EnterpriseInput
	if err := json.Unmarshal(data, &setup); err != nil {
		t.Fatal(err)
	}
	setup.TimeZone = "UTC"
	setup.StartDate = time.Now().UTC().Format(time.DateOnly)
	setup.BusinessDays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
	setup.ScheduleDays = 1
	setup.PlacementUntil = time.Now().UTC().Add(72 * time.Hour)
	data, err = json.Marshal(setup)
	if err != nil {
		t.Fatal(err)
	}
	base := save("base.json", run("scenario", "synthesize", "--input", save("enterprise.json", data)))
	first := "../../docs/scenarios/enterprise-inventory-r1.json"
	arguments := []string{"--site", "northwind", "--spec", base, "--input", first}
	type preview struct {
		Approval world.Frozen
		Diff     world.Diff
	}
	var approved preview
	if err := json.Unmarshal(run(append([]string{"world", "preview"}, arguments...)...), &approved); err != nil {
		t.Fatal(err)
	}
	if approved.Approval.ScenarioRevision != 2 || len(approved.Diff.Changes) == 0 {
		t.Fatalf("preview omitted the next frozen release: %+v", approved)
	}
	reject(append([]string{"world", "import"}, arguments...)...)
	reject(append(append([]string{"world", "import"}, arguments...), "--approve-sha256", strings.Repeat("0", 64))...)
	reject("world", "preview", "--site", "another-site", "--spec", base, "--input", first)
	malformed := save("unexpected.json", []byte(`{"version":1,"site":"northwind","revision":1,"credential":"invalid"}`))
	reject("world", "preview", "--site", "northwind", "--spec", base, "--input", malformed)

	update := func(arguments []string, approval string) []byte {
		t.Helper()
		return run(append(append([]string{"world", "import"}, arguments...), "--approve-sha256", approval)...)
	}
	v1 := save("approved-1.json", update(arguments, approved.Approval.SHA256))
	second := "../../docs/scenarios/enterprise-inventory-r2.json"
	arguments = []string{"--site", "northwind", "--spec", v1, "--input", second}
	var updated preview
	if err := json.Unmarshal(run(append([]string{"world", "preview"}, arguments...)...), &updated); err != nil {
		t.Fatal(err)
	}
	v2 := save("approved-2.json", update(arguments, updated.Approval.SHA256))
	reject("world", "diff", "--site", "another-site", "--before", v1, "--after", v2)
	reject("world", "diff", "--site", "northwind", "--before", base, "--after", v2)
	var diff world.Diff
	if err := json.Unmarshal(run("world", "diff", "--site", "northwind", "--before", v1, "--after", v2), &diff); err != nil {
		t.Fatal(err)
	}
	if diff.BeforeSHA256 != approved.Approval.SHA256 || diff.AfterSHA256 != updated.Approval.SHA256 ||
		len(diff.Changes) != 6 {
		t.Fatalf("missing reviewed changes: %+v", diff)
	}
	output := filepath.Join(scratch, "approved-release")
	run("scenario", "generate", "--spec", v2, "--output", output)
	bundlePath := filepath.Join(output, "bundle.json")
	verified := run("scenario-verify", "--bundle", bundlePath, "--gateway", filepath.Join(output, "gateway.json"))
	if !bytes.Contains(verified, []byte("Scenario verified")) {
		t.Fatalf("scenario verifier did not accept the bundled inventory: %s", verified)
	}
	published, err := scenario.LoadBundle(bundlePath)
	if err != nil || published.Spec.Revision != 3 {
		t.Fatalf("published spec: %v", err)
	}
	enterprise := published.Spec.Workflow.Enterprise
	view, _ := enterprise.ProjectAt("ssh", time.Now().UTC())
	if enterprise.Inventory.ParentSHA256 != approved.Approval.SHA256 ||
		view.InventorySHA256 != updated.Approval.SHA256 || view.InventoryRevision != 2 ||
		published.Spec.Workflow.Permission != "preview_only" {
		t.Fatal("bundle did not preserve approved inventory provenance and read-only scope")
	}
}
