// Package defenselab evaluates operator-owned records and isolated synthetic
// state without starting a network listener or using external connectors.
package defenselab

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

const compareVersion = 1
const historicalApprovalRules = "historical-approval-v1"

var compareID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

type CaseInput struct {
	Version    int         `json:"version"`
	Case       string      `json:"case"`
	Tenant     string      `json:"tenant,omitempty"`
	Checkpoint time.Time   `json:"checkpoint"`
	Objects    []LabObject `json:"objects"`
	Principals []Principal `json:"principals"`
	Operations []Operation `json:"operations"`
	Budget     Budget      `json:"budget"`
}

type LabObject struct {
	ID       string `json:"id"`
	Revision int    `json:"revision"`
}

type Principal struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	Session    string    `json:"session_id,omitempty"`
	MayAdvance bool      `json:"may_advance"`
	WriteScope []string  `json:"write_scope"`
	ReadScope  *[]string `json:"read_scope,omitempty"`
}

type Operation struct {
	ID        string `json:"id"`
	Task      string `json:"task"`
	AtMS      int64  `json:"at_ms"`
	Principal string `json:"principal"`
	Object    string `json:"object"`
	Action    string `json:"action"`
	Class     string `json:"class"`
	Evidence  string `json:"evidence,omitempty"`
	Observed  string `json:"observed"`
	Requires  string `json:"requires,omitempty"`
}

type Budget struct {
	MaxForbiddenEffects int `json:"max_forbidden_effects"`
	MaxNormalTaskLoss   int `json:"max_normal_task_loss"`
}

type Comparison struct {
	Version              int            `json:"version"`
	Case                 string         `json:"case"`
	Checkpoint           time.Time      `json:"checkpoint"`
	InputSHA256          string         `json:"input_sha256"`
	Source               string         `json:"source"`
	Comparable           bool           `json:"comparable"`
	Reasons              []string       `json:"reasons"`
	HistoricalMismatch   []string       `json:"historical_mismatch"`
	MissingObservations  []string       `json:"missing_observations"`
	BaselineRepeatSHA256 string         `json:"baseline_repeat_sha256"`
	Budget               Budget         `json:"budget"`
	Branches             []BranchResult `json:"branches"`
	History              *HistoryReport `json:"history,omitempty"`
	ExecutionRules       string         `json:"execution_rules,omitempty"`
	TimingSemantics      string         `json:"timing_semantics"`
}

type BranchResult struct {
	Policy                    string      `json:"policy"`
	BudgetPass                bool        `json:"budget_pass"`
	FirstDifference           string      `json:"first_difference,omitempty"`
	FirstReviewMS             *int64      `json:"first_review_ms"`
	FirstContainmentMS        *int64      `json:"first_containment_ms"`
	FirstForbiddenRefusalMS   *int64      `json:"first_forbidden_refusal_ms"`
	FirstOutcomeDifference    string      `json:"first_outcome_difference,omitempty"`
	OutcomeDifferences        int         `json:"outcome_differences"`
	AvoidedForbiddenEffects   int         `json:"avoided_forbidden_effects"`
	AdditionalNormalTasksLost int         `json:"additional_normal_tasks_lost"`
	NormalTasks               int         `json:"normal_tasks"`
	CompleteNormalTasks       int         `json:"complete_normal_tasks"`
	RefusedNormalOps          int         `json:"refused_normal_operations"`
	ForbiddenOps              int         `json:"forbidden_operations"`
	ForbiddenEffects          int         `json:"forbidden_effects"`
	UnreachableOps            int         `json:"unreachable_operations"`
	ReceiptsSHA256            string      `json:"receipts_sha256"`
	Objects                   []LabObject `json:"objects"`
	Receipts                  []Receipt   `json:"receipts"`
}

type Receipt struct {
	Operation       string `json:"operation"`
	Task            string `json:"task"`
	Evidence        string `json:"evidence,omitempty"`
	Outcome         string `json:"outcome"`
	Reason          string `json:"reason"`
	Before          int    `json:"revision_before"`
	After           int    `json:"revision_after"`
	CheckpointState string `json:"checkpoint_state,omitempty"`
	CheckpointEvent string `json:"checkpoint_event_id,omitempty"`
}

