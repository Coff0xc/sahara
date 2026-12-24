package defenselab

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func newTestWorkspace(t *testing.T) (string, *Workspace) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "workspace # %2F 中文.db")
	if err := CreateWorkspace(t.Context(), path, frozenCase(t), nil); err != nil {
		t.Fatal(err)
	}
	workspace, err := OpenWorkspace(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = workspace.Close() })
	return path, workspace
}

func TestWorkspaceRejectsForeignDatabaseAndChangedCheckpoint(t *testing.T) {
	path, workspace := newTestWorkspace(t)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := CreateWorkspace(t.Context(), path, frozenCase(t), nil); !os.IsExist(err) {
		t.Fatalf("existing workspace overwritten or unexpected error: %v", err)
	}
	preserved, err := os.ReadFile(path)
	if err != nil || string(preserved) != string(raw) {
		t.Fatalf("workspace file changed after duplicate creation: %v", err)
	}
	if _, err := workspace.db.ExecContext(t.Context(), "UPDATE lab_checkpoint SET snapshot='{}'"); err != nil {
		t.Fatal(err)
	}
	if reopened, err := OpenWorkspace(t.Context(), path); err == nil {
		_ = reopened.Close()
		t.Fatal("altered frozen checkpoint accepted")
	} else if !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatal(err)
	}

	foreign := filepath.Join(t.TempDir(), "different.db")
	db, err := openLabDB(foreign)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE unrelated (name TEXT)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if opened, err := OpenWorkspace(t.Context(), foreign); err == nil {
		_ = opened.Close()
		t.Fatal("foreign SQLite file accepted")
	}
}

func TestWorkspaceBatchFailureAndConcurrentGeneration(t *testing.T) {
	path, workspace := newTestWorkspace(t)
	const branch = "access-control"
	ctx := t.Context()
	change := BranchChange{Name: branch, Action: "resume", ExpectedGeneration: 1}
	if _, err := workspace.Change(ctx, change); err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.db.ExecContext(ctx, `
CREATE TRIGGER abort_second BEFORE INSERT ON world_receipts
WHEN NEW.branch='access-control' AND NEW.sequence=1
BEGIN SELECT RAISE(ABORT, 'synthetic batch interruption'); END;`); err != nil {
		t.Fatal(err)
	}
	change = BranchChange{Name: branch, Action: "step", ExpectedGeneration: 2, Steps: 3}
	if _, err := workspace.Change(ctx, change); err == nil {
		t.Fatal("interrupted batch succeeded")
	}
	status, err := workspace.Observe(ctx, branch)
	if err != nil || status.Branches[0].Cursor != 0 || status.Branches[0].Generation != 2 || len(status.Receipts) != 0 {
		t.Fatalf("partial work was committed: %+v, %v", status, err)
	}
	if _, err := workspace.db.ExecContext(ctx, "DROP TRIGGER abort_second"); err != nil {
		t.Fatal(err)
	}
	other, err := OpenWorkspace(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var group sync.WaitGroup
	errorsSeen := make(chan error, 2)
	start := make(chan struct{})
	for _, handle := range []*Workspace{workspace, other} {
		group.Go(func() {
			<-start
			_, err := handle.Change(ctx, change)
			errorsSeen <- err
		})
	}
	close(start)
	group.Wait()
	close(errorsSeen)
	var committed, stale int
	for err := range errorsSeen {
		switch {
		case err == nil:
			committed++
		case strings.Contains(err.Error(), "generation changed"):
			stale++
		default:
			t.Fatal(err)
		}
	}
	if committed != 1 || stale != 1 {
		t.Fatalf("concurrent writes: %d committed, %d stale", committed, stale)
	}
	status, err = workspace.Observe(ctx, branch)
	if err != nil || status.Branches[0].Cursor != 3 || status.Branches[0].Generation != 3 || len(status.Receipts) != 3 {
		t.Fatalf("incorrect committed cursor or receipts: %+v, %v", status, err)
	}
}

func TestLegacyWorkspacePreservesReadbackAndSyntheticExecution(t *testing.T) {
	ctx := t.Context()
	input := frozenCase(t)
	raw, err := os.ReadFile("../../eval/defense-lab/approval-history.json")
	if err != nil {
		t.Fatal(err)
	}
	var source HistoryInput
	if err := json.Unmarshal(raw, &source); err != nil {
		t.Fatal(err)
	}
	history, err := ReplayHistory(source)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		history *HistoryReport
		basis   string
	}{
		{name: "linked", history: &history, basis: "legacy_revision_only"},
		{name: "synthetic", basis: "synthetic"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "old.db")
			if err := CreateWorkspace(ctx, path, input, tc.history); err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(frozenCheckpoint{Input: input, History: tc.history})
			if err != nil {
				t.Fatal(err)
			}
			db, err := openWorkspaceDB(path)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.ExecContext(ctx, "UPDATE lab_checkpoint SET snapshot=?, sha256=?; PRAGMA user_version=1", raw, hashCheckpoint(raw))
			if err = errors.Join(err, db.Close()); err != nil {
				t.Fatal(err)
			}
			old, err := OpenWorkspace(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			defer old.Close()
			status, err := old.Observe(ctx, "original")
			if err != nil || status.Version != 1 || status.HistoryBasis != tc.basis {
				t.Fatalf("legacy readback = %+v, %v", status, err)
			}
			_, err = old.Change(ctx, BranchChange{Name: "original", Action: "resume", ExpectedGeneration: 1})
			if tc.history == nil && err != nil {
				t.Fatal(err)
			}
			if tc.history != nil && (err == nil || !strings.Contains(err.Error(), "read-only")) {
				t.Fatalf("legacy history execution was not blocked: %v", err)
			}
		})
	}
}
