package defenselab

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
)

const (
	workspaceVersion = 2
	workspaceAppID   = 0x53484c42 // SHLB
	maxBranches      = 32
	maxTransitions   = 32768
	MaxStep          = 100
)

var initialPolicies = []string{"original", "access-control", "terminal-isolation", "agent-permissions"}

const workspaceSchema = `
CREATE TABLE lab_checkpoint (
  id INTEGER PRIMARY KEY CHECK (id=1), snapshot BLOB NOT NULL, sha256 TEXT NOT NULL
);
CREATE TABLE lab_branches (
  name TEXT PRIMARY KEY, policy TEXT NOT NULL, parent TEXT NOT NULL, parent_generation INTEGER NOT NULL,
  generation INTEGER NOT NULL CHECK (generation>0), cursor INTEGER NOT NULL CHECK (cursor>=0),
  state TEXT NOT NULL CHECK (state IN ('paused','running','complete','deleted'))
);
CREATE TABLE lab_transitions (
  branch TEXT NOT NULL REFERENCES lab_branches(name), generation INTEGER NOT NULL,
  action TEXT NOT NULL, cursor INTEGER NOT NULL, state TEXT NOT NULL, PRIMARY KEY (branch,generation)
);
`

type frozenCheckpoint struct {
	Input   CaseInput      `json:"input"`
	History *HistoryReport `json:"history,omitempty"`
	Rules   string         `json:"rules,omitempty"`
}

func freezeCheckpoint(input CaseInput, history *HistoryReport) frozenCheckpoint {
	snapshot := frozenCheckpoint{Input: input, History: history}
	if history != nil {
		snapshot.Rules = historicalApprovalRules
	}
	return snapshot
}

type Workspace struct {
	db         *sql.DB
	snapshot   frozenCheckpoint
	digest     string
	principals map[string]Principal
	facts      map[string]HistoryObject
	version    int
}

type BranchStatus struct {
	Name             string `json:"name"`
	Policy           string `json:"policy"`
	Parent           string `json:"parent,omitempty"`
	ParentGeneration int    `json:"parent_generation,omitempty"`
	Generation       int    `json:"generation"`
	Cursor           int    `json:"cursor"`
	State            string `json:"state"`
}

type BranchTransition struct {
	Generation int    `json:"generation"`
	Action     string `json:"action"`
	Cursor     int    `json:"cursor"`
	State      string `json:"state"`
}

type WorkspaceReport struct {
	Version          int                `json:"version"`
	Case             string             `json:"case"`
	CheckpointSHA256 string             `json:"checkpoint_sha256"`
	OperationCount   int                `json:"operation_count"`
	HistoryBasis     string             `json:"history_basis"`
	Branches         []BranchStatus     `json:"branches"`
	Objects          []LabObject        `json:"objects,omitempty"`
	Receipts         []Receipt          `json:"receipts,omitempty"`
	Transitions      []BranchTransition `json:"transitions,omitempty"`
}

type BranchChange struct {
	Action             string
	Name               string
	NewName            string
	ExpectedGeneration int
	Steps              int
}

func hashCheckpoint(raw []byte) string {
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

// CreateWorkspace commits the complete seed and four independent branches
// before publishing a new file at the operator's chosen path.
func CreateWorkspace(ctx context.Context, path string, input CaseInput, history *HistoryReport) error {
	if _, err := input.validate(); err != nil {
		return err
	}
	if _, err := checkpointFacts(input, history); err != nil {
		return err
	}
	if path == "" {
		return errors.New("database path is required")
	}
	raw, err := json.Marshal(freezeCheckpoint(input, history))
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".sahara-workspace-")
	if err != nil {
		return err
	}
	stage := file.Name()
	defer os.Remove(stage)
	if err := file.Close(); err != nil {
		return err
	}
	db, err := openWorkspaceDB(stage)
	if err != nil {
		return err
	}
	err = initWorkspace(ctx, db, raw, input)
	if err = errors.Join(err, db.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Stage and destination share a filesystem. Link fails if another
	// writer already published the name.
	return os.Link(stage, path)
}

func initWorkspace(ctx context.Context, db *sql.DB, raw []byte, input CaseInput) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	schema := fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=%d;", workspaceAppID, workspaceVersion)
	if _, err := tx.ExecContext(ctx, schema+labSchema+workspaceSchema); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO lab_checkpoint VALUES(1,?,?)", raw, hashCheckpoint(raw)); err != nil {
		return err
	}
	for _, policy := range initialPolicies {
		branch := BranchStatus{Name: policy, Policy: policy, Generation: 1, State: "paused"}
		if err := insertBranch(ctx, tx, branch, "init"); err != nil {
			return err
		}
		if err := seedWorld(ctx, tx, branch.Name, input.Objects); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func openWorkspaceDB(path string) (*sql.DB, error) {
	opts := url.Values{
		"mode":    {"rw"},
		"_txlock": {"immediate"},
		"_pragma": {"busy_timeout(5000)", "foreign_keys(1)", "synchronous(FULL)"},
	}
	return openSQLiteLabDB(path, opts)
}

func OpenWorkspace(ctx context.Context, path string) (*Workspace, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("workspace must be a regular SQLite file")
	}
	db, err := openWorkspaceDB(path)
	if err != nil {
		return nil, err
	}
	workspace, err := loadWorkspace(ctx, db)
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return workspace, nil
}

