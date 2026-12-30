package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/scenario"
)

const scenarioWorkflowSchema = `
CREATE TABLE IF NOT EXISTS scenario_workflow_releases (
 scenario_id TEXT NOT NULL, revision INTEGER NOT NULL,
 bundle_sha256 TEXT NOT NULL, workflow_sha256 TEXT NOT NULL, definition TEXT NOT NULL,
 PRIMARY KEY(scenario_id,revision)
);
CREATE INDEX IF NOT EXISTS scenario_assignment_node ON scenario_assignments(node_id);
`

type WorkflowRelease struct {
	ScenarioID     string         `json:"scenario_id"`
	Revision       int            `json:"revision"`
	BundleSHA256   string         `json:"bundle_sha256"`
	WorkflowSHA256 string         `json:"workflow_sha256"`
	Definition     job.Definition `json:"workflow"`
}

func (value *Store) PublishWorkflow(ctx context.Context, spec scenario.Spec, digest string) (WorkflowRelease, error) {
	if spec.Workflow == nil || !validScenarioDigest(digest) {
		return WorkflowRelease{}, ErrScenarioAssignmentInvalid
	}
	preview, err := scenario.PreviewWorkflow(spec)
	if err != nil {
		return WorkflowRelease{}, err
	}
	release := WorkflowRelease{preview.ScenarioID, preview.Revision, digest, preview.SHA256, preview.Workflow}
	raw, err := json.Marshal(release.Definition)
	if err != nil {
		return WorkflowRelease{}, err
	}
	err = value.Write(ctx, func(tx *sql.Tx) error {
		var current, currentWorkflow, currentDefinition string
		err := tx.QueryRowContext(ctx, `SELECT bundle_sha256,workflow_sha256,
		  CASE WHEN length(CAST(definition AS BLOB))<=? THEN definition ELSE '' END
		  FROM scenario_workflow_releases WHERE scenario_id=? AND revision=?`,
			scenario.MaxSpecBytes, release.ScenarioID, release.Revision).Scan(&current, &currentWorkflow, &currentDefinition)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		existing := err == nil
		count := 0
		if existing {
			count = 1
		}
		if err = value.verifyWorkflowReleaseHistoryTx(ctx, tx, release.ScenarioID, release.Revision, count); err != nil {
			return err
		}
		if existing {
			if err = verifyWorkflowReleaseDefinition(current, currentWorkflow, currentDefinition); err != nil {
				return err
			}
			if current == digest && currentWorkflow == release.WorkflowSHA256 {
				return nil
			}
			return ErrScenarioAssignmentConflict
		}
		var assigned bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM scenario_assignments
		  WHERE scenario_id=? AND desired_revision=?)`, release.ScenarioID, release.Revision).Scan(&assigned); err != nil {
			return err
		}
		if assigned {
			return ErrScenarioAssignmentConflict
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO scenario_workflow_releases
		  (scenario_id,revision,bundle_sha256,workflow_sha256,definition) VALUES(?,?,?,?,?)`,
			release.ScenarioID, release.Revision, digest, release.WorkflowSHA256, string(raw)); err != nil {
			return err
		}
		return value.Audit(ctx, tx, "scenario_workflow_published", map[string]any{
			"scenario_id": release.ScenarioID, "revision": release.Revision, "sha256": digest, "workflow_sha256": release.WorkflowSHA256,
		})
	})
	return release, err
}

type WorkflowDeployment struct {
	Definition job.Definition
	Version    string
	Generation int
	Bundle     string
	Loaded     bool
}

func (d WorkflowDeployment) Scope() string {
	if d.Generation == 0 {
		return ""
	}
	return ":" + d.Version + ":" + strconv.Itoa(d.Generation) + ":" + d.Bundle
}

func WorkflowDeploymentTx(ctx context.Context, tx *sql.Tx, node string) (WorkflowDeployment, error) {
	var deployment WorkflowDeployment
	var scenarioID, raw string
	var revision int
	// A cleaned assignment stays as a tombstone until a replacement is
	// published. Never fall back to the default workflow after withdrawal.
	err := tx.QueryRowContext(ctx, `SELECT a.scenario_id,a.desired_revision,a.version,
	  r.bundle_sha256,(a.applied_revision=a.desired_revision AND a.applied_sha256=r.bundle_sha256),r.definition
	  FROM scenario_assignments a JOIN scenario_workflow_releases r
	  ON r.scenario_id=a.scenario_id AND r.revision=a.desired_revision AND r.bundle_sha256=a.desired_sha256
	  LEFT JOIN scenario_deployments c ON c.scenario_id=a.scenario_id AND c.node_id=a.node_id AND c.stage='cleanup'
      WHERE a.node_id=? ORDER BY (c.updated IS NULL) DESC,a.updated DESC,a.scenario_id LIMIT 1`, node).Scan(&scenarioID, &revision, &deployment.Generation, &deployment.Bundle, &deployment.Loaded, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return WorkflowDeployment{Definition: job.ReviewDefinition(), Version: "job-v1", Loaded: true}, nil
	}
	if err != nil {
		return deployment, err
	}
	deployment.Version = scenarioID + "@" + strconv.Itoa(revision)
	err = json.Unmarshal([]byte(raw), &deployment.Definition)
	return deployment, err
}