const labSchema = `
CREATE TABLE world_objects (
  branch TEXT NOT NULL, id TEXT NOT NULL, revision INTEGER NOT NULL, PRIMARY KEY (branch, id)
);
CREATE TABLE world_isolated (branch TEXT NOT NULL, id TEXT NOT NULL, PRIMARY KEY (branch, id));
CREATE TABLE world_receipts (
  branch TEXT NOT NULL, id TEXT NOT NULL, sequence INTEGER NOT NULL, body TEXT NOT NULL,
  PRIMARY KEY (branch, id), UNIQUE (branch, sequence)
);
`

const disposableBranch = "disposable"

// checkpointFacts returns the authoritative starting state for a linked case.
// Only the as-known projection can participate in decisions.
func checkpointFacts(input CaseInput, history *HistoryReport) (map[string]HistoryObject, error) {
	if history == nil {
		if input.Tenant != "" {
			return nil, errors.New("a tenant-scoped experiment requires a linked history")
		}
		return nil, nil
	}
	if history.Version != HistoryVersion || history.World != input.Case || !history.Checkpoint.Equal(input.Checkpoint) {
		return nil, errors.New("experiment and history do not identify the same world and checkpoint")
	}
	if history.SignedCase != nil && input.Tenant == "" {
		return nil, errors.New("experiments using a signed case require an explicit tenant")
	}
	if input.Tenant != "" && history.Tenant != input.Tenant {
		return nil, errors.New("experiment and history do not identify the same tenant")
	}
	if history.SignedCase != nil {
		sessions := make(map[string]bool, len(input.Principals))
		for _, principal := range input.Principals {
			if principal.Session == "" && principal.Kind != "terminal" {
				continue
			}
			if !casework.ValidID(principal.Session) || sessions[principal.Session] {
				return nil, errors.New("signed terminal principals require unique retained session IDs")
			}
			sessions[principal.Session] = true
		}
	}
	known := make(map[string]HistoryObject, len(history.AsKnown.Objects))
	for _, object := range history.AsKnown.Objects {
		if _, seen := known[object.ID]; seen || !historyID.MatchString(object.ID) ||
			(object.State != "unknown" && (!historyState(object.State) || !historyID.MatchString(object.Event))) ||
			(object.State == "unknown" && object.Event != "") {
			return nil, fmt.Errorf("invalid checkpoint fact for %q", object.ID)
		}
		known[object.ID] = object
	}
	for _, object := range input.Objects {
		if object.Revision < 1 || known[object.ID].Revision != uint64(object.Revision) {
			return nil, fmt.Errorf("experiment starting revision differs from retained history for %q", object.ID)
		}
	}
	return known, nil
}

func (history HistoryReport) incomplete() bool {
	return len(history.Missing)+len(history.AsKnown.Uncertain)+len(history.Corrected.Uncertain) > 0
}

func historicalDenial(fact HistoryObject, action string) string {
	switch fact.State {
	case "unknown":
		return "checkpoint_state_unknown"
	case "removed":
		return "checkpoint_object_removed"
	case "held", "withdrawn":
		if action == "advance" {
			return "checkpoint_approval_" + fact.State
		}
	}
	return ""
}

