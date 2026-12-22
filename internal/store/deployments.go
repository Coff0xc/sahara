package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
	"time"
)

var scenarioIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

var (
	ErrScenarioAssignmentConflict = errors.New("scenario assignment version conflict")
	ErrScenarioAssignmentMissing  = errors.New("scenario assignment missing")
	ErrScenarioAssignmentInvalid  = errors.New("invalid scenario assignment")
	ErrScenarioAssignmentRevoked  = errors.New("scenario assignment is revoked")
	ErrScenarioCleanupInvalid     = errors.New("scenario cleanup transition is invalid")
)

// ScenarioAssignment combines administrator desired state and a node's latest
// authenticated self-report. It is not remote attestation or path verification.
type ScenarioAssignment struct {
	ScenarioID       string  `json:"scenario_id"`
	NodeID           string  `json:"node_id"`
	DesiredRevision  int     `json:"desired_revision"`
	DesiredSHA256    string  `json:"desired_sha256"`
	Version          int     `json:"version"`
	UpdatedAt        float64 `json:"updated_at"`
	ReportedRevision int     `json:"reported_revision"`
	ReportedSHA256   string  `json:"reported_sha256"`
	ReportedAt       float64 `json:"reported_at"`
	AppliedRevision  int     `json:"applied_revision"`
	AppliedSHA256    string  `json:"applied_sha256"`
	AppliedAt        float64 `json:"applied_at"`
	Applied          bool    `json:"applied"`
	Verified         bool    `json:"verified"`
	Verification     string  `json:"verification"`
	State            string  `json:"state"`
	StateAt          float64 `json:"state_at"`
}

func validScenarioDigest(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size && strings.ToLower(value) == value
}

// AssignScenarioDesired records one desired scenario revision for an active
// registered node. Creation uses expectedVersion=0; updates require the exact
// current version and a strictly higher scenario revision.
func (value *Store) AssignScenarioDesired(ctx context.Context, scenarioID, nodeID string, revision int, digest string, expectedVersion int) (ScenarioAssignment, error) {
	if !scenarioIDPattern.MatchString(scenarioID) || nodeID == "" || revision < 1 || expectedVersion < 0 || !validScenarioDigest(digest) {
		return ScenarioAssignment{}, ErrScenarioAssignmentInvalid
	}
	var result ScenarioAssignment
	err := value.Write(ctx, func(tx *sql.Tx) error {
		var active int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM nodes WHERE id=? AND revoked=0", nodeID).Scan(&active); err != nil {
			return err
		}
		if active != 1 {
			return ErrScenarioAssignmentMissing
		}
		now := float64(time.Now().UnixNano()) / 1e9
		var currentRevision, currentVersion int
		err := tx.QueryRowContext(ctx, `SELECT desired_revision,version FROM scenario_assignments
          WHERE scenario_id=? AND node_id=?`, scenarioID, nodeID).Scan(&currentRevision, &currentVersion)
		if errors.Is(err, sql.ErrNoRows) {
			if expectedVersion != 0 {
				return ErrScenarioAssignmentConflict
			}
			result = ScenarioAssignment{ScenarioID: scenarioID, NodeID: nodeID, DesiredRevision: revision, DesiredSHA256: digest, Version: 1, UpdatedAt: now, Verification: "unavailable_without_path_evidence", State: "active"}
			_, err = tx.ExecContext(ctx, `INSERT INTO scenario_assignments(scenario_id,node_id,desired_revision,desired_sha256,version,updated)
              VALUES(?,?,?,?,1,?)`, scenarioID, nodeID, revision, digest, now)
			if err == nil {
				// Legacy/synthetic deployment rows may use the same scenario/node key.
				// A new desired assignment starts a new lifecycle generation.
				_, err = tx.ExecContext(ctx, `DELETE FROM scenario_deployments WHERE scenario_id=? AND node_id=? AND stage IN (?,?,?)`, scenarioID, nodeID, string(StageRevoked), string(StageCleanupRequested), string(StageCleanup))
			}
		} else if err != nil {
			return err
		} else {
			if expectedVersion != currentVersion || revision <= currentRevision {
				return ErrScenarioAssignmentConflict
			}
			result = ScenarioAssignment{ScenarioID: scenarioID, NodeID: nodeID, DesiredRevision: revision, DesiredSHA256: digest, Version: currentVersion + 1, UpdatedAt: now, Verification: "unavailable_without_path_evidence", State: "active"}
			var update sql.Result
			update, err = tx.ExecContext(ctx, `UPDATE scenario_assignments SET desired_revision=?,desired_sha256=?,version=?,updated=?,
              reported_revision=0,reported_sha256='',reported_at=0,applied_revision=0,applied_sha256='',applied_at=0
              WHERE scenario_id=? AND node_id=? AND version=?`, revision, digest, result.Version, now, scenarioID, nodeID, currentVersion)
			if err == nil {
				var changed int64
				changed, err = update.RowsAffected()
				if err == nil && changed != 1 {
					return ErrScenarioAssignmentConflict
				}
			}
			if err == nil {
				_, err = tx.ExecContext(ctx, `DELETE FROM scenario_deployments WHERE scenario_id=? AND node_id=? AND stage IN (?,?,?)`, scenarioID, nodeID, string(StageRevoked), string(StageCleanupRequested), string(StageCleanup))
			}
		}
		if err != nil {
			return err
		}
		return value.Audit(ctx, tx, "scenario_desired_assigned", map[string]any{
			"scenario_id": scenarioID, "node_id": nodeID, "revision": revision, "sha256": digest, "version": result.Version,
		})
	})
	return result, err
}

