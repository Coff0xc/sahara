package store

import (
	"context"
	"database/sql"

	"github.com/Coff0xc/sahara/internal/scenario"
)

// Release metadata is separate from node assignment history. Never include
// workflow definitions or attempt to materialize bundle contents here.
type WorkflowVersion struct {
	ScenarioID     string `json:"scenario_id"`
	Revision       int    `json:"revision"`
	BundleSHA256   string `json:"bundle_sha256"`
	WorkflowSHA256 string `json:"workflow_sha256"`
}
type WorkflowCatalog struct {
	Items  []WorkflowVersion `json:"items"`
	Total  int               `json:"total"`
	Offset int               `json:"offset"`
	Limit  int               `json:"limit"`
}

func (s *Store) WorkflowCatalog(ctx context.Context, scenarioID string, revision, offset, limit int) (WorkflowCatalog, error) {
	page := WorkflowCatalog{Items: []WorkflowVersion{}, Offset: offset, Limit: limit}
	if (scenarioID != "" && !scenarioIDPattern.MatchString(scenarioID)) || revision < 0 || revision > 1_000_000 ||
		(revision != 0 && scenarioID == "") || offset < 0 || offset > 1_000_000 || limit < 1 || limit > 100 {
		return page, ErrScenarioAssignmentInvalid
	}
	query := " FROM scenario_workflow_releases"
	var args []any
	if scenarioID != "" {
		query += " WHERE scenario_id=?"
		args = append(args, scenarioID)
		if revision > 0 {
			query += " AND revision=?"
			args = append(args, revision)
		}
	}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "SELECT count(*)"+query, args...).Scan(&page.Total); err != nil {
			return err
		}
		if err := s.verifyWorkflowReleaseHistoryTx(ctx, tx, scenarioID, revision, page.Total); err != nil {
			return err
		}
		rowArgs := append([]any{scenario.MaxSpecBytes}, args...)
		rows, err := tx.QueryContext(ctx, "SELECT scenario_id,revision,bundle_sha256,workflow_sha256,"+
			" CASE WHEN length(CAST(definition AS BLOB))<=? THEN definition ELSE '' END"+query+
			" ORDER BY scenario_id,revision DESC LIMIT ? OFFSET ?", append(rowArgs, limit, offset)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item WorkflowVersion
			var raw string
			if err := rows.Scan(&item.ScenarioID, &item.Revision, &item.BundleSHA256, &item.WorkflowSHA256, &raw); err != nil {
				return err
			}
			if err := verifyWorkflowReleaseDefinition(item.BundleSHA256, item.WorkflowSHA256, raw); err != nil {
				return err
			}
			page.Items = append(page.Items, item)
		}
		return rows.Err()
	})
	if err != nil {
		return WorkflowCatalog{Items: []WorkflowVersion{}, Offset: offset, Limit: limit}, err
	}
	return page, err
}