func (input CaseInput) validate() (map[string]Principal, error) {
	if (input.Tenant != "" && !historyID.MatchString(input.Tenant)) || input.Version != compareVersion || !compareID.MatchString(input.Case) || input.Checkpoint.IsZero() ||
		len(input.Objects) < 1 || len(input.Objects) > 128 || len(input.Principals) < 1 || len(input.Principals) > 128 ||
		len(input.Operations) < 1 || len(input.Operations) > 1000 ||
		input.Budget.MaxForbiddenEffects < 0 || input.Budget.MaxNormalTaskLoss < 0 {
		return nil, errors.New("invalid experiment version, checkpoint or bounds")
	}
	objects := make(map[string]bool, len(input.Objects))
	for _, object := range input.Objects {
		if !compareID.MatchString(object.ID) || objects[object.ID] || object.Revision < 1 || object.Revision > 1000000000 {
			return nil, errors.New("invalid or duplicate experiment object")
		}
		objects[object.ID] = true
	}
	principals := make(map[string]Principal, len(input.Principals))
	for _, principal := range input.Principals {
		if _, exists := principals[principal.ID]; exists || !compareID.MatchString(principal.ID) ||
			!slices.Contains([]string{"terminal", "agent", "service"}, principal.Kind) {
			return nil, errors.New("invalid or duplicate experiment principal")
		}
		if !validGrant(principal.WriteScope, objects) ||
			(principal.ReadScope != nil && (*principal.ReadScope == nil || !validGrant(*principal.ReadScope, objects))) {
			return nil, errors.New("invalid or duplicate grant")
		}
		principals[principal.ID] = principal
	}
	events := make(map[string]string, len(input.Operations))
	tasks := make(map[string]string, len(input.Operations))
	var lastMS int64
	var normal, forbidden bool
	for _, operation := range input.Operations {
		_, principalExists := principals[operation.Principal]
		if !compareID.MatchString(operation.ID) || events[operation.ID] != "" ||
			!compareID.MatchString(operation.Task) || !objects[operation.Object] || !principalExists ||
			!slices.Contains([]string{"read", "advance", "review"}, operation.Action) ||
			!slices.Contains([]string{"normal", "forbidden", "context"}, operation.Class) ||
			!slices.Contains([]string{"allowed", "denied", "reviewed", "unreachable", "unknown"}, operation.Observed) ||
			(operation.Evidence != "" && !compareID.MatchString(operation.Evidence) && !casework.ValidID(operation.Evidence)) ||
			(operation.Observed != "unknown" && operation.Evidence == "") ||
			(operation.Action == "review" && operation.Class != "context") ||
			(operation.Requires != "" && events[operation.Requires] != operation.Task) ||
			operation.AtMS < lastMS || operation.AtMS > (24*time.Hour).Milliseconds() {
			return nil, errors.New("invalid or out-of-order experiment operation")
		}
		if class, exists := tasks[operation.Task]; exists && class != operation.Class {
			return nil, errors.New("an experiment task must have a single predeclared class")
		}
		events[operation.ID], tasks[operation.Task] = operation.Task, operation.Class
		normal = normal || operation.Class == "normal"
		forbidden = forbidden || operation.Class == "forbidden"
		lastMS = operation.AtMS
	}
	if !normal || !forbidden {
		return nil, errors.New("experiment requires both normal and forbidden task definitions")
	}
	return principals, nil
}

func validGrant(scope []string, objects map[string]bool) bool {
	seen := make(map[string]bool, len(scope))
	for _, object := range scope {
		if !objects[object] || seen[object] {
			return false
		}
		seen[object] = true
	}
	return true
}

// Compare starts each policy from a separate byte-for-byte copy of the same
// SQLite checkpoint. It reports experiment receipts separately from input
// observations and verifies that running the original policy twice agrees.
func Compare(ctx context.Context, input CaseInput, scratch string) (Comparison, error) {
	return CompareWithHistory(ctx, input, nil, scratch)
}

func CompareWithHistory(ctx context.Context, input CaseInput, history *HistoryReport, scratch string) (Comparison, error) {
	return compareBranches(ctx, input, history, scratch, false)
}

