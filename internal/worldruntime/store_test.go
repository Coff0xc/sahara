package worldruntime

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/world"
)

func runtimePlanFixture(now time.Time) Plan {
	return Plan{Version: 1, Generation: 1, ExpiresUnix: now.Add(time.Minute).Unix(), MaxRunning: 1, CatalogSHA256: strings.Repeat("a", 64), ExecutableSHA256: strings.Repeat("b", 64),
		Instances: []Instance{{ID: "instance-b", ResourceID: "local-b", WorldID: "world-b", GenesisSHA256: strings.Repeat("c", 64), Desired: "running", Priority: 1},
			{ID: "instance-a", ResourceID: "local-a", WorldID: "world-a", GenesisSHA256: strings.Repeat("d", 64), Desired: "running", Priority: 2}}}
}

func TestRuntimePlanStrictSelection(t *testing.T) {
	plan := runtimePlanFixture(time.Now())
	first, err := Prepare(plan)
	if err != nil || first.Plan.Instances[0].ID != "instance-a" || !Selection(first.Plan)["instance-a"] || Selection(first.Plan)["instance-b"] {
		t.Fatal("plan normalization or slot choice differs", err)
	}
	plan.Instances[0], plan.Instances[1] = plan.Instances[1], plan.Instances[0]
	second, err := Prepare(plan)
	if err != nil || first.SHA256 != second.SHA256 {
		t.Fatal("plan digest depends on input order", err)
	}
	raw, _ := json.Marshal(plan)
	decoded, err := DecodePlan(raw)
	if err != nil || decoded.Instances[0].ID != "instance-a" {
		t.Fatal("valid typed plan refused", err)
	}
	for _, mutation := range []string{
		strings.Replace(string(raw), `"priority":2`, `"Priority":2`, 1),
		strings.Replace(string(raw), `"priority":2`, `"priority":null`, 1),
		strings.Replace(string(raw), `"generation":1`, `"generation":1,"generation":1`, 1),
		strings.Replace(string(raw), `"id":"instance-a"`, `"id":"../outside"`, 1),
		strings.Replace(string(raw), `"world_id":"world-a"`, `"world_id":"world-b"`, 1),
	} {
		if _, err := DecodePlan([]byte(mutation)); err == nil {
			t.Fatal("invalid runtime plan accepted", mutation)
		}
	}
}

