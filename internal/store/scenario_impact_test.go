package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/world"
)

func impactFixture(t *testing.T) (*Store, scenario.Spec, ScenarioComparison) {
	t.Helper()
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "control.db"), strings.Repeat("x", 48))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := s.DB.Exec("INSERT INTO nodes(id,label,token_hash,persona_seed,version,created,revoked,evidence_key) VALUES(?,?,?,?,1,?,0,'')", "edge-01", "fixture", "unused", "sample", 1.0); err != nil {
		t.Fatal(err)
	}
	var input job.EnterpriseInput
	data, err := os.ReadFile("../../docs/scenarios/enterprise-device-handoff.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &input); err != nil {
		t.Fatal(err)
	}
	spec, err := scenario.SynthesizeEnterprise(input, 1)
	if err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("b", 64)
	if _, err := s.PublishWorkflow(t.Context(), spec, digest); err != nil {
		t.Fatal(err)
	}
	zero := 0
	return s, spec, ScenarioComparison{ScenarioID: spec.ID, NodeID: "edge-01", To: 1, Bundle: digest, ExpectedVersion: &zero}
}

func TestScenarioImpactClockAndStaleSnapshot(t *testing.T) {
	s, spec, q := impactFixture(t)
	ctx := t.Context()
	read := func(at time.Time) ScenarioImpact {
		t.Helper()
		var result ScenarioImpact
		err := s.Read(ctx, func(tx *sql.Tx) error {
			var err error
			result, err = scenarioImpactTx(ctx, tx, q, at.UTC())
			return err
		})
		if err != nil || result.After.Calendar == nil || result.PreviewSHA256 == "" {
			t.Fatalf("incomplete timed preview, %v", err)
		}
		return result
	}
	e := spec.Workflow.Enterprise
	open := e.Events[2].At
	first := read(open)
	second := read(open.Add(3*time.Minute + 59*time.Second))
	if first.PreviewSHA256 != second.PreviewSHA256 || !*first.After.Calendar.DeviceLiveEligible || !*first.After.Calendar.DeviceSSHEligible {
		t.Fatal("observation time alone changed a semantic review")
	}
	check := func(at time.Time, status, snapshot string, eligible bool, previous ScenarioImpact) {
		t.Helper()
		next := read(at)
		c := next.After.Calendar
		if c.State != status || c.SSHState != snapshot || *c.DeviceLiveEligible != eligible || *c.DeviceSSHEligible != eligible || next.PreviewSHA256 == previous.PreviewSHA256 {
			t.Fatal("shift boundary or stale SSH snapshot mishandled")
		}
	}
	check(e.Events[3].At, "recheck_due", "handoff_open", false, second)
	check(e.Events[4].At, "handoff_ready", "handoff_ready", true, read(e.Events[4].At.Add(-time.Second)))
	check(e.Events[5].At, "handoff_closed", "handoff_ready", false, read(e.Events[5].At.Add(-time.Second)))
	// After the DST transition 09:00 local means 13:00 UTC.
	afterDST := time.Date(2027, 3, 15, 13, 0, 0, 0, time.UTC)
	check(afterDST, "handoff_open", "handoff_open", true, read(afterDST.Add(-time.Second)))
	ended := read(e.HistoryEnd)
	if !ended.After.Calendar.HistoryExpired || !ended.After.Calendar.PlacementExpired ||
		*ended.After.Calendar.DeviceLiveEligible || *ended.After.Calendar.DeviceSSHEligible ||
		ended.PreviewSHA256 == read(e.HistoryEnd.Add(-time.Second)).PreviewSHA256 {
		t.Fatal("placement and history expiration must invalidate a pending operation")
	}
}

func TestScenarioImpactConcurrentGuardAndSlot(t *testing.T) {
	s, _, q := impactFixture(t)
	ctx := t.Context()
	preview, err := s.CompareScenario(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../docs/scenarios/artifact-search.json")
	if err != nil {
		t.Fatal(err)
	}
	other, err := scenario.DecodeSpec(raw)
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.PublishWorkflow(ctx, other, strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	alternate := q
	alternate.ScenarioID, alternate.Bundle, alternate.To = v.ScenarioID, v.BundleSHA256, v.Revision
	next, err := s.CompareScenario(ctx, alternate)
	if err != nil {
		t.Fatal(err)
	}
	apply := func(q ScenarioComparison, digest string) error {
		_, err := s.AssignReviewedScenario(ctx, q.ScenarioID, q.NodeID, q.To, q.Bundle, 0, false, false, digest)
		return err
	}
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { results <- apply(alternate, next.PreviewSHA256) }()
	}
	success, conflict := 0, 0
	for i := 0; i < 2; i++ {
		switch err := <-results; {
		case err == nil:
			success++
		case errors.Is(err, ErrScenarioAssignmentConflict):
			conflict++
		default:
			t.Fatal(err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatal("same review committed more than once")
	}
	if err := apply(q, preview.PreviewSHA256); !errors.Is(err, ErrScenarioAssignmentConflict) {
		t.Fatal("overwrote a newly occupied workflow slot")
	}
	if _, err := s.CompareScenario(ctx, q); !errors.Is(err, ErrScenarioAssignmentConflict) {
		t.Fatal("preview ignored occupied slot")
	}
	rows, err := s.ScenarioAssignments(ctx, "")
	if err != nil || len(rows) != 1 || rows[0].ScenarioID != alternate.ScenarioID || rows[0].Version != 1 {
		t.Fatal("colliding previews changed another scenario")
	}
	if ok, err := s.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal("invalid audit chain")
	}
}

func TestScenarioImpactInventoryProvenance(t *testing.T) {
	s, spec, _ := impactFixture(t)
	ctx := t.Context()
	raw, err := os.ReadFile("../../docs/scenarios/enterprise-device-inventory.json")
	if err != nil {
		t.Fatal(err)
	}
	var inventory world.Input
	if err := json.Unmarshal(raw, &inventory); err != nil {
		t.Fatal(err)
	}
	first, _, err := scenario.PrepareInventory(spec, inventory, "workshop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PublishWorkflow(ctx, first, strings.Repeat("c", 64)); err != nil {
		t.Fatal(err)
	}
	spec.Revision = 3
	// A new independent inventory with different grants is not a successor.
	inventory.Roles[0].Permissions = []string{"read_metadata"}
	independent, _, err := scenario.PrepareInventory(spec, inventory, "workshop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PublishWorkflow(ctx, independent, strings.Repeat("d", 64)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		from, to int
		want     string
	}{{1, 2, "incomplete"}, {2, 2, "same"}, {2, 4, "unlinked"}, {4, 2, "unlinked"}} {
		result, err := s.CompareScenario(ctx, ScenarioComparison{ScenarioID: spec.ID, From: tc.from, To: tc.to})
		if err != nil || result.InventoryRelationship != tc.want || len(result.InventoryChanges) != 0 || result.Before == nil {
			t.Fatalf("invalid inventory lineage %d→%d, %v", tc.from, tc.to, err)
		}
		if tc.to == 4 && (result.After.Access.Preview || !result.Before.Access.Preview) {
			t.Fatal("unlinked snapshots hid a permission difference")
		}
	}
}