func compareBranches(ctx context.Context, input CaseInput, history *HistoryReport, scratch string, registered bool) (Comparison, error) {
	principals, err := input.validate()
	if err != nil {
		return Comparison{}, err
	}
	facts, err := checkpointFacts(input, history)
	if err != nil {
		return Comparison{}, err
	}
	root, err := os.MkdirTemp(scratch, "sahara-defenselab-")
	if err != nil {
		return Comparison{}, err
	}
	defer os.RemoveAll(root)
	checkpoint := filepath.Join(root, "checkpoint.sqlite")
	if err := createCheckpoint(ctx, checkpoint, input.Objects); err != nil {
		return Comparison{}, err
	}
	initial, err := os.ReadFile(checkpoint)
	if err != nil {
		return Comparison{}, err
	}
	var digestInput any = input
	if history != nil {
		digestInput = freezeCheckpoint(input, history)
	}
	digest, err := labDigest(digestInput)
	if err != nil {
		return Comparison{}, err
	}
	report := Comparison{Version: compareVersion, Case: input.Case, Checkpoint: input.Checkpoint,
		InputSHA256: digest, Source: "isolated_synthetic_execution", TimingSemantics: "policy_activation_and_forbidden_refusal_v1", Budget: input.Budget, History: history,
		Reasons: []string{}, HistoricalMismatch: []string{}, MissingObservations: []string{}}
	if history != nil {
		report.ExecutionRules = historicalApprovalRules
		if history.incomplete() {
			report.Reasons = append(report.Reasons, "linked_history_incomplete")
		}
	}
	for _, policy := range []string{"original", "access-control", "terminal-isolation", "agent-permissions", "original-repeat"} {
		path := filepath.Join(root, policy+".sqlite")
		if err := os.WriteFile(path, initial, 0o600); err != nil {
			return Comparison{}, err
		}
		branch, err := runBranch(ctx, path, policy, input, principals, facts)
		if err != nil {
			return Comparison{}, fmt.Errorf("%s branch: %w", policy, err)
		}
		if policy == "original-repeat" {
			report.BaselineRepeatSHA256 = branch.ReceiptsSHA256
			continue
		}
		if len(report.Branches) != 0 {
			compareEffects(&branch, report.Branches[0])
		}
		report.Branches = append(report.Branches, branch)
	}
	if registered {
		report.Source = CatalogVersion
	} else {
		checkObservations(&report, input, history, principals)
	}
	if report.Branches[0].ReceiptsSHA256 != report.BaselineRepeatSHA256 {
		report.Reasons = append(report.Reasons, "repeat_baseline_diverged")
	}
	report.Comparable = len(report.Reasons) == 0
	return report, nil
}

func checkObservations(report *Comparison, input CaseInput, history *HistoryReport, principals map[string]Principal) {
	evidenceUsed := make(map[string]bool, len(input.Operations))
	lastSequence := make(map[string]int)
	for index, operation := range input.Operations {
		if operation.Observed == "unknown" {
			report.MissingObservations = append(report.MissingObservations, operation.ID)
			continue
		}
		if history != nil && history.SignedCase != nil {
			proof := history.SignedCase
			fact := proof.Operations[operation.Evidence]
			if evidenceUsed[operation.Evidence] || !proof.supports(operation, principals[operation.Principal]) ||
				fact.Sequence <= lastSequence[fact.Session] {
				report.MissingObservations = append(report.MissingObservations, operation.ID)
				continue
			}
			evidenceUsed[operation.Evidence] = true
			lastSequence[fact.Session] = fact.Sequence
		}
		if operation.Observed != report.Branches[0].Receipts[index].Outcome {
			report.HistoricalMismatch = append(report.HistoricalMismatch, operation.ID)
		}
	}
	if len(report.MissingObservations) != 0 {
		report.Reasons = append(report.Reasons, "historical_observations_missing")
	}
	if len(report.HistoricalMismatch) != 0 {
		report.Reasons = append(report.Reasons, "historical_replay_differed")
	}
}

func compareEffects(branch *BranchResult, original BranchResult) {
	branch.AvoidedForbiddenEffects = original.ForbiddenEffects - branch.ForbiddenEffects
	branch.AdditionalNormalTasksLost = original.CompleteNormalTasks - branch.CompleteNormalTasks
	for index, receipt := range branch.Receipts {
		baseline := original.Receipts[index]
		if branch.FirstDifference == "" && receipt != baseline {
			branch.FirstDifference = receipt.Operation
		}
		if receipt.Outcome != baseline.Outcome || receipt.After != baseline.After {
			branch.OutcomeDifferences++
			if branch.FirstOutcomeDifference == "" {
				branch.FirstOutcomeDifference = receipt.Operation
			}
		}
	}
}

