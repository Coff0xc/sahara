package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/scenario"
)

var ErrScenarioReleaseHistory = errors.New("scenario release history unavailable")

// Reconcile the requested management history against the same snapshot's
// authenticated publication receipts. Exactly one receipt must exist for each
// immutable version, and the two stored digests must still agree. A deleted
// materialized row cannot make an old revision available for registration.
func (s *Store) verifyWorkflowReleaseHistoryTx(ctx context.Context, tx *sql.Tx, scenarioID string, revision, expected int) error {
	valid, err := s.VerifyAuditTransaction(ctx, tx)
	if err != nil {
		return err
	}
	if !valid {
		return ErrScenarioReleaseHistory
	}
	filter := " WHERE action='scenario_workflow_published'"
	var args []any
	if scenarioID != "" {
		filter += " AND json_extract(detail,'$.scenario_id')=?"
		args = append(args, scenarioID)
		if revision > 0 {
			filter += " AND json_extract(detail,'$.revision')=?"
			args = append(args, revision)
		}
	}
	var receipts, identities, mismatches int
	err = tx.QueryRowContext(ctx, `WITH receipts AS (
 SELECT json_extract(detail,'$.scenario_id') AS scenario_id,
        json_extract(detail,'$.revision') AS revision,
        json_extract(detail,'$.sha256') AS bundle,
        json_extract(detail,'$.workflow_sha256') AS workflow
 FROM audit`+filter+`
 ) SELECT COUNT(*), COUNT(DISTINCT p.scenario_id || ':' || p.revision),
 COALESCE(SUM(CASE WHEN r.scenario_id IS NULL OR typeof(p.scenario_id)<>'text' OR typeof(p.revision)<>'integer'
   OR r.bundle_sha256 IS NOT p.bundle OR r.workflow_sha256 IS NOT p.workflow THEN 1 ELSE 0 END),0)
 FROM receipts p LEFT JOIN scenario_workflow_releases r ON r.scenario_id=p.scenario_id AND r.revision=p.revision`, args...).Scan(&receipts, &identities, &mismatches)
	if err != nil {
		return err
	}
	if receipts != expected || identities != expected || mismatches != 0 {
		return ErrScenarioReleaseHistory
	}
	return nil
}

// The original definition is read only for its digest and schema checks. It
// is neither materialized as a bundle nor included in a catalog response.
func verifyWorkflowReleaseDefinition(bundleDigest, workflowDigest, raw string) error {
	if !validScenarioDigest(bundleDigest) || !validScenarioDigest(workflowDigest) || len(raw) > scenario.MaxSpecBytes || scenario.CheckJSON([]byte(raw)) != nil {
		return ErrScenarioReleaseHistory
	}
	var definition job.Definition
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&definition) != nil || definition.Validate() != nil || scenario.WorkflowDigest(&definition) != workflowDigest {
		return ErrScenarioReleaseHistory
	}
	return nil
}
