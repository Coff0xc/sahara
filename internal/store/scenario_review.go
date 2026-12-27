package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/scenario"
)

// ReviewStatus checks the current deployment, policy and prior admission
// together. A stale node report cannot grant visibility after withdrawal.
func (s *Store) ReviewStatus(ctx context.Context, node string, q scenario.ReviewQuery) (*scenario.ReviewStatus, error) {
	var result *scenario.ReviewStatus
	err := s.Read(ctx, func(tx *sql.Tx) error {
		policy, _, err := s.readPolicyTx(ctx, tx, node)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if policy.Version != q.PolicyVersion || policy.Mode != "adaptive" || !policy.ChallengeEnabled || policy.SamplePercent != 100 ||
			policy.NarrativeProfile != "ops-portal" || (policy.ExpiresAt != nil && *policy.ExpiresAt <= model.Epoch(now)) {
			return nil
		}
		a, err := assignmentWithLifecycleTx(ctx, tx, q.ScenarioID, node)
		if errors.Is(err, ErrScenarioAssignmentMissing) {
			return nil
		}
		if err != nil {
			return err
		}
		if !a.Applied || a.AppliedRevision != q.Revision || a.AppliedSHA256 != q.Bundle {
			return nil
		}
		var admitted bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events e
			JOIN sessions s ON s.id=e.session_id
			JOIN event_evidence v ON v.event_id=e.id
			JOIN nodes n ON n.id=v.node_id
			WHERE e.id=? AND v.node_id=? AND n.revoked=0 AND s.sensor_id=? AND s.transport='http'
			AND e.target='status' AND e.method IN ('GET','HEAD') AND e.created>=? AND e.created<=?)`,
			q.EventID, node, node+"-http", max(model.Epoch(now)-10, a.AppliedAt), model.Epoch(now)).Scan(&admitted)
		if err != nil || !admitted {
			return err
		}
		d, err := WorkflowDeploymentTx(ctx, tx, node)
		if err != nil {
			return err
		}
		if !d.Loaded || d.Version != q.ScenarioID+"@"+strconv.Itoa(q.Revision) || d.Generation != a.Version ||
			d.Bundle != q.Bundle || scenario.WorkflowDigest(&d.Definition) != q.Workflow {
			return nil
		}
		result = scenario.ProjectReview(d.Definition.Enterprise, now)
		return nil
	})
	return result, err
}
