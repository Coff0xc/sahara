package worldruntime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/world"
	"golang.org/x/sys/windows"
)

func TestInspectionControllerLocks(t *testing.T) {
	parent, err := privatefile.MkdirTemp(t.TempDir(), "inspect-")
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
	if _, err := store.Apply(ctx, plan, plan.SHA256, now); err != nil {
		t.Fatal(err)
	}
	epoch, err := store.BeginEpoch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	row := plan.Plan.Instances[0]
	proof := world.LedgerVerification{WorldID: row.WorldID, GenesisSHA256: row.GenesisSHA256, StateSHA256: strings.Repeat("e", 64), HeadSHA256: strings.Repeat("f", 64)}
	observation := Observation{InstanceID: row.ID, ResourceID: row.ResourceID, WorldID: row.WorldID, GenesisSHA256: row.GenesisSHA256, Generation: 1, Epoch: epoch, Phase: "ready", Reason: "actual-verified", Address: "127.0.0.1:10000", Verification: &proof, ObservedAtMS: now.UnixMilli()}
	if err := store.Record(ctx, observation); err != nil {
		t.Fatal(err)
	}
	lock := func(name string) *os.File {
		t.Helper()
		f, err := os.Open(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{Offset: 128 << 10}); err != nil {
			t.Fatal(err)
		}
		return f
	}
	check := func(held bool) {
		t.Helper()
		view, err := Inspect(ctx, root, 0)
		if err != nil || view.Runtime.ControllerHeld != held || len(view.Runtime.Instances) != 2 ||
			(view.Runtime.Instances[0].Effective == "ready") != held || len(view.Transitions) != 1 || view.Transitions[0].Sequence != 1 {
			t.Fatalf("expected ownership %v, got %+v, %v", held, view, err)
		}
	}
	lock(LockName)
	check(false)
	if err := privatefile.WriteExclusive(filepath.Join(root, EpochLockName(epoch)), []byte("test")); err != nil {
		t.Fatal(err)
	}
	marker := lock(EpochLockName(epoch))
	check(true)
	if err := marker.Close(); err != nil {
		t.Fatal(err)
	}
	check(false)
}