// ReportScenarioLoaded attributes the report to the authenticated node ID; a
// stale revision or wrong digest is retained as reported state but not applied.
func (value *Store) ReportScenarioLoaded(ctx context.Context, scenarioID, nodeID string, revision int, digest string) (ScenarioAssignment, error) {
	if !scenarioIDPattern.MatchString(scenarioID) || nodeID == "" || revision < 1 || !validScenarioDigest(digest) {
		return ScenarioAssignment{}, ErrScenarioAssignmentInvalid
	}
	var result ScenarioAssignment
	err := value.Write(ctx, func(tx *sql.Tx) error {
		var active int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM nodes WHERE id=? AND revoked=0", nodeID).Scan(&active); err != nil {
			return err
		}
		if active != 1 {
			return ErrScenarioAssignmentMissing
		}
		var desiredRevision, version, reportedRevision, appliedRevision int
		var desiredDigest, reportedDigest, appliedDigest string
		var updated, appliedAt float64
		if err := tx.QueryRowContext(ctx, `SELECT desired_revision,desired_sha256,version,updated,reported_revision,reported_sha256,applied_revision,applied_sha256,applied_at
          FROM scenario_assignments WHERE scenario_id=? AND node_id=?`, scenarioID, nodeID).Scan(&desiredRevision, &desiredDigest, &version, &updated, &reportedRevision, &reportedDigest, &appliedRevision, &appliedDigest, &appliedAt); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrScenarioAssignmentMissing
			}
			return err
		}
		var lifecycleCount int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM scenario_deployments WHERE scenario_id=? AND node_id=? AND stage IN (?, ?, ?)`, scenarioID, nodeID, string(StageRevoked), string(StageCleanupRequested), string(StageCleanup)).Scan(&lifecycleCount); err != nil {
			return err
		}
		if lifecycleCount > 0 {
			return ErrScenarioAssignmentRevoked
		}
		if revision < reportedRevision || (revision == reportedRevision && reportedDigest != "" && digest != reportedDigest && digest != desiredDigest) {
			return ErrScenarioAssignmentConflict
		}
		now := float64(time.Now().UnixNano()) / 1e9
		matched := revision == desiredRevision && digest == desiredDigest
		if matched {
			if appliedRevision != revision || appliedDigest != digest {
				appliedAt = now
			}
			appliedRevision, appliedDigest = revision, digest
		} else {
			appliedRevision, appliedDigest, appliedAt = 0, "", 0
		}
		_, err := tx.ExecContext(ctx, `UPDATE scenario_assignments SET reported_revision=?,reported_sha256=?,reported_at=?,
          applied_revision=?,applied_sha256=?,applied_at=? WHERE scenario_id=? AND node_id=? AND version=?`,
			revision, digest, now, appliedRevision, appliedDigest, appliedAt, scenarioID, nodeID, version)
		if err != nil {
			return err
		}
		result = ScenarioAssignment{ScenarioID: scenarioID, NodeID: nodeID, DesiredRevision: desiredRevision, DesiredSHA256: desiredDigest, Version: version, UpdatedAt: updated, ReportedRevision: revision, ReportedSHA256: digest, ReportedAt: now, AppliedRevision: appliedRevision, AppliedSHA256: appliedDigest, AppliedAt: appliedAt, Applied: matched, Verification: "unavailable_without_path_evidence"}
		return nil
	})
	return result, err
}

func (value *Store) ScenarioAssignments(ctx context.Context, scenarioID string) ([]ScenarioAssignment, error) {
	if scenarioID != "" && !scenarioIDPattern.MatchString(scenarioID) {
		return nil, ErrScenarioAssignmentInvalid
	}
	query := `SELECT scenario_id,node_id,desired_revision,desired_sha256,version,updated,reported_revision,reported_sha256,reported_at,applied_revision,applied_sha256,applied_at FROM scenario_assignments`
	args := []any{}
	if scenarioID != "" {
		query += " WHERE scenario_id=?"
		args = append(args, scenarioID)
	}
	query += " ORDER BY scenario_id,node_id"
	rows, err := value.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ScenarioAssignment{}
	for rows.Next() {
		var item ScenarioAssignment
		if err := rows.Scan(&item.ScenarioID, &item.NodeID, &item.DesiredRevision, &item.DesiredSHA256, &item.Version, &item.UpdatedAt, &item.ReportedRevision, &item.ReportedSHA256, &item.ReportedAt, &item.AppliedRevision, &item.AppliedSHA256, &item.AppliedAt); err != nil {
			return nil, err
		}
		item.Applied = item.AppliedRevision == item.DesiredRevision && item.AppliedSHA256 == item.DesiredSHA256
		item.Verification = "unavailable_without_path_evidence"
		item.State, item.StateAt, err = value.scenarioLifecycle(ctx, item.ScenarioID, item.NodeID)
		if err != nil {
			return nil, err
		}
		if item.State != "active" {
			item.Applied = false
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (value *Store) scenarioLifecycle(ctx context.Context, scenarioID, nodeID string) (string, float64, error) {
	rows, err := value.DB.QueryContext(ctx, `SELECT stage,updated FROM scenario_deployments
      WHERE scenario_id=? AND node_id=? AND stage IN (?,?,?) ORDER BY updated DESC`,
		scenarioID, nodeID, string(StageCleanup), string(StageCleanupRequested), string(StageRevoked))
	if err != nil {
		return "", 0, err
	}
	defer rows.Close()
	state, stateAt := "active", float64(0)
	for rows.Next() {
		var stage string
		var updated float64
		if err := rows.Scan(&stage, &updated); err != nil {
			return "", 0, err
		}
		switch stage {
		case string(StageCleanup):
			return "cleaned", updated, nil
		case string(StageCleanupRequested):
			if state == "active" || state == "revoked" {
				state, stateAt = "cleanup_requested", updated
			}
		case string(StageRevoked):
			if state == "active" {
				state, stateAt = "revoked", updated
			}
		}
	}
	return state, stateAt, rows.Err()
}

func assignmentWithLifecycleTx(ctx context.Context, tx *sql.Tx, scenarioID, nodeID string) (ScenarioAssignment, error) {
	var item ScenarioAssignment
	if err := tx.QueryRowContext(ctx, `SELECT scenario_id,node_id,desired_revision,desired_sha256,version,updated,
      reported_revision,reported_sha256,reported_at,applied_revision,applied_sha256,applied_at
      FROM scenario_assignments WHERE scenario_id=? AND node_id=?`, scenarioID, nodeID).Scan(
		&item.ScenarioID, &item.NodeID, &item.DesiredRevision, &item.DesiredSHA256, &item.Version, &item.UpdatedAt,
		&item.ReportedRevision, &item.ReportedSHA256, &item.ReportedAt, &item.AppliedRevision, &item.AppliedSHA256, &item.AppliedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ScenarioAssignment{}, ErrScenarioAssignmentMissing
		}
		return ScenarioAssignment{}, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT stage,updated FROM scenario_deployments
      WHERE scenario_id=? AND node_id=? AND stage IN (?,?,?) ORDER BY updated DESC`,
		scenarioID, nodeID, string(StageCleanup), string(StageCleanupRequested), string(StageRevoked))
	if err != nil {
		return ScenarioAssignment{}, err
	}
	defer rows.Close()
	item.State = "active"
	for rows.Next() {
		var stage string
		var updated float64
		if err := rows.Scan(&stage, &updated); err != nil {
			return ScenarioAssignment{}, err
		}
		switch stage {
		case string(StageCleanup):
			item.State, item.StateAt = "cleaned", updated
		case string(StageCleanupRequested):
			if item.State != "cleaned" {
				item.State, item.StateAt = "cleanup_requested", updated
			}
		case string(StageRevoked):
			if item.State == "active" {
				item.State, item.StateAt = "revoked", updated
			}
		}
	}
	if err := rows.Err(); err != nil {
		return ScenarioAssignment{}, err
	}
	item.Applied = item.State == "active" && item.AppliedRevision == item.DesiredRevision && item.AppliedSHA256 == item.DesiredSHA256
	item.Verification = "unavailable_without_path_evidence"
	return item, nil
}

