package worldruntime

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/world"
)

func TestInspectionReadOnlyAndFreshness(t *testing.T) {
	dir, err := privatefile.MkdirTemp(t.TempDir(), "inspect-")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "runtime")
	if err := Init(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	db, err := openRegistry(t.Context(), root, openObserver)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.BeginEpoch(t.Context()); err == nil {
		t.Fatal("read-only observer advanced the controller epoch")
	}
	view, err := Inspect(t.Context(), root, 0)
	if err != nil || view.Runtime.Registry.Epoch != 0 || view.Total != 0 {
		t.Fatal(view, err)
	}
	now := time.Unix(1900000000, 0)
	plan, _ := Prepare(runtimePlanFixture(now))
	row := plan.Plan.Instances[0]
	proof := world.LedgerVerification{WorldID: row.WorldID, GenesisSHA256: row.GenesisSHA256, StateSHA256: strings.Repeat("a", 64), HeadSHA256: strings.Repeat("c", 64)}
	s := Status{Plan: &plan, Epoch: 1, LastObserved: []Observation{{InstanceID: row.ID, ResourceID: row.ResourceID, WorldID: row.WorldID, GenesisSHA256: row.GenesisSHA256, Epoch: 1, Generation: 1,
		Phase: "ready", Reason: "actual-verified", Verification: &proof, Address: "127.0.0.1:1212", ObservedAtMS: now.UnixMilli()}}}
	for offset, reason := range map[time.Duration]string{-time.Millisecond: "future-observation", FreshnessLimit: "actual-verified", FreshnessLimit + time.Millisecond: "stale-observation", time.Minute: "authorization-expired"} {
		if got := Describe(s, true, now.Add(offset)).Instances[0]; got.Reason != reason || (got.Effective == "ready") != (offset == FreshnessLimit) {
			t.Fatal(offset, got)
		}
	}
	s.Epoch++
	if got := Describe(s, true, now).Instances[0]; got.Reason != "controller-changed" || got.Effective == "ready" {
		t.Fatal(got)
	}
}