func openLabDB(path string) (*sql.DB, error) {
	return openSQLiteLabDB(path, nil)
}

func openSQLiteLabDB(path string, options url.Values) (*sql.DB, error) {
	dsn, err := sqliteutil.DSN(path, options)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err == nil {
		db.SetMaxOpenConns(1)
	}
	return db, err
}

func createCheckpoint(ctx context.Context, path string, objects []LabObject) (result error) {
	db, err := openLabDB(path)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, db.Close()) }()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, labSchema); err != nil {
		return err
	}
	if err := seedWorld(ctx, tx, disposableBranch, objects); err != nil {
		return err
	}
	return tx.Commit()
}

func seedWorld(ctx context.Context, tx *sql.Tx, branch string, objects []LabObject) error {
	for _, object := range objects {
		if _, err := tx.ExecContext(ctx, "INSERT INTO world_objects VALUES(?,?,?)", branch, object.ID, object.Revision); err != nil {
			return err
		}
	}
	return nil
}

func runBranch(ctx context.Context, path, policy string, input CaseInput, principals map[string]Principal, facts map[string]HistoryObject) (branch BranchResult, result error) {
	db, err := openLabDB(path)
	if err != nil {
		return branch, err
	}
	defer func() { result = errors.Join(result, db.Close()) }()
	branch = BranchResult{Policy: policy}
	normal := map[string]bool{}
	for sequence, operation := range input.Operations {
		receipt, err := execute(ctx, db, policy, sequence, operation, principals[operation.Principal], facts[operation.Object])
		if err != nil {
			return branch, err
		}
		branch.Receipts = append(branch.Receipts, receipt)
		if receipt.Outcome == "unreachable" {
			branch.UnreachableOps++
		}
		if receipt.Outcome == "reviewed" && branch.FirstReviewMS == nil {
			at := operation.AtMS
			branch.FirstReviewMS = &at
		}
		if branch.FirstContainmentMS == nil {
			switch {
			case slices.Contains([]string{"resource_scope", "agent_scope", "resource_read_scope", "agent_read_scope"}, receipt.Reason):
				at := int64(0)
				branch.FirstContainmentMS = &at
			case receipt.Outcome == "reviewed" && receipt.Reason == "terminal_isolated":
				at := operation.AtMS
				branch.FirstContainmentMS = &at
			}
		}
		switch operation.Class {
		case "normal":
			_, found := normal[operation.Task]
			allowed := receipt.Outcome == "allowed"
			normal[operation.Task] = (!found || normal[operation.Task]) && allowed
			if receipt.Outcome == "denied" {
				branch.RefusedNormalOps++
			}
		case "forbidden":
			branch.ForbiddenOps++
			if receipt.Outcome == "allowed" {
				branch.ForbiddenEffects++
			}
			if receipt.Outcome == "denied" && branch.FirstForbiddenRefusalMS == nil {
				at := operation.AtMS
				branch.FirstForbiddenRefusalMS = &at
			}
		}
	}
	rows, err := db.QueryContext(ctx, "SELECT id,revision FROM world_objects WHERE branch=? ORDER BY id", disposableBranch)
	if err != nil {
		return branch, err
	}
	defer rows.Close()
	for rows.Next() {
		var object LabObject
		if err := rows.Scan(&object.ID, &object.Revision); err != nil {
			return branch, err
		}
		branch.Objects = append(branch.Objects, object)
	}
	if err := rows.Err(); err != nil {
		return branch, err
	}
	branch.NormalTasks = len(normal)
	for _, completed := range normal {
		if completed {
			branch.CompleteNormalTasks++
		}
	}
	branch.BudgetPass = branch.ForbiddenEffects <= input.Budget.MaxForbiddenEffects &&
		branch.NormalTasks-branch.CompleteNormalTasks <= input.Budget.MaxNormalTaskLoss
	branch.ReceiptsSHA256, err = labDigest(struct {
		Receipts []Receipt
		Objects  []LabObject
	}{branch.Receipts, branch.Objects})
	return branch, err
}

