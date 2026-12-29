package control

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/defensereview"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/google/uuid"
)

func (s *Server) regressionRoutes(mux *http.ServeMux) {
	for _, pattern := range []string{"GET /api/v1/defense-regressions", "POST /api/v1/defense-regressions",
		"GET /api/v1/defense-regressions/{id}/analysis", "POST /api/v1/defense-regressions/check",
		"GET /api/v1/defense-regressions/{id}", "POST /api/v1/defense-regressions/{id}",
		"GET /api/v1/defense-regressions/{id}/case"} {
		mux.Handle(pattern, s.admin(http.HandlerFunc(s.regressions)))
	}
}

var errSourceRevised = errors.New("regression source case has changed")

type regressionArchive struct {
	Case   casework.Bundle          `json:"case"`
	Report defensereview.Regression `json:"report"`
}

func (s *Server) regressions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if len(s.caseSigningKey) != ed25519.PrivateKeySize {
		if r.Pattern == "GET /api/v1/defense-regressions" && r.Method == "GET" {
			api.JSON(w, 200, map[string]any{"items": []defensereview.Summary{}, "signing_available": false})
			return
		}
		api.Error(w, 503, "case_signing_unavailable")
		return
	}
	if err := s.Store.EnsureRegressions(r.Context()); err != nil {
		s.storageError(w, err)
		return
	}
	if r.Pattern == "POST /api/v1/defense-regressions/check" {
		s.checkRegressions(w, r)
		return
	}
	id := r.PathValue("id")
	if id != "" && !casework.ValidID(id) {
		api.Error(w, 422, "validation_failed")
		return
	}
	if id == "" && r.Method == "GET" {
		s.listRegressions(w, r)
		return
	}
	if r.URL.RawQuery != "" {
		api.Error(w, 422, "validation_failed")
		return
	}
	var archive regressionArchive
	var err error
	ctx := r.Context()
	if id != "" {
		var raw string
		var revision int
		var caseID string
		err = s.Store.DB.QueryRowContext(ctx, "SELECT case_id,revision,record FROM defense_regressions WHERE id=?", id).Scan(&caseID, &revision, &raw)
		if err != nil {
			s.regressionError(w, r, err)
			return
		}
		if err = s.decodeArchive(raw, id, caseID, revision, &archive); err != nil {
			s.regressionError(w, r, err)
			return
		}
		if r.Method == "GET" {
			exporting := r.Pattern == "GET /api/v1/defense-regressions/{id}/case"
			if r.Pattern == "GET /api/v1/defense-regressions/{id}/analysis" {
				frozen, err := json.Marshal(archive.Case)
				if err != nil {
					s.storageError(w, err)
					return
				}
				b, err := casework.Verify(bytes.NewReader(frozen), s.caseSigningKey.Public().(ed25519.PublicKey))
				if err != nil {
					s.regressionError(w, r, defensereview.ErrRegressionIntegrity)
					return
				}
				current := false
				err = s.Store.Write(ctx, func(tx *sql.Tx) error {
					e := checkRegressionSource(ctx, tx, archive.Report, "run")
					if e != nil && !errors.Is(e, errSourceRevised) && !errors.Is(e, sql.ErrNoRows) {
						return e
					}
					current = e == nil
					return s.Store.Audit(ctx, tx, "regression_analysis", map[string]any{"regression_id": id, "revision": revision, "source_current": current})
				})
				if err != nil {
					s.storageError(w, err)
					return
				}
				api.JSON(w, 200, archive.Report.Analyze(b.Snapshot.Case.Created, current))
				return
			}
			if err = s.Store.Write(ctx, func(tx *sql.Tx) error {
				return s.Store.Audit(ctx, tx, "regression_read", map[string]any{"regression_id": id, "revision": revision, "case_export": exporting})
			}); err != nil {
				s.storageError(w, err)
				return
			}
			if exporting {
				raw, err := json.Marshal(archive.Case)
				if err != nil {
					s.storageError(w, err)
					return
				}
				b, err := casework.Verify(bytes.NewReader(raw), s.caseSigningKey.Public().(ed25519.PublicKey))
				if err != nil {
					s.regressionError(w, r, defensereview.ErrRegressionIntegrity)
					return
				}
				w.Header().Set("Content-Disposition", `attachment; filename="regression-case-`+id+`.json"`)
				api.JSON(w, 200, b)
				return
			}
			api.JSON(w, 200, archive.Report)
			return
		}
	}
	d := defensereview.Decision{Actor: "legacy:admin", Role: operator.Administrator, At: time.Now().UnixMilli()}
	if session, named := ctx.Value(operatorSessionKey{}).(operator.Session); named {
		d.Actor, d.Role = "operator:"+session.Account.ID, session.Account.Role
	}
	if id == "" {
		var in struct {
			CaseID    string `json:"case_id"`
			Event     string `json:"event_id"`
			Candidate string `json:"candidate"`
		}
		if !api.DecodeJSON(w, r, &in, api.MaxDocumentBody) {
			return
		}
		if in.Candidate == "" {
			in.Candidate = "access-control"
		}
		if !casework.ValidID(in.CaseID) || (in.Event != "" && !casework.ValidID(in.Event)) || !defensereview.ValidCandidate(in.Candidate) {
			api.Error(w, 422, "validation_failed")
			return
		}
		archive.Case, err = s.Store.ExportCase(ctx, in.CaseID, s.caseSigningKey)
		if err != nil {
			s.operationsError(w, err)
			return
		}
		d.Action = "create"
		archive.Report, err = defensereview.NewRegression(archive.Case, in.Event, in.Candidate, uuid.NewString(), d, s.caseSigningKey)
	} else {
		var in struct {
			Revision    int                             `json:"revision"`
			Action      string                          `json:"action"`
			ReleaseID   string                          `json:"release_id"`
			Observation string                          `json:"observation"`
			Field       *defensereview.FieldObservation `json:"field_observation"`
		}
		if !api.DecodeJSON(w, r, &in, api.MaxDocumentBody) {
			return
		}
		if archive.Report.Revision != in.Revision {
			api.Error(w, 409, "revision_conflict")
			return
		}
		d.Action, d.ReleaseID, d.Observation = in.Action, in.ReleaseID, in.Observation
		d.Field = in.Field
		if err = checkRegressionSource(ctx, s.Store.DB, archive.Report, d.Action); err == nil {
			archive.Report, err = archive.Report.Advance(ctx, archive.Case, d, s.caseSigningKey)
		}
	}
	if err == nil {
		err = s.saveRegression(ctx, &archive)
	}
	if err != nil {
		s.regressionError(w, r, err)
		return
	}
	api.JSON(w, 200, archive.Report)
}