func loadWorkspace(ctx context.Context, db *sql.DB) (*Workspace, error) {
	var appID, version int
	if err := db.QueryRowContext(ctx, "SELECT application_id,user_version FROM pragma_application_id(),pragma_user_version()").Scan(&appID, &version); err != nil {
		return nil, err
	}
	if appID != workspaceAppID || (version != 1 && version != workspaceVersion) {
		return nil, errors.New("unsupported defense workspace database")
	}
	var raw []byte
	workspace := &Workspace{db: db, version: version}
	if err := db.QueryRowContext(ctx, "SELECT snapshot,sha256 FROM lab_checkpoint WHERE id=1").Scan(&raw, &workspace.digest); err != nil {
		return nil, err
	}
	if hashCheckpoint(raw) != workspace.digest {
		return nil, errors.New("workspace checkpoint digest mismatch")
	}
	if err := json.Unmarshal(raw, &workspace.snapshot); err != nil {
		return nil, err
	}
	principals, err := workspace.snapshot.Input.validate()
	if err != nil {
		return nil, err
	}
	expectedRules := ""
	if version >= 2 && workspace.snapshot.History != nil {
		expectedRules = historicalApprovalRules
	}
	if workspace.snapshot.Rules != expectedRules {
		return nil, errors.New("workspace checkpoint has incompatible execution rules")
	}
	facts, err := checkpointFacts(workspace.snapshot.Input, workspace.snapshot.History)
	if err != nil {
		return nil, err
	}
	workspace.principals, workspace.facts = principals, facts
	return workspace, nil
}

func (workspace *Workspace) Close() error {
	return workspace.db.Close()
}

func insertBranch(ctx context.Context, tx *sql.Tx, branch BranchStatus, action string) error {
	if _, err := tx.ExecContext(ctx, "INSERT INTO lab_branches VALUES(?,?,?,?,?,?,?)",
		branch.Name, branch.Policy, branch.Parent, branch.ParentGeneration, branch.Generation, branch.Cursor, branch.State); err != nil {
		return err
	}
	return recordTransition(ctx, tx, branch, action)
}

func recordTransition(ctx context.Context, tx *sql.Tx, branch BranchStatus, action string) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO lab_transitions VALUES(?,?,?,?,?)",
		branch.Name, branch.Generation, action, branch.Cursor, branch.State)
	return err
}

const branchColumns = "name,policy,parent,parent_generation,generation,cursor,state"

type sqlScanner interface {
	Scan(...any) error
}

func scanBranch(source sqlScanner) (branch BranchStatus, err error) {
	err = source.Scan(&branch.Name, &branch.Policy, &branch.Parent, &branch.ParentGeneration,
		&branch.Generation, &branch.Cursor, &branch.State)
	return branch, err
}

