package scenario

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/world"
)

func deviceInputs(t *testing.T) (job.EnterpriseInput, world.Input) {
	t.Helper()
	read := func(name string, dst any) {
		t.Helper()
		raw, err := os.ReadFile("../../docs/scenarios/enterprise-device-" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			t.Fatal(err)
		}
	}
	var input job.EnterpriseInput
	var inventory world.Input
	read("handoff", &input)
	read("inventory", &inventory)
	return input, inventory
}

func TestDeviceHandoffWindowsAndSnapshots(t *testing.T) {
	input, inventory := deviceInputs(t)
	base, err := SynthesizeEnterprise(input, 1)
	if err != nil {
		t.Fatal(err)
	}
	bound, frozen, err := PrepareInventory(base, inventory, input.Site)
	if err != nil {
		t.Fatal(err)
	}
	e := bound.Workflow.Enterprise
	if bound.Workflow.ObjectKind != "maintenance_order" || bound.Workflow.Permission != "preview_only" ||
		len(e.Events) != 6 || !e.DeviceReviewAllowed() || base.Workflow.Enterprise.Inventory != nil {
		t.Fatal("incomplete inspection schedule or modified original")
	}
	raw, err := json.Marshal(bound)
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := DecodeSpec(raw)
	if err != nil {
		t.Fatal(err)
	}
	wantDigest := WorkflowDigest(bound.Workflow)
	// First Friday in EST, first projected Monday after the change to EDT.
	for i, start := range []time.Time{
		time.Date(2027, 3, 12, 13, 0, 0, 0, time.UTC),
		time.Date(2027, 3, 15, 12, 0, 0, 0, time.UTC),
	} {
		var previous string
		if i == 1 {
			previous = e.Events[5].ID
		}
		var orderNumber string
		for j, step := range []struct {
			minute  int
			kind    string
			preview bool
		}{
			{0, "inspection_due", false}, {45, "inspection_ready", false},
			{60, "handoff_open", true}, {64, "recheck_due", false},
			{120, "handoff_ready", true}, {247, "handoff_closed", false},
		} {
			at := start.Add(time.Duration(step.minute) * time.Minute)
			live, n := e.ProjectAt("http", at)
			mcp, m := reloaded.Workflow.Enterprise.ProjectAt("mcp", at)
			if n != i*6+j+1 || m != n || live.Status != step.kind || !live.EffectiveAt.Equal(at) ||
				live.Edition != i+1 || live.InventorySHA256 != frozen.SHA256 || !reflect.DeepEqual(live, mcp) ||
				live.CanPreview() != step.preview || live.PreviewAllowed == nil || *live.PreviewAllowed != step.preview ||
				live.SourceEvent == "" || live.PreviousRevisionEvent != previous ||
				live.Record == nil || live.Record.Maintenance == nil {
				t.Fatalf("inconsistent shift %d at %s: %s, revision %d", i, at, live.Status, n)
			}
			order := live.Record.Maintenance
			if order.Number == "" || (j > 0 && order.Number != orderNumber) || order.Equipment != e.Device ||
				!order.ShiftStart.Equal(start) || !order.ReviewDeadline.Equal(start.Add(247*time.Minute)) ||
				(order.PreviewUntil != nil) != step.preview {
				t.Fatal("wrong maintenance order or local deadline")
			}
			orderNumber = order.Number
			previous = live.SourceEvent
			status := ProjectReview(e, at)
			if status == nil || !status.Valid() || status.Current.Status != step.kind || status.Current.Revision != n ||
				len(status.Previous) != min(n-1, ReviewHistoryLimit) {
				t.Fatalf("public status diverged at %s", at)
			}
			status.Current.Status = "approved"
			if status.Valid() {
				t.Fatal("accepted artifact status on an equipment record")
			}
			ssh, snapshot := e.ProjectAt("ssh", at)
			if j != 3 && j != 5 {
				if ssh.ContentSHA256 != live.ContentSHA256 || ssh.CanPreview() != live.CanPreview() || snapshot != n {
					t.Fatal("aligned views diverged")
				}
				continue
			}
			// The stale, otherwise authorized snapshot is a historical fact.
			before, _ := e.ProjectAt("http", at.Add(-time.Nanosecond))
			if !before.CanPreview() || ssh.CanPreview() || ssh.PreviewAllowed == nil || *ssh.PreviewAllowed ||
				snapshot != n-1 || ssh.Source != "backup_snapshot" ||
				!ssh.SnapshotAt.Before(at) || ssh.ContentSHA256 != before.ContentSHA256 ||
				!ssh.Record.Maintenance.PreviewUntil.Equal(at) || !reflect.DeepEqual(ssh.Record, before.Record) {
				t.Fatalf("stale inspection became an authorization at %s", at)
			}
			refreshed, nr := e.ProjectAt("ssh", ssh.SnapshotAt.Add(5*time.Minute))
			if refreshed.ContentSHA256 != live.ContentSHA256 || nr != n || refreshed.CanPreview() {
				t.Fatal("snapshot did not refresh to the closed window")
			}
		}
	}
	weekend, n := e.ProjectAt("ssh", time.Date(2027, 3, 14, 16, 0, 0, 0, time.UTC))
	if n != 6 || weekend.Record.Maintenance.Number != "WO-20270312-0001" || weekend.CanPreview() ||
		!weekend.Record.Maintenance.ReviewDeadline.Equal(e.Events[5].At) {
		t.Fatal("rest day created a new ticket or deadline")
	}
	overdueAt := time.Date(2027, 3, 18, 16, 7, 0, 0, time.UTC)
	for _, protocol := range []string{"http", "ssh", "mcp"} {
		overdue, n := e.ProjectAt(protocol, overdueAt.Add(3*time.Minute))
		next, m := e.ProjectAt(protocol, time.Date(2027, 3, 19, 14, 0, 0, 0, time.UTC))
		if overdue.Status != "handoff_overdue" || n != 30 || overdue.CanPreview() ||
			overdue.Record.Maintenance.HoldReason != "inspection_report_missing" ||
			next.Status != "handoff_ready" || m != 35 || !next.CanPreview() ||
			overdue.Record.Maintenance.Number == next.Record.Maintenance.Number || next.Record.Maintenance.Equipment != overdue.Record.Maintenance.Equipment {
			t.Fatalf("missing report crossed into the next shift on %s", protocol)
		}
		expired, _ := e.ProjectAt(protocol, e.HistoryEnd)
		if expired.Status != "unavailable" || expired.Record != nil || expired.CanPreview() {
			t.Fatalf("continued past placement on %s", protocol)
		}
	}
	if ProjectReview(e, e.HistoryEnd) != nil || WorkflowDigest(bound.Workflow) != wantDigest {
		t.Fatal("projection extended or modified the published workflow")
	}
}