func (s *Server) regressionError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errSourceRevised):
		api.Error(w, 409, "regression_case_revised")
	case errors.Is(err, sql.ErrNoRows):
		api.Error(w, 404, "regression_not_found")
	case errors.Is(err, defensereview.ErrRegressionState):
		api.Error(w, 409, "regression_state_conflict")
	case errors.Is(err, defensereview.ErrRegressionIntegrity):
		api.Error(w, 409, "regression_integrity")
	case errors.Is(err, defensereview.ErrRegressionRole):
		if e := s.operatorAudit(r.Context(), "operator_denied", r.Pattern); e != nil {
			s.storageError(w, e)
			return
		}
		api.Error(w, 403, "role_forbidden")
	default:
		s.operationsError(w, err)
	}
}

func (s *Server) decodeArchive(raw, id, caseID string, revision int, a *regressionArchive) error {
	if json.Unmarshal([]byte(raw), a) != nil || a.Report.ID != id || a.Report.CaseID != caseID ||
		a.Report.Revision != revision || a.Case.Digest != a.Report.CaseSHA || a.Case.Snapshot.Case.ID != caseID {
		return defensereview.ErrRegressionIntegrity
	}
	return a.Report.CheckSignature(s.caseSigningKey.Public().(ed25519.PublicKey))
}

