package control

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/http"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/defensereview"
	"github.com/Coff0xc/sahara/internal/store"
)

type liveRegressionBuildCheck struct {
	defensereview.BuildCheck
	ArchiveStatus string `json:"archive_status"`
	CurrentSource string `json:"current_source_status"`
}

type regressionCheckedArchive struct {
	caseID    string
	revision  int
	recordSHA [32]byte
	snapshot  casework.Snapshot
	required  []string
	edges     []casework.Edge
}

// The caller pins expected inputs instead of asking only about surviving rows.
// Each batch has an explicit threshold and cannot approve or release anything.
func (s *Server) checkRegressions(w http.ResponseWriter, r *http.Request) {
	var plan defensereview.BuildPlan
	if !api.DecodeJSON(w, r, &plan, 16<<10) {
		return
	}
	if !plan.Valid() {
		api.Error(w, 422, "invalid_regression_plan")
		return
	}
	ctx := r.Context()
	checks := make([]liveRegressionBuildCheck, len(plan.Entries))
	archives := make([]regressionCheckedArchive, len(plan.Entries))
	key := s.caseSigningKey.Public().(ed25519.PublicKey)
	for i, p := range plan.Entries {
		var raw, caseID string
		var revision int
		var archive regressionArchive
		err := s.Store.DB.QueryRowContext(ctx, "SELECT case_id,revision,record FROM defense_regressions WHERE id=?", p.ID).Scan(&caseID, &revision, &raw)
		checks[i] = liveRegressionBuildCheck{BuildCheck: defensereview.BuildCheck{ID: p.ID, Input: p.Input, Status: "missing"}}
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			s.storageError(w, err)
			return
		}
		if s.decodeArchive(raw, p.ID, caseID, revision, &archive) != nil {
			checks[i].Status = "invalid"
			continue
		}
		if !p.Matches(archive.Report) {
			checks[i].Status = "outdated"
			continue
		}
		check, err := archive.Report.CheckBuild(ctx, archive.Case, key)
		if errors.Is(err, defensereview.ErrRegressionIntegrity) {
			checks[i].Status = "invalid"
			continue
		}
		if err != nil {
			s.storageError(w, err)
			return
		}
		checks[i].BuildCheck = check
		if check.Status == "unchanged" || check.Status == "changed" {
			ids, edges := regressionEvidenceReferences(archive)
			archives[i] = regressionCheckedArchive{caseID, revision, sha256.Sum256([]byte(raw)), archive.Case.Snapshot, ids, edges}
		}
	}
	for i := range checks {
		checks[i].ArchiveStatus = checks[i].Status
		checks[i].CurrentSource = "not_checked"
	}
	var changed, blocked int
	var pass bool
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		for i := range checks {
			c := &checks[i]
			// A rejected archive cannot become eligible through a live read.
			// Only a passing archived comparison needs a current proof.
			if c.Status == "unchanged" || c.Status == "changed" {
				if err := s.verifyRegressionCurrent(ctx, tx, archives[i], c); err != nil {
					return err
				}
			}
			switch checks[i].Status {
			case "unchanged":
			case "changed":
				changed++
			default:
				blocked++
			}
		}
		pass = blocked == 0 && changed <= plan.MaxChanged
		current := make([]map[string]string, len(checks))
		for i, check := range checks {
			current[i] = map[string]string{"id": check.ID, "archive_status": check.ArchiveStatus, "current_source_status": check.CurrentSource, "status": check.Status}
		}
		return s.Store.Audit(ctx, tx, "regression_build_check", map[string]any{"version": Version, "plan": plan, "changed": changed, "blocked": blocked, "pass": pass, "source_results": current})
	})
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, map[string]any{"version": Version, "plan": plan, "items": checks, "changed": changed, "blocked": blocked, "pass": pass})
}

func (s *Server) verifyRegressionCurrent(ctx context.Context, tx *sql.Tx, expected regressionCheckedArchive, check *liveRegressionBuildCheck) error {
	var raw, caseID string
	var revision int
	if err := tx.QueryRowContext(ctx, "SELECT case_id,revision,record FROM defense_regressions WHERE id=?", check.ID).Scan(&caseID, &revision, &raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			check.Status, check.CurrentSource = "missing", "unavailable"
			return nil
		}
		return err
	}
	if caseID != expected.caseID || revision != expected.revision {
		check.Status, check.CurrentSource = "outdated", "changed"
		return nil
	}
	if sha256.Sum256([]byte(raw)) != expected.recordSHA {
		check.Status, check.CurrentSource = "invalid", "invalid"
		return nil
	}
	err := s.Store.VerifyRegressionEvidenceTx(ctx, tx, expected.snapshot, expected.required, expected.edges)
	switch {
	case errors.Is(err, store.ErrRegressionEvidenceUnavailable):
		check.Status, check.CurrentSource = "insufficient", "unavailable"
	case errors.Is(err, store.ErrRegressionEvidenceChanged):
		check.Status, check.CurrentSource = "outdated", "changed"
	case err != nil:
		return err
	default:
		check.CurrentSource = "matched"
	}
	return nil
}

// The report and case have already passed CheckBuild. SourceEvents is the
// business revision digest sequence, not a collection of event-row IDs.
func regressionEvidenceReferences(archive regressionArchive) ([]string, []casework.Edge) {
	r := archive.Report
	ids := []string{r.Selected}
	var edges []casework.Edge
	if r.Denial != "" {
		ids = append(ids, r.Denial)
	}
	if r.Controls != nil {
		for _, op := range r.Controls.Operations {
			if op.Evidence != "" {
				ids = append(ids, op.Evidence)
			}
		}
	}
	if r.History != nil && r.History.SignedCase != nil {
		history := r.History.SignedCase
		ids = append(ids, history.SelectedEvent)
		for id := range history.Operations {
			ids = append(ids, id)
		}
		if history.BusinessCheckpoint != nil {
			ids = append(ids, history.BusinessCheckpoint.Event)
		}
	}
	if r.Plan != nil {
		ids = append(ids, r.Plan.Event)
		for _, step := range r.Plan.Steps {
			ids = append(ids, step.Inputs...)
			ids = append(ids, step.Timeline...)
			for _, control := range step.Controls {
				ids = append(ids, control.Read, control.Denied)
			}
			if step.Scope != nil {
				edges = append(edges, step.Scope.Handoffs...)
			}
		}
		if r.Plan.Version == 1 {
			edges = append(edges, archive.Case.Snapshot.Edges...)
		}
	}
	return ids, edges
}