// Storage fixture: the real application health and renderer are exercised by
// the independent app-level lifecycle test, not inferred from these rows.
func TestRuntimeStoreFencesEpochGenerationAndIdentity(t *testing.T) {
	parent, err := privatefile.MkdirTemp(t.TempDir(), "registry-")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(parent, "runtime")
	ctx := t.Context()
	if err := Init(ctx, root); err != nil {
		t.Fatal(err)
	}
	store, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now()
	plan, _ := Prepare(runtimePlanFixture(now))
	if changed, err := store.Apply(ctx, plan, plan.SHA256, now); err != nil || !changed {
		t.Fatal("initial plan not committed", err)
	}
	if changed, err := store.Apply(ctx, plan, plan.SHA256, now); err != nil || changed {
		t.Fatal("exact generation replay changed state", err)
	}
	epoch, err := store.BeginEpoch(ctx)
	if err != nil || epoch != 1 {
		t.Fatal("initial epoch", epoch, err)
	}
	row := plan.Plan.Instances[0]
	proof := world.LedgerVerification{WorldID: row.WorldID, GenesisSHA256: row.GenesisSHA256, StateSHA256: strings.Repeat("1", 64), HeadSHA256: strings.Repeat("2", 64)}
	obs := Observation{InstanceID: row.ID, ResourceID: row.ResourceID, WorldID: row.WorldID, GenesisSHA256: row.GenesisSHA256, Generation: 1, Epoch: epoch, Phase: "ready", Reason: "actual-verified", Address: "127.0.0.1:20001", Verification: &proof, ObservedAtMS: now.UnixMilli()}
	if err := store.Record(ctx, obs); err != nil {
		t.Fatal(err)
	}
	obs.ObservedAtMS++
	if err := store.Record(ctx, obs); err != nil {
		t.Fatal("identical observation heartbeat failed", err)
	}
	if history, err := store.History(ctx, 0, 100); err != nil || len(history) != 1 {
		t.Fatal("heartbeat created artificial evidence", err, history)
	}
	if err := store.Admit(ctx, epoch, 1, row.ID, false, now.Add(time.Second)); err != nil {
		t.Fatal("observed ready instance was not admitted", err)
	}
	if err := store.Admit(ctx, epoch, 1, row.ID, false, now.Add(10*time.Second)); !errors.Is(err, ErrPlanConflict) {
		t.Fatal("stale observation continued admitting normal requests", err)
	}
	if err := store.Admit(ctx, epoch, 1, row.ID, true, now.Add(10*time.Second)); err != nil {
		t.Fatal("stale observation prevented recovery verification", err)
	}
	advanced := proof
	advanced.Revision, advanced.Events, advanced.StateSHA256, advanced.HeadSHA256 = 1, 1, strings.Repeat("3", 64), strings.Repeat("4", 64)
	obs.ObservedAtMS++
	obs.Verification = &advanced
	if err := store.Record(ctx, obs); err != nil {
		t.Fatal("advanced verified state rejected", err)
	}
	old := obs
	old.Verification = &proof
	old.ObservedAtMS++
	if err := store.Record(ctx, old); !errors.Is(err, ErrWorldRollback) {
		t.Fatal("old proof replaced durable runtime watermark", err)
	}
	if watermark, err := store.Watermark(ctx, row.ID); err != nil || watermark == nil || *watermark != advanced {
		t.Fatal("watermark did not preserve highest proof", err)
	}
	status, err := store.Status(ctx)
	if err != nil || Describe(status, false, now.Add(time.Second)).Instances[0].Effective != "unobserved" || Describe(status, true, now.Add(10*time.Second)).Instances[0].Effective != "unobserved" {
		t.Fatal("missing or stale controller evidence reported ready", err)
	}
	other := plan.Plan.Instances[1]
	outOfBudget := obs
	outOfBudget.InstanceID, outOfBudget.ResourceID, outOfBudget.WorldID, outOfBudget.GenesisSHA256 = other.ID, other.ResourceID, other.WorldID, other.GenesisSHA256
	outOfBudget.Verification = &world.LedgerVerification{WorldID: other.WorldID, GenesisSHA256: other.GenesisSHA256, StateSHA256: proof.StateSHA256, HeadSHA256: proof.HeadSHA256}
	if err := store.Record(ctx, outOfBudget); !errors.Is(err, ErrPlanConflict) {
		t.Fatal("nonselected instance received a ready observation", err)
	}
	plan.Plan.Generation++
	plan.Plan.Instances = []Instance{}
	plan, _ = Prepare(plan.Plan)
	if _, err := store.Apply(ctx, plan, plan.SHA256, now); err != nil {
		t.Fatal(err)
	}
	if err := store.Record(ctx, obs); !errors.Is(err, ErrPlanConflict) {
		t.Fatal("old desired generation could still publish observations", err)
	}
	if err := store.Admit(ctx, epoch, 1, row.ID, false, now); err == nil {
		t.Fatal("superseded runtime plan still admitted new operations")
	}
	newEpoch, err := store.BeginEpoch(ctx)
	if err != nil || newEpoch != 2 {
		t.Fatal("controller epoch did not advance", err)
	}
	obs.Generation, obs.Phase, obs.Reason, obs.Address, obs.Verification = 2, "stopped", "controller-exit", "", nil
	if err := store.Record(ctx, obs); !errors.Is(err, ErrControllerFenced) {
		t.Fatal("old controller epoch could still publish observations", err)
	}
	obs.Epoch = newEpoch
	obs.ObservedAtMS++
	if err := store.Record(ctx, obs); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "DELETE FROM runtime_watermarks WHERE instance_id=?", obs.InstanceID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Watermark(ctx, obs.InstanceID); !errors.Is(err, ErrRuntime) {
		t.Fatal("history with missing watermark index was accepted", err)
	}
	if _, err := store.db.ExecContext(ctx, "INSERT INTO runtime_watermarks VALUES(?,?,?,?)", obs.InstanceID, advanced.Revision, advanced.StateSHA256, advanced.HeadSHA256); err != nil {
		t.Fatal(err)
	}
	plan.Plan.Generation++
	row.ID = "replacement-instance"
	plan.Plan.Instances = []Instance{row}
	plan, _ = Prepare(plan.Plan)
	if _, err := store.Apply(ctx, plan, plan.SHA256, now); !errors.Is(err, ErrPlanConflict) {
		t.Fatal("removed world identity was reassigned to another instance", err)
	}
	// A raw altered observation cannot replace the independently persisted
	// transition evidence. Only the owned temporary fixture is changed.
	if _, err := store.db.ExecContext(ctx, "UPDATE runtime_observations SET document=json_set(document,'$.reason','invented') WHERE instance_id=?", obs.InstanceID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Status(ctx); !errors.Is(err, ErrRuntime) {
		t.Fatal("runtime status accepted corrupted observation", err)
	}
	if err := store.Record(ctx, obs); !errors.Is(err, ErrRuntime) {
		t.Fatal("runtime observation overwrote drifted evidence", err)
	}
}