// Re-check inside the same write transaction to cover concurrent withdrawal.
func checkRegressionSource(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, report defensereview.Regression, action string) error {
	switch action {
	case "create", "approve", "run", "signoff", "release":
		var current int
		if err := db.QueryRowContext(ctx, "SELECT revision FROM investigation_cases WHERE id=?", report.CaseID).Scan(&current); err != nil {
			return err
		}
		if current != report.CaseRevision {
			return errSourceRevised
		}
	}
	return nil
}

func (s *Server) saveRegression(ctx context.Context, a *regressionArchive) error {
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	report := a.Report
	return s.Store.Write(ctx, func(tx *sql.Tx) error {
		last := report.Events[len(report.Events)-1]
		if err := checkRegressionSource(ctx, tx, report, last.Action); err != nil {
			return err
		}
		if report.Revision == 1 {
			// Lookup and insert share the writer lock. Retries never reset an
			// existing decision or duplicate an already approved definition.
			var id, existing string
			var revision int
			err := tx.QueryRowContext(ctx, `SELECT id,revision,record FROM defense_regressions
                WHERE case_id=? AND json_extract(record,'$.report.input_sha256')=? LIMIT 1`,
				report.CaseID, report.InputSHA).Scan(&id, &revision, &existing)
			if err == nil {
				if err = s.decodeArchive(existing, id, report.CaseID, revision, a); err != nil {
					return err
				}
				return s.Store.Audit(ctx, tx, "regression_reused", map[string]any{"regression_id": id, "revision": revision})
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO defense_regressions(id,case_id,revision,record) VALUES(?,?,?,?)",
				report.ID, report.CaseID, report.Revision, string(raw)); err != nil {
				return err
			}
		} else {
			result, err := tx.ExecContext(ctx, "UPDATE defense_regressions SET record=?,revision=? WHERE id=? AND case_id=? AND revision=?",
				string(raw), report.Revision, report.ID, report.CaseID, report.Revision-1)
			if err != nil {
				return err
			}
			changed, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if changed != 1 {
				return defensereview.ErrRegressionState
			}
		}

		return s.Store.Audit(ctx, tx, "regression_"+last.Action, map[string]any{
			"regression_id": report.ID, "case_id": report.CaseID, "case_snapshot_sha256": report.CaseSHA,
			"revision": report.Revision, "run": report.Runs, "verdict": report.Verdict, "input_sha256": report.InputSHA,
			"release_id": last.ReleaseID, "observation": last.Observation, "report_signature": report.Signature,
			"field_observation": last.Field,
		})
	})
}

func (s *Server) listRegressions(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	caseID := q.Get("case_id")
	limit, e1 := queryInt(q.Get("limit"), 20, 1, 100)
	offset, e2 := queryInt(q.Get("offset"), 0, 0, 10000)
	if err != nil || e1 != nil || e2 != nil || (caseID != "" && !casework.ValidID(caseID)) {
		api.Error(w, 422, "validation_failed")
		return
	}
	for name, values := range q {
		if (name != "case_id" && name != "limit" && name != "offset") || len(values) != 1 || values[0] == "" {
			api.Error(w, 422, "validation_failed")
			return
		}
	}
	rows, err := s.Store.DB.QueryContext(r.Context(), `SELECT id,case_id,revision,record FROM defense_regressions
        WHERE (?='' OR case_id=?) ORDER BY rowid DESC LIMIT ? OFFSET ?`, caseID, caseID, limit, offset)
	if err != nil {
		s.storageError(w, err)
		return
	}
	defer rows.Close()
	items := []defensereview.Summary{}
	for rows.Next() {
		var id, c, raw string
		var revision int
		if err := rows.Scan(&id, &c, &revision, &raw); err != nil {
			s.storageError(w, err)
			return
		}
		var a regressionArchive
		if err := s.decodeArchive(raw, id, c, revision, &a); err != nil {
			s.regressionError(w, r, err)
			return
		}
		items = append(items, a.Report.Summary)
	}
	if err := rows.Err(); err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, map[string]any{"items": items, "limit": limit, "offset": offset, "signing_available": true})
}