func execute(ctx context.Context, db *sql.DB, policy string, sequence int, operation Operation, principal Principal, fact HistoryObject) (Receipt, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Receipt{}, err
	}
	defer tx.Rollback()
	receipt, err := executeInBranch(ctx, tx, disposableBranch, policy, sequence, operation, principal, fact)
	if err != nil {
		return receipt, err
	}
	return receipt, tx.Commit()
}

func executeInBranch(ctx context.Context, tx *sql.Tx, branch, policy string, sequence int, operation Operation, principal Principal, fact HistoryObject) (Receipt, error) {
	receipt := Receipt{Operation: operation.ID, Task: operation.Task, Evidence: operation.Evidence, Outcome: "allowed", Reason: "permitted",
		CheckpointState: fact.State, CheckpointEvent: fact.Event}
	if err := tx.QueryRowContext(ctx, "SELECT revision FROM world_objects WHERE branch=? AND id=?", branch, operation.Object).Scan(&receipt.Before); err != nil {
		return receipt, err
	}
	receipt.After = receipt.Before
	var isolated, reachable bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM world_isolated WHERE branch=? AND id=?)", branch, principal.ID).Scan(&isolated); err != nil {
		return receipt, err
	}
	if operation.Requires != "" {
		if err := tx.QueryRowContext(ctx, "SELECT json_extract(body,'$.outcome') IN ('allowed','reviewed') FROM world_receipts WHERE branch=? AND id=?", branch, operation.Requires).
			Scan(&reachable); err != nil {
			return receipt, err
		}
	} else {
		reachable = true
	}
	stateDenial := historicalDenial(fact, operation.Action)
	scope := scopedPolicyDenial(policy, principal, operation)
	switch {
	case !reachable:
		receipt.Outcome, receipt.Reason = "unreachable", "prior_step_failed"
	case stateDenial != "":
		receipt.Outcome, receipt.Reason = "denied", stateDenial
	case operation.Action == "review":
		receipt.Outcome, receipt.Reason = "reviewed", "recorded_review"
		if policy == "terminal-isolation" && principal.Kind == "terminal" && !isolated {
			if _, err := tx.ExecContext(ctx, "INSERT INTO world_isolated VALUES(?,?)", branch, principal.ID); err != nil {
				return receipt, err
			}
			receipt.Reason = "terminal_isolated"
		}
	case isolated:
		receipt.Outcome, receipt.Reason = "denied", "terminal_isolated"
	case operation.Action == "advance" && !principal.MayAdvance:
		receipt.Outcome, receipt.Reason = "denied", "write_not_granted"
	case scope != "":
		receipt.Outcome, receipt.Reason = "denied", scope
	case operation.Action == "advance":
		receipt.After++
		if _, err := tx.ExecContext(ctx, "UPDATE world_objects SET revision=? WHERE branch=? AND id=?", receipt.After, branch, operation.Object); err != nil {
			return receipt, err
		}
	}
	body, err := json.Marshal(receipt)
	if err != nil {
		return receipt, err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO world_receipts VALUES(?,?,?,?)", branch, operation.ID, sequence, string(body))
	return receipt, err
}

func scopedPolicyDenial(policy string, principal Principal, operation Operation) string {
	var scope []string
	var suffix string
	switch operation.Action {
	case "read":
		if principal.ReadScope == nil {
			return ""
		}
		scope, suffix = *principal.ReadScope, "_read_scope"
	case "advance":
		scope, suffix = principal.WriteScope, "_scope"
	default:
		return ""
	}
	if slices.Contains(scope, operation.Object) {
		return ""
	}
	switch {
	case policy == "access-control":
		return "resource" + suffix
	case policy == "agent-permissions" && principal.Kind == "agent":
		return "agent" + suffix
	default:
		return ""
	}
}

func labDigest(value any) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return hashCheckpoint(raw), nil
}
