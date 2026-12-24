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
// current version. Published workflow releases can be explicitly rolled back.
func (value *Store) AssignScenarioDesired(ctx context.Context, scenarioID, nodeID string, revision int, digest string, expectedVersion int) (ScenarioAssignment, error) {
	return value.AssignScenarioRelease(ctx, scenarioID, nodeID, revision, digest, expectedVersion, false)
}

func (value *Store) AssignScenarioRelease(ctx context.Context, scenarioID, nodeID string, revision int, digest string, expectedVersion int, rollback bool) (ScenarioAssignment, error) {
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
		var releaseDigest string
		releaseErr := tx.QueryRowContext(ctx, `SELECT bundle_sha256 FROM scenario_workflow_releases
		  WHERE scenario_id=? AND revision=?`, scenarioID, revision).Scan(&releaseDigest)
		if releaseErr != nil && !errors.Is(releaseErr, sql.ErrNoRows) {
			return releaseErr
		}
		published := releaseErr == nil
		if published && releaseDigest != digest {
			return ErrScenarioAssignmentConflict
		}
		if published {
			var assigned bool
			err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM scenario_assignments a
			  JOIN scenario_workflow_releases r ON r.scenario_id=a.scenario_id AND r.revision=a.desired_revision
			  WHERE a.node_id=? AND a.scenario_id<>?)`, nodeID, scenarioID).Scan(&assigned)
			if err != nil {
				return err
			}
			if assigned {
				return ErrScenarioAssignmentConflict
			}
		}
		var currentRevision, currentVersion int
		var currentPublished bool
		err := tx.QueryRowContext(ctx, `SELECT desired_revision,version,
		  EXISTS(SELECT 1 FROM scenario_workflow_releases r WHERE r.scenario_id=a.scenario_id AND r.revision=a.desired_revision)
		  FROM scenario_assignments a WHERE scenario_id=? AND node_id=?`, scenarioID, nodeID).Scan(&currentRevision, &currentVersion, &currentPublished)
		if errors.Is(err, sql.ErrNoRows) {
			if expectedVersion != 0 || rollback {
				return ErrScenarioAssignmentConflict
			}
			result = ScenarioAssignment{ScenarioID: scenarioID, NodeID: nodeID, DesiredRevision: revision, DesiredSHA256: digest, Version: 1, UpdatedAt: now, Verification: "unavailable_without_path_evidence"}
			_, err = tx.ExecContext(ctx, `INSERT INTO scenario_assignments(scenario_id,node_id,desired_revision,desired_sha256,version,updated)
              VALUES(?,?,?,?,1,?)`, scenarioID, nodeID, revision, digest, now)
		} else if err != nil {
			return err
		} else {
			if expectedVersion != currentVersion || (currentPublished && !published) ||
				(!rollback && revision <= currentRevision) ||
				(rollback && (!currentPublished || !published || revision >= currentRevision)) {
				return ErrScenarioAssignmentConflict
			}
			result = ScenarioAssignment{ScenarioID: scenarioID, NodeID: nodeID, DesiredRevision: revision, DesiredSHA256: digest, Version: currentVersion + 1, UpdatedAt: now, Verification: "unavailable_without_path_evidence"}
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
		}
		if err != nil {
			return err
		}
		return value.Audit(ctx, tx, "scenario_desired_assigned", map[string]any{
			"scenario_id": scenarioID, "node_id": nodeID, "revision": revision, "sha256": digest, "version": result.Version, "rollback": rollback,
		})
	})
	return result, err
}

// ReportScenarioLoaded attributes the report to the authenticated node ID; a
// stale revision or wrong digest is retained as reported state but not applied.
func (value *Store) ReportScenarioLoaded(ctx context.Context, scenarioID, nodeID string, revision int, digest string) (ScenarioAssignment, error) {
	return value.ReportScenarioWorkflowLoaded(ctx, scenarioID, nodeID, revision, digest, "")
}

func (value *Store) ReportScenarioWorkflowLoaded(ctx context.Context, scenarioID, nodeID string, revision int, digest, workflowDigest string) (ScenarioAssignment, error) {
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
		var expectedWorkflow string
		releaseErr := tx.QueryRowContext(ctx, `SELECT workflow_sha256 FROM scenario_workflow_releases
		  WHERE scenario_id=? AND revision=? AND bundle_sha256=?`, scenarioID, desiredRevision, desiredDigest).Scan(&expectedWorkflow)
		if releaseErr != nil && !errors.Is(releaseErr, sql.ErrNoRows) {
			return releaseErr
		}
		if expectedWorkflow != "" && appliedRevision == desiredRevision && (revision != desiredRevision || digest != desiredDigest) {
			return ErrScenarioAssignmentConflict
		}
		if revision == desiredRevision && digest == desiredDigest && expectedWorkflow != workflowDigest {
			return ErrScenarioAssignmentConflict
		}
		if (revision < reportedRevision && (expectedWorkflow == "" || revision != desiredRevision)) ||
			(revision == reportedRevision && reportedDigest != "" && digest != reportedDigest && digest != desiredDigest) {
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
		items = append(items, item)
	}
	return items, rows.Err()
}

// DeploymentStage names an independently recorded deployment fact. Registering
// a node is not deployment; each stage is proven separately.
type DeploymentStage string

const (
	StageApplied  DeploymentStage = "applied"
	StageHealth   DeploymentStage = "health"
	StageVerified DeploymentStage = "verified"
	StageCleanup  DeploymentStage = "cleanup"
)

var ErrInvalidStage = errors.New("invalid deployment stage")

// RecordDeployment stores one stage for one node. Stages never overwrite each
// other, and a later revision advances only the stage it proves.
func (value *Store) RecordDeployment(ctx context.Context, scenarioID, nodeID string, revision int, stage DeploymentStage) error {
	switch stage {
	case StageApplied, StageHealth, StageVerified, StageCleanup:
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
