package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeploymentStagesAreIndependent(t *testing.T) {
	value, err := Open(context.Background(), filepath.Join(t.TempDir(), "control.db"), strings.Repeat("a", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer value.Close()
	ctx := context.Background()
	if err := value.RecordDeployment(ctx, "atlas", "edge-01", 2, StageApplied); err != nil {
		t.Fatal(err)
	}
	if err := value.RecordDeployment(ctx, "atlas", "edge-01", 2, StageHealthy()); err != nil {
		t.Fatal(err)
	}
	if err := value.RecordDeployment(ctx, "atlas", "edge-01", 2, StageVerified); err != nil {
		t.Fatal(err)
	}
	states, err := value.ScenarioDeployments(ctx, "atlas")
	if err != nil || len(states) != 1 {
		t.Fatalf("states=%+v err=%v", states, err)
	}
	state := states[0]
	if state.Revisions["applied"] != 2 || state.Revisions["health"] != 2 || state.Revisions["verified"] != 2 {
		t.Fatalf("stage revisions lost: %+v", state)
	}
	if !state.Verified || state.Cleaned {
		t.Fatalf("verification/cleanup flags wrong: %+v", state)
	}
	// Registering a node is not deployment: a different node has no stages.
	if err := value.RecordDeployment(ctx, "atlas", "edge-02", 2, StageApplied); err != nil {
		t.Fatal(err)
	}
	states, _ = value.ScenarioDeployments(ctx, "atlas")
	if len(states) != 2 {
		t.Fatalf("second node missing: %+v", states)
	}
	if err := value.RecordDeployment(ctx, "atlas", "edge-01", 1, StageCleanup); err != nil {
		t.Fatal(err)
	}
	states, _ = value.ScenarioDeployments(ctx, "atlas")
	for _, item := range states {
		if item.NodeID == "edge-01" && (!item.Cleaned || item.Revisions["applied"] != 2) {
			t.Fatalf("cleanup overwrote other stages: %+v", item)
		}
	}
	if err := value.RecordDeployment(ctx, "atlas", "edge-01", 1, "madeup"); err == nil {
		t.Fatal("invalid stage accepted")
	}
}

func StageHealthy() DeploymentStage { return StageHealth }

func TestScenarioAssignmentTableMigratesSchema11To12(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control.db")
	value, err := Open(context.Background(), path, strings.Repeat("b", 48))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := value.DB.Exec("DROP TABLE scenario_assignments; PRAGMA user_version=11"); err != nil {
		value.Close()
		t.Fatal(err)
	}
	if err := value.Close(); err != nil {
		t.Fatal(err)
	}
	migrated, err := Open(context.Background(), path, strings.Repeat("b", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer migrated.Close()
	var version int
	if err := migrated.DB.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != SchemaVersion {
		t.Fatalf("schema version after migration=%d err=%v", version, err)
	}
	var table string
	if err := migrated.DB.QueryRow("SELECT name FROM sqlite_schema WHERE type='table' AND name='scenario_assignments'").Scan(&table); err != nil || table != "scenario_assignments" {
		t.Fatalf("assignment table after migration=%q err=%v", table, err)
	}
}