func recordLifecycleStage(ctx context.Context, tx *sql.Tx, scenarioID, nodeID string, revision int, stage DeploymentStage, updated float64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO scenario_deployments(scenario_id,node_id,stage,revision,updated)
      VALUES(?,?,?,?,?) ON CONFLICT(scenario_id,node_id,stage) DO UPDATE SET revision=excluded.revision,updated=excluded.updated`,
		scenarioID, nodeID, string(stage), revision, updated)
	return err
}

func (value *Store) RevokeScenarioAssignment(ctx context.Context, scenarioID, nodeID string, expectedVersion int) (ScenarioAssignment, error) {
	if !scenarioIDPattern.MatchString(scenarioID) || nodeID == "" || expectedVersion < 1 {
		return ScenarioAssignment{}, ErrScenarioAssignmentInvalid
	}
	var result ScenarioAssignment
	err := value.Write(ctx, func(tx *sql.Tx) error {
		var active int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM nodes WHERE id=? AND revoked=0", nodeID).Scan(&active); err != nil {
			return err
		}
		if active != 1 {
			return ErrScenarioAssignmentMissing
		}
		item, err := assignmentWithLifecycleTx(ctx, tx, scenarioID, nodeID)
		if err != nil {
			return err
		}
		if item.Version != expectedVersion || item.State != "active" {
			return ErrScenarioAssignmentConflict
		}
		now := float64(time.Now().UnixNano()) / 1e9
		if _, err := tx.ExecContext(ctx, `UPDATE scenario_assignments SET version=?,reported_revision=0,reported_sha256='',reported_at=0,applied_revision=0,applied_sha256='',applied_at=0 WHERE scenario_id=? AND node_id=? AND version=?`, item.Version+1, scenarioID, nodeID, item.Version); err != nil {
			return err
		}
		if err := recordLifecycleStage(ctx, tx, scenarioID, nodeID, item.DesiredRevision, StageRevoked, now); err != nil {
			return err
		}
		if err := value.Audit(ctx, tx, "scenario_assignment_revoked", map[string]any{"scenario_id": scenarioID, "node_id": nodeID, "revision": item.DesiredRevision, "version": item.Version + 1}); err != nil {
			return err
		}
		item.Version++
		item.ReportedRevision, item.ReportedSHA256, item.ReportedAt = 0, "", 0
		item.AppliedRevision, item.AppliedSHA256, item.AppliedAt, item.Applied = 0, "", 0, false
		item.State, item.StateAt = "revoked", now
		result = item
		return nil
	})
	return result, err
}

func (value *Store) RequestScenarioCleanup(ctx context.Context, scenarioID, nodeID string, expectedVersion int) (ScenarioAssignment, error) {
	if !scenarioIDPattern.MatchString(scenarioID) || nodeID == "" || expectedVersion < 1 {
		return ScenarioAssignment{}, ErrScenarioAssignmentInvalid
	}
	var result ScenarioAssignment
	err := value.Write(ctx, func(tx *sql.Tx) error {
		item, err := assignmentWithLifecycleTx(ctx, tx, scenarioID, nodeID)
		if err != nil {
			return err
		}
		if item.Version != expectedVersion {
			return ErrScenarioAssignmentConflict
		}
		if item.State != "revoked" {
			return ErrScenarioCleanupInvalid
		}
		now := float64(time.Now().UnixNano()) / 1e9
		if _, err := tx.ExecContext(ctx, `UPDATE scenario_assignments SET version=? WHERE scenario_id=? AND node_id=? AND version=?`, item.Version+1, scenarioID, nodeID, item.Version); err != nil {
			return err
		}
		if err := recordLifecycleStage(ctx, tx, scenarioID, nodeID, item.DesiredRevision, StageCleanupRequested, now); err != nil {
			return err
		}
		if err := value.Audit(ctx, tx, "scenario_cleanup_requested", map[string]any{"scenario_id": scenarioID, "node_id": nodeID, "revision": item.DesiredRevision, "version": item.Version + 1}); err != nil {
			return err
		}
		item.Version++
		item.State, item.StateAt = "cleanup_requested", now
		result = item
		return nil
	})
	return result, err
}

func (value *Store) ReportScenarioCleanup(ctx context.Context, scenarioID, nodeID string, revision int, removed bool) (ScenarioAssignment, error) {
	if !scenarioIDPattern.MatchString(scenarioID) || nodeID == "" || revision < 1 {
		return ScenarioAssignment{}, ErrScenarioAssignmentInvalid
	}
	var result ScenarioAssignment
	err := value.Write(ctx, func(tx *sql.Tx) error {
		item, err := assignmentWithLifecycleTx(ctx, tx, scenarioID, nodeID)
		if err != nil {
			return err
		}
		if item.State != "cleanup_requested" || revision != item.DesiredRevision || !removed {
			return ErrScenarioCleanupInvalid
		}
		now := float64(time.Now().UnixNano()) / 1e9
		if _, err := tx.ExecContext(ctx, `UPDATE scenario_assignments SET version=? WHERE scenario_id=? AND node_id=? AND version=?`, item.Version+1, scenarioID, nodeID, item.Version); err != nil {
			return err
		}
		if err := recordLifecycleStage(ctx, tx, scenarioID, nodeID, item.DesiredRevision, StageCleanup, now); err != nil {
			return err
		}
		if err := value.Audit(ctx, tx, "scenario_cleanup_confirmed", map[string]any{"scenario_id": scenarioID, "node_id": nodeID, "revision": item.DesiredRevision, "version": item.Version + 1}); err != nil {
			return err
		}
		item.Version++
		item.State, item.StateAt, item.Applied = "cleaned", now, false
		result = item
		return nil
	})
	return result, err
}

// DeploymentStage names an independently recorded deployment fact. Registering
// a node is not deployment; each stage is proven separately.
type DeploymentStage string

const (
	StageApplied          DeploymentStage = "applied"
	StageHealth           DeploymentStage = "health"
	StageVerified         DeploymentStage = "verified"
	StageCleanup          DeploymentStage = "cleanup"
	StageRevoked          DeploymentStage = "revoked"
	StageCleanupRequested DeploymentStage = "cleanup_requested"
)

var ErrInvalidStage = errors.New("invalid deployment stage")

// RecordDeployment stores one stage for one node. Stages never overwrite each
// other, and a later revision advances only the stage it proves.
func (value *Store) RecordDeployment(ctx context.Context, scenarioID, nodeID string, revision int, stage DeploymentStage) error {
	switch stage {
	case StageApplied, StageHealth, StageVerified, StageCleanup, StageRevoked, StageCleanupRequested:
	default:
		return ErrInvalidStage
	}
	if scenarioID == "" || nodeID == "" || revision < 1 {
		return ErrInvalidStage
	}
	return value.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO scenario_deployments(scenario_id,node_id,stage,revision,updated)
      VALUES(?,?,?,?,?)
      ON CONFLICT(scenario_id,node_id,stage) DO UPDATE SET revision=excluded.revision,updated=excluded.updated`,
			scenarioID, nodeID, string(stage), revision, float64(time.Now().UnixNano())/1e9)
		return err
	})
}

// DeploymentState is the per-node view; missing stages are simply absent.
type DeploymentState struct {
	NodeID    string         `json:"node_id"`
	Revisions map[string]int `json:"revisions"`
	Verified  bool           `json:"verified"`
	Cleaned   bool           `json:"cleanup"`
}

func (value *Store) ScenarioDeployments(ctx context.Context, scenarioID string) ([]DeploymentState, error) {
	rows, err := value.DB.QueryContext(ctx, `SELECT node_id,stage,revision FROM scenario_deployments WHERE scenario_id=?`, scenarioID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byNode := map[string]*DeploymentState{}
	for rows.Next() {
		var node, stage string
		var revision int
		if err := rows.Scan(&node, &stage, &revision); err != nil {
			return nil, err
		}
		state := byNode[node]
		if state == nil {
			state = &DeploymentState{NodeID: node, Revisions: map[string]int{}}
			byNode[node] = state
		}
		state.Revisions[stage] = revision
		if stage == string(StageVerified) {
			state.Verified = true
		}
		if stage == string(StageCleanup) {
			state.Cleaned = true
		}
	}
	result := make([]DeploymentState, 0, len(byNode))
	for _, state := range byNode {
		result = append(result, *state)
	}
	return result, rows.Err()
}