func (workspace *Workspace) Observe(ctx context.Context, name string) (WorkspaceReport, error) {
	report := WorkspaceReport{Version: workspace.version, Case: workspace.snapshot.Input.Case,
		CheckpointSHA256: workspace.digest, OperationCount: len(workspace.snapshot.Input.Operations),
		HistoryBasis: "synthetic", Branches: []BranchStatus{}}
	if history := workspace.snapshot.History; history != nil {
		report.HistoryBasis = "as_known"
		if history.incomplete() {
			report.HistoryBasis = "as_known_with_gaps"
		}
		if workspace.version == 1 {
			report.HistoryBasis = "legacy_revision_only"
		}
	}
	tx, err := workspace.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	if name != "" {
		branch, err := selectBranch(ctx, tx, name)
		if err != nil {
			return report, err
		}
		report.Branches = append(report.Branches, branch)
		if err := inspectBranch(ctx, tx, name, &report); err != nil {
			return report, err
		}
		return report, tx.Commit()
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+branchColumns+" FROM lab_branches ORDER BY name")
	if err != nil {
		return report, err
	}
	defer rows.Close()
	for rows.Next() {
		branch, err := scanBranch(rows)
		if err != nil {
			return report, err
		}
		report.Branches = append(report.Branches, branch)
	}
	if err := rows.Err(); err != nil {
		return report, err
	}
	return report, tx.Commit()
}

func selectBranch(ctx context.Context, tx *sql.Tx, name string) (BranchStatus, error) {
	branch, err := scanBranch(tx.QueryRowContext(ctx, "SELECT "+branchColumns+" FROM lab_branches WHERE name=?", name))
	if errors.Is(err, sql.ErrNoRows) {
		return branch, errors.New("workspace branch does not exist")
	}
	return branch, err
}

func inspectBranch(ctx context.Context, tx *sql.Tx, name string, report *WorkspaceReport) error {
	objects, err := tx.QueryContext(ctx, "SELECT id,revision FROM world_objects WHERE branch=? ORDER BY id", name)
	if err != nil {
		return err
	}
	defer objects.Close()
	for objects.Next() {
		var object LabObject
		if err := objects.Scan(&object.ID, &object.Revision); err != nil {
			return err
		}
		report.Objects = append(report.Objects, object)
	}
	if err := objects.Err(); err != nil {
		return err
	}
	receipts, err := tx.QueryContext(ctx, "SELECT body FROM world_receipts WHERE branch=? ORDER BY sequence", name)
	if err != nil {
		return err
	}
	defer receipts.Close()
	for receipts.Next() {
		var body []byte
		if err := receipts.Scan(&body); err != nil {
			return err
		}
		var receipt Receipt
		if err := json.Unmarshal(body, &receipt); err != nil {
			return err
		}
		report.Receipts = append(report.Receipts, receipt)
	}
	if err := receipts.Err(); err != nil {
		return err
	}
	if len(report.Receipts) != report.Branches[0].Cursor {
		return errors.New("branch cursor and stored receipts disagree")
	}
	transitions, err := tx.QueryContext(ctx, "SELECT generation,action,cursor,state FROM lab_transitions WHERE branch=? ORDER BY generation", name)
	if err != nil {
		return err
	}
	defer transitions.Close()
	for transitions.Next() {
		var entry BranchTransition
		if err := transitions.Scan(&entry.Generation, &entry.Action, &entry.Cursor, &entry.State); err != nil {
			return err
		}
		report.Transitions = append(report.Transitions, entry)
	}
	return transitions.Err()
}

func (workspace *Workspace) Change(ctx context.Context, request BranchChange) (BranchStatus, error) {
	if workspace.version == 1 && workspace.snapshot.History != nil {
		return BranchStatus{}, errors.New("legacy historical workspace is read-only; initialize a new workspace from the original inputs")
	}
	if !compareID.MatchString(request.Name) || request.ExpectedGeneration < 1 {
		return BranchStatus{}, errors.New("branch name and positive expected generation are required")
	}
	tx, err := workspace.db.BeginTx(ctx, nil)
	if err != nil {
		return BranchStatus{}, err
	}
	defer tx.Rollback()
	branch, err := selectBranch(ctx, tx, request.Name)
	if err != nil {
		return branch, err
	}
	if branch.Generation != request.ExpectedGeneration {
		return branch, fmt.Errorf("branch generation changed: current %d", branch.Generation)
	}
	if branch.State == "deleted" {
		return branch, errors.New("workspace branch was deleted")
	}
	var transitions int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM lab_transitions").Scan(&transitions); err != nil {
		return branch, err
	}
	if transitions >= maxTransitions {
		return branch, errors.New("workspace transition limit reached")
	}
	if request.Action == "clone" {
		clone, err := cloneBranch(ctx, tx, branch, request.NewName)
		if err != nil {
			return clone, err
		}
		return clone, tx.Commit()
	}
	if err := workspace.applyChange(ctx, tx, &branch, request); err != nil {
		return branch, err
	}
	branch.Generation++
	if _, err := tx.ExecContext(ctx, "UPDATE lab_branches SET generation=?, cursor=?, state=? WHERE name=?",
		branch.Generation, branch.Cursor, branch.State, branch.Name); err != nil {
		return branch, err
	}
	if err := recordTransition(ctx, tx, branch, request.Action); err != nil {
		return branch, err
	}
	return branch, tx.Commit()
}

