package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestScenarioAssignmentRevokeCleanupLifecycle(t *testing.T) {
	value, err := Open(context.Background(), filepath.Join(t.TempDir(), "control.db"), strings.Repeat("c", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer value.Close()
	ctx := context.Background()
	if _, err := value.DB.Exec(`INSERT INTO nodes(id,label,token_hash,persona_seed,version,created,revoked,evidence_key) VALUES(?,?,?,?,1,?,0,'')`, "edge-01", "edge", "hash", "seed", 1.0); err != nil {
		t.Fatal(err)
	}
	// Synthetic/legacy deployment rows must not poison a new desired assignment.
	if err := value.RecordDeployment(ctx, "atlas", "edge-01", 1, StageCleanup); err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	assignment, err := value.AssignScenarioDesired(ctx, "atlas", "edge-01", 1, digest, 0)
	if err != nil || assignment.State != "active" || assignment.Version != 1 {
		t.Fatalf("assignment=%+v err=%v", assignment, err)
	}
	if _, err := value.ReportScenarioLoaded(ctx, "atlas", "edge-01", 1, digest); err != nil {
		t.Fatal(err)
	}
	revoked, err := value.RevokeScenarioAssignment(ctx, "atlas", "edge-01", 1)
	if err != nil || revoked.State != "revoked" || revoked.Applied {
		t.Fatalf("revoked=%+v err=%v", revoked, err)
	}
	if _, err := value.ReportScenarioLoaded(ctx, "atlas", "edge-01", 1, digest); err != ErrScenarioAssignmentRevoked {
		t.Fatalf("revoked report err=%v", err)
	}
	requested, err := value.RequestScenarioCleanup(ctx, "atlas", "edge-01", revoked.Version)
	if err != nil || requested.State != "cleanup_requested" {
		t.Fatalf("requested=%+v err=%v", requested, err)
	}
	cleaned, err := value.ReportScenarioCleanup(ctx, "atlas", "edge-01", 1, true)
	if err != nil || cleaned.State != "cleaned" || cleaned.Applied {
		t.Fatalf("cleaned=%+v err=%v", cleaned, err)
	}
	if _, err := value.ReportScenarioCleanup(ctx, "atlas", "edge-01", 1, true); err != ErrScenarioCleanupInvalid {
		t.Fatalf("duplicate cleanup report err=%v", err)
	}
	// Listing must work with just one connection and a consistent lifecycle snapshot.
	value.DB.SetMaxOpenConns(1)
	readCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	history, err := value.ScenarioAssignments(readCtx, "")
	if err != nil || len(history) != 1 || history[0].State != "cleaned" || history[0].StateAt != cleaned.StateAt || history[0].Applied {
		t.Fatalf("cleanup listing=%+v err=%v", history, err)
	}
	updated, err := value.AssignScenarioDesired(ctx, "atlas", "edge-01", 2, strings.Repeat("b", 64), cleaned.Version)
	if err != nil || updated.State != "active" {
		t.Fatalf("reassigned=%+v err=%v", updated, err)
	}
	items, err := value.ScenarioAssignments(ctx, "atlas")
	if err != nil || len(items) != 1 || items[0].State != "active" {
		t.Fatalf("listing=%+v err=%v", items, err)
	}
}