func TestDeviceHandoffRequiresIndependentPermissions(t *testing.T) {
	input, inventory := deviceInputs(t)
	spec, err := SynthesizeEnterprise(input, 1)
	if err != nil {
		t.Fatal(err)
	}
	unbound := inventory
	unbound.Workflow = nil
	if _, _, err := PrepareInventory(spec, unbound, input.Site); err == nil {
		t.Fatal("silently reverted to default grants")
	}
	for _, tc := range []struct {
		name, reason string
		edit         func(*world.Input)
	}{
		{"upstream", "upstream_read_missing", func(i *world.Input) { i.Dependencies = i.Dependencies[1:] }},
		{"snapshot", "backup_access_unavailable", func(i *world.Input) { i.Dependencies = i.Dependencies[:1] }},
		{"snapshot-reader", "backup_access_unavailable", func(i *world.Input) { i.Assignments = i.Assignments[:2] }},
		{"metadata", "preview_permission_missing", func(i *world.Input) {
			i.Roles[0].Permissions = []string{"preview_object"}
			i.Roles[1].Permissions = []string{"review_receipt"}
		}},
		{"preview", "preview_permission_missing", func(i *world.Input) { i.Roles[0].Permissions = []string{"read_metadata"} }},
		{"review", "review_permission_missing", func(i *world.Input) { i.Roles[1].Permissions = []string{"read_metadata"} }},
		{"single-role", "independent_roles_missing", func(i *world.Input) {
			i.Roles[0].Permissions = []string{"read_metadata", "preview_object", "review_receipt"}
			i.Roles[1].Permissions = []string{"read_metadata"}
		}},
		{"split-review", "independent_roles_missing", func(i *world.Input) { i.Roles[1].Permissions = []string{"review_receipt"} }},
		{"split-preview", "independent_roles_missing", func(i *world.Input) { i.Roles[0].Permissions = []string{"preview_object"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			edited := world.Frozen{Inventory: inventory}.Clone().Inventory
			tc.edit(&edited)
			restricted, _, err := PrepareInventory(spec, edited, input.Site)
			if err != nil {
				t.Fatal(err)
			}
			e := restricted.Workflow.Enterprise
			if e.DeviceReviewAllowed() || e.Events[2].Reason != tc.reason || e.Events[4].Reason != tc.reason {
				t.Fatal("missing block reason")
			}
			for _, at := range []time.Time{e.Events[2].At, e.Events[4].At, time.Date(2027, 3, 15, 14, 0, 0, 0, time.UTC)} {
				if ProjectReview(e, at) != nil {
					t.Fatal("restricted public status disclosed")
				}
				for _, protocol := range []string{"http", "ssh", "mcp"} {
					view, _ := e.ProjectAt(protocol, at)
					if view.CanPreview() || (view.Record != nil && (view.Record.Permission != "metadata_only" || view.Record.Maintenance.PreviewUntil != nil)) ||
						(tc.name == "metadata" && view.Record != nil) ||
						(protocol == "ssh" && !view.InventoryAccess.SnapshotAvailable && view.Status != "unavailable") {
						t.Fatalf("unexpected %s grant at %s", protocol, at)
					}
				}
			}
		})
	}
}

func TestDeviceHandoffBudgetAndCalendarCutoff(t *testing.T) {
	input, inventory := deviceInputs(t)
	input.BusinessDays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
	input.ScheduleDays = 14
	input.Seed = ^uint64(0)
	input.Language = "en"
	input.MaxEvents = 83
	if _, err := SynthesizeEnterprise(input, 1); err == nil {
		t.Fatal("event budget exceeded")
	}
	input.MaxEvents = 84
	base, err := SynthesizeEnterprise(input, 1)
	if err != nil {
		t.Fatal(err)
	}
	approved, _, err := PrepareInventory(base, inventory, input.Site)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.MarshalIndent(approved, "", "  ")
	if err != nil || len(raw) > MaxSpecBytes || len(approved.Workflow.Enterprise.Events) != 84 {
		t.Fatalf("oversized example: %d bytes", len(raw))
	}
	if _, err := DecodeSpec(raw); err != nil {
		t.Fatal(err)
	}
	bad := approved.Clone()
	bad.Workflow.Enterprise.Events[3].At = bad.Workflow.Enterprise.Events[3].At.Add(time.Minute)
	if bad.Validate() == nil {
		t.Fatal("accepted an unapproved window change")
	}
	bad = approved.Clone()
	bad.Workflow.ReceiptName = "replica_review"
	if bad.Validate() == nil {
		t.Fatal("accepted an unrelated receipt")
	}
	input.Seed = 2
	input.PlacementUntil = time.Date(2027, 3, 26, 14, 15, 0, 0, time.UTC)
	limited, err := SynthesizeEnterprise(input, 1)
	if err != nil {
		t.Fatal(err)
	}
	e := limited.Workflow.Enterprise
	before, _ := e.ProjectAt("http", input.PlacementUntil.Add(-time.Second))
	if !before.CanPreview() || !before.Record.Maintenance.PreviewUntil.Equal(input.PlacementUntil) ||
		ProjectReview(e, input.PlacementUntil) != nil {
		t.Fatal("rolling window ignored earlier placement expiry")
	}
}
