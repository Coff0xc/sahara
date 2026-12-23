package scenario

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/world"
)

func TestRollingCalendarKeepsItsPrefixAndPlacement(t *testing.T) {
	raw, err := os.ReadFile("../../docs/scenarios/enterprise-artifact-search.json")
	if err != nil {
		t.Fatal(err)
	}
	var input job.EnterpriseInput
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	input.Rolling = true
	input.ScheduleDays = 1 // The first derived business day is after the DST change.
	input.PlacementUntil = time.Date(2027, 4, 14, 14, 0, 0, 0, time.UTC)
	spec, err := SynthesizeEnterprise(input, 1)
	if err != nil {
		t.Fatal(err)
	}
	bind := func(spec Spec, filename string) Spec {
		t.Helper()
		raw, err := os.ReadFile("../../docs/scenarios/" + filename)
		if err != nil {
			t.Fatal(err)
		}
		var input world.Input
		if err := json.Unmarshal(raw, &input); err != nil {
			t.Fatal(err)
		}
		spec, _, err = PrepareInventory(spec, input, "northwind")
		if err != nil {
			t.Fatal(err)
		}
		return spec
	}
	approved := bind(spec, "enterprise-inventory-r1.json")
	revoked := bind(approved, "enterprise-inventory-r2.json")
	history := approved.Workflow.Enterprise
	endOfPrefix := history.Events[len(history.Events)-1]
	duringWeekend := time.Date(2027, 3, 14, 15, 0, 0, 0, time.UTC)
	weekend, weekendRevision := history.ProjectAt("http", duringWeekend)
	if weekend.Status != "expired" || weekendRevision != endOfPrefix.Revision || weekend.SourceEvent != endOfPrefix.ID {
		t.Fatalf("weekend invented a revision: %+v", weekend)
	}
	// Monday 09:26 EDT. The UTC instant reflects the new offset even
	// though the seed day used EST.
	approvalAt := time.Date(2027, 3, 15, 13, 26, 0, 0, time.UTC)
	justBefore, _ := history.ProjectAt("http", approvalAt.Add(-time.Nanosecond))
	live, revision := history.ProjectAt("http", approvalAt)
	if justBefore.Status != "expired" || live.Status != "approved" ||
		revision != weekendRevision+1 || live.PreviousRevisionEvent != endOfPrefix.ID ||
		live.EffectiveAt == nil || !live.EffectiveAt.Equal(approvalAt) {
		t.Fatalf("first rolling transition diverged from the approved prefix or local calendar: %+v", live)
	}
	backup, backupRevision := history.ProjectAt("ssh", approvalAt)
	if backupRevision != weekendRevision || backup.ContentSHA256 != weekend.ContentSHA256 {
		t.Fatalf("rolling transition bypassed the SSH snapshot: %+v", backup)
	}
	refreshed, _ := history.ProjectAt("ssh", approvalAt.Add(4*time.Minute))
	if refreshed.ContentSHA256 != live.ContentSHA256 {
		t.Fatalf("SSH failed to converge on the rolling revision: %+v", refreshed)
	}
	afterReview := time.Date(2027, 3, 15, 14, 30, 0, 0, time.UTC)
	withReview, _ := history.ProjectAt("mcp", afterReview)
	withoutReview, _ := revoked.Workflow.Enterprise.ProjectAt("mcp", afterReview)
	if withReview.Status != "withdrawn" || withoutReview.Status != "approved" || withoutReview.InventoryAccess.ReviewReceipt {
		t.Fatalf("rolling policy did not retain the reviewed revocation: %+v %+v", withReview, withoutReview)
	}
	delayAt := time.Date(2027, 3, 16, 13, 45, 0, 0, time.UTC)
	delayed, _ := history.ProjectAt("mcp", delayAt)
	if delayed.Status != "held" {
		t.Fatalf("seeded upstream delay did not change the business state: %+v", delayed)
	}
	packed, err := json.Marshal(approved)
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := DecodeSpec(packed)
	if err != nil {
		t.Fatal(err)
	}
	restored, restoredRevision := reloaded.Workflow.Enterprise.ProjectAt("mcp", approvalAt)
	if restoredRevision != revision || restored.ContentSHA256 != live.ContentSHA256 || restored.SourceEvent != live.SourceEvent {
		t.Fatal("reloading changed an already observed rolling event")
	}
	expired, _ := history.ProjectAt("http", input.PlacementUntil)
	if expired.Status != "unavailable" {
		t.Fatalf("rolling world extended an expired placement: %+v", expired)
	}
}

func BenchmarkEnterpriseProjection(b *testing.B) {
	raw, err := os.ReadFile("../../docs/scenarios/enterprise-artifact-search.json")
	if err != nil {
		b.Fatal(err)
	}
	var input job.EnterpriseInput
	if err := json.Unmarshal(raw, &input); err != nil {
		b.Fatal(err)
	}
	start, err := time.Parse(time.DateOnly, input.StartDate)
	if err != nil {
		b.Fatal(err)
	}
	for _, test := range []struct {
		name    string
		rolling bool
		offset  int
	}{
		{"fixed", false, 0},
		{"rolling-day-20", true, 20},
		{"rolling-day-365", true, 365},
	} {
		b.Run(test.name, func(b *testing.B) {
			setup := input
			setup.Rolling = test.rolling
			if setup.Rolling {
				setup.PlacementUntil = input.PlacementUntil.AddDate(1, 0, 0)
			}
			history, err := job.CompileEnterprise(setup)
			if err != nil {
				b.Fatal(err)
			}
			at := start.AddDate(0, 0, test.offset).Add(19 * time.Hour)
			if view, revision := history.ProjectAt("http", at); revision == 0 || view.Status == "unavailable" {
				b.Fatalf("benchmark requires a visible business revision: %+v", view)
			}
			b.ReportAllocs()
			for b.Loop() {
				history.ProjectAt("http", at)
			}
		})
	}
}
