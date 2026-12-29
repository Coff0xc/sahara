package control

import (
	"crypto/ed25519"
	"database/sql"
	"errors"
	"net/http"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/defensereview"
)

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
	revisions := map[string]int{}
	ctx := r.Context()
	checks := make([]defensereview.BuildCheck, len(plan.Entries))
	key := s.caseSigningKey.Public().(ed25519.PublicKey)
	for i, p := range plan.Entries {
		var raw, caseID string
		var revision int
		var archive regressionArchive
		err := s.Store.DB.QueryRowContext(ctx, "SELECT case_id,revision,record FROM defense_regressions WHERE id=?", p.ID).Scan(&caseID, &revision, &raw)
		checks[i] = defensereview.BuildCheck{ID: p.ID, Input: p.Input, Status: "missing"}
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			s.storageError(w, err)
			return
		}
		revisions[p.ID] = revision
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
		checks[i] = check
	}
	var changed, blocked int
	var pass bool
	err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		for i, c := range checks {
			if c.Status != "missing" && c.Status != "invalid" {
				var rev int
				var current sql.NullInt64
				err := tx.QueryRowContext(ctx, `SELECT d.revision,c.revision=json_extract(d.record,'$.report.case_revision')
                  FROM defense_regressions d LEFT JOIN investigation_cases c ON c.id=d.case_id WHERE d.id=?`, c.ID).Scan(&rev, &current)
				if errors.Is(err, sql.ErrNoRows) {
					checks[i].Status = "missing"
				} else if err != nil {
					return err
				} else if rev != revisions[c.ID] || !current.Valid || current.Int64 != 1 {
					checks[i].Status = "outdated"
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
		return s.Store.Audit(ctx, tx, "regression_build_check", map[string]any{"version": Version, "plan": plan, "changed": changed, "blocked": blocked, "pass": pass})
	})
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, map[string]any{"version": Version, "plan": plan, "items": checks, "changed": changed, "blocked": blocked, "pass": pass})
}