func (workspace *Workspace) applyChange(ctx context.Context, tx *sql.Tx, branch *BranchStatus, request BranchChange) error {
	operations := workspace.snapshot.Input.Operations
	if branch.Cursor > len(operations) {
		return errors.New("branch cursor exceeds the frozen operation list")
	}
	switch request.Action {
	case "resume":
		if branch.State != "paused" || branch.Cursor == len(operations) {
			return errors.New("only a paused branch with outstanding operations can resume")
		}
		branch.State = "running"
	case "pause":
		if branch.State != "running" {
			return errors.New("only a running branch can pause")
		}
		branch.State = "paused"
	case "step":
		if branch.State != "running" || branch.Cursor == len(operations) || request.Steps < 1 || request.Steps > MaxStep {
			return errors.New("step requires a running branch and a valid operation count")
		}
		end := min(branch.Cursor+request.Steps, len(operations))
		for sequence := branch.Cursor; sequence < end; sequence++ {
			operation := operations[sequence]
			if _, err := executeInBranch(ctx, tx, branch.Name, branch.Policy, sequence, operation,
				workspace.principals[operation.Principal], workspace.facts[operation.Object]); err != nil {
				return err
			}
		}
		branch.Cursor = end
		if end == len(operations) {
			branch.State = "complete"
		}
	case "rollback", "delete":
		if branch.State == "running" {
			return errors.New("pause the running branch before rollback or deletion")
		}
		for _, statement := range []string{
			"DELETE FROM world_receipts WHERE branch=?",
			"DELETE FROM world_isolated WHERE branch=?",
			"DELETE FROM world_objects WHERE branch=?",
		} {
			if _, err := tx.ExecContext(ctx, statement, branch.Name); err != nil {
				return err
			}
		}
		branch.Cursor = 0
		branch.State = "deleted"
		if request.Action == "rollback" {
			branch.State = "paused"
			return seedWorld(ctx, tx, branch.Name, workspace.snapshot.Input.Objects)
		}
	default:
		return errors.New("unrecognized workspace branch action")
	}
	return nil
}

func cloneBranch(ctx context.Context, tx *sql.Tx, parent BranchStatus, name string) (BranchStatus, error) {
	if !compareID.MatchString(name) {
		return BranchStatus{}, errors.New("valid clone branch name is required")
	}
	var branches int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM lab_branches").Scan(&branches); err != nil {
		return BranchStatus{}, err
	}
	if branches >= maxBranches {
		return BranchStatus{}, errors.New("workspace branch limit reached")
	}
	var existing bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM lab_branches WHERE name=?)", name).Scan(&existing); err != nil {
		return BranchStatus{}, err
	}
	if existing {
		return BranchStatus{}, errors.New("clone branch name has already been used")
	}
	clone := BranchStatus{Name: name, Policy: parent.Policy, Parent: parent.Name,
		ParentGeneration: parent.Generation, Generation: 1, Cursor: parent.Cursor, State: "paused"}
	if parent.State == "complete" {
		clone.State = "complete"
	}
	if err := insertBranch(ctx, tx, clone, "clone"); err != nil {
		return clone, err
	}
	for _, statement := range []string{
		"INSERT INTO world_objects SELECT ?,id,revision FROM world_objects WHERE branch=?",
		"INSERT INTO world_isolated SELECT ?,id FROM world_isolated WHERE branch=?",
		"INSERT INTO world_receipts SELECT ?,id,sequence,body FROM world_receipts WHERE branch=?",
	} {
		if _, err := tx.ExecContext(ctx, statement, name, parent.Name); err != nil {
			return clone, err
		}
	}
	return clone, nil
}
