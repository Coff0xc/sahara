package control

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/siemimport"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/trial"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

func validSourceChange(id string, d store.SourceDecision) bool {
	if !casework.ValidID(d.Operation) || d.Revision < 1 {
		return false
	}
	if d.Action == "withdraw" {
		return casework.ValidID(d.Withdraws) && d.Kind == "" && d.Event == "" && d.Source == "" && d.Record == "" && d.Digest == "" && d.Analysis == nil
	}
	if d.Action != "associate" || d.Withdraws != "" || !casework.ValidID(d.Event) || !casework.ValidID(d.Record) || !trialprotocol.ValidSHA256(d.Digest) {
		return false
	}
	if d.Kind == "sample_analysis" {
		a := d.Analysis
		return a != nil && a.Valid() && a.ID == d.Record && a.Event == d.Event && a.Case == id && a.Sample == d.Digest && a.Analyst == d.Source
	}
	if d.Analysis != nil {
		return false
	}
	switch d.Kind {
	case "external_observation", "sample_digest":
		return casework.ValidID(d.Source)
	case "trial_report", "regression":
		return d.Source == ""
	default:
		return false
	}
}

// Re-read the original independent ledger. A verified digest establishes
// the referenced bytes, never the analyst's proposed causal relationship.
func (s *Server) sourceState(ctx context.Context, c casework.Case, d store.SourceDecision) string {
	switch d.Kind {
	case "external_observation":
		ref, err := siemimport.Lookup(ctx, s.externalDirectory(), d.Source, d.Record)
		if err != nil {
			return "external_unavailable"
		}
		if ref.Receipt.SHA256 != d.Digest {
			return "digest_mismatch"
		}
		if ref.State == "retention_pruned" {
			return "retention_pruned"
		}
		if ref.Receipt.Verification == "retained_digest_verified" {
			return "retained_digest_verified"
		}
	case "trial_report":
		path := filepath.Join(s.Config.StateDir, "trials.db")
		if _, err := os.Stat(path); err != nil {
			return "trial_unavailable"
		}
		db, err := trial.OpenController(ctx, path, []byte(s.Config.AuditKey))
		if err != nil {
			return "trial_unavailable"
		}
		defer db.Close()
		raw, err := db.Export(ctx, d.Record)
		if err != nil {
			return "trial_unavailable"
		}
		if trialprotocol.HashHex(raw) != d.Digest {
			return "digest_mismatch"
		}
		return "sealed_report_verified"
	case "regression":
		if len(s.caseSigningKey) != ed25519.PrivateKeySize {
			return "regression_unavailable"
		}
		var revision int
		var raw string
		var a regressionArchive
		err := s.Store.DB.QueryRowContext(ctx, "SELECT revision,record FROM defense_regressions WHERE id=? AND case_id=?", d.Record, c.ID).Scan(&revision, &raw)
		if err != nil || s.decodeArchive(raw, d.Record, c.ID, revision, &a) != nil {
			return "regression_unavailable"
		}
		// The signed report commits to the original case digest, but that
		// commitment alone cannot authenticate the retained case snapshot.
		frozen, err := json.Marshal(a.Case)
		if err != nil {
			return "regression_unavailable"
		}
		if _, err := casework.Verify(bytes.NewReader(frozen), s.caseSigningKey.Public().(ed25519.PublicKey)); err != nil {
			return "regression_unavailable"
		}
		if a.Report.InputSHA != d.Digest || a.Report.Selected != d.Event {
			return "binding_mismatch"
		}
		if a.Report.CaseRevision != c.Revision {
			return "case_revised"
		}
		return "signed_input_verified"
	case "sample_digest", "sample_analysis":
		// The offline vault and its local key stay outside the center.
		return "custody_unverified"
	}
	return "unknown"
}

func (s *Server) caseSources(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	q, ok := externalQuery(r, "offset", "limit", "watermark")
	limit, e1 := queryInt(q.Get("limit"), 20, 1, 50)
	offset, e2 := queryInt(q.Get("offset"), 0, 0, 2*casework.MaxSources)
	watermark := q.Get("watermark")
	if !ok || e1 != nil || e2 != nil || !casework.ValidID(id) || q.Has("watermark") && !trialprotocol.ValidSHA256(watermark) || (r.Method == "POST" && len(q) > 0) {
		api.Error(w, 422, "validation_failed")
		return
	}
	ctx := r.Context()
	var change *store.SourceDecision
	conflict := func(reason string) {
		// Keep rejected assertions out of the accepted evidence history.
		// Record bounded references, never an unverified analysis payload.
		err := s.Store.Write(ctx, func(tx *sql.Tx) error {
			return s.Store.Audit(ctx, tx, "case_source_conflict", map[string]any{
				"case_id": id, "revision": change.Revision, "operation_id": change.Operation, "kind": change.Kind,
				"event_id": change.Event, "source_id": change.Source, "record_id": change.Record,
				"sha256": change.Digest, "withdraws": change.Withdraws, "reason": reason,
			})
		})
		if err != nil {
			s.storageError(w, err)
			return
		}
		api.Error(w, http.StatusConflict, reason)
	}
	if r.Method == http.MethodPost {
		change = &store.SourceDecision{}
		if !api.DecodeJSON(w, r, change, 4096) {
			return
		}
		if !validSourceChange(id, *change) {
			api.Error(w, 422, "invalid_source_reference")
			return
		}
		if change.Action == "associate" {
			session := ctx.Value(operatorSessionKey{}).(operator.Session)
			if change.Kind == "trial_report" && session.Account.Role != operator.Administrator {
				if err := s.operatorAudit(ctx, "operator_denied", r.Pattern); err != nil {
					s.storageError(w, err)
					return
				}
				api.Error(w, 403, "role_forbidden")
				return
			}
			switch s.sourceState(ctx, casework.Case{ID: id, Revision: change.Revision}, *change) {
			case "retained_digest_verified", "sealed_report_verified", "signed_input_verified", "custody_unverified":
			default:
				conflict("source_not_verified")
				return
			}
		}
	}
	record, history, currentWatermark, err := s.Store.CaseSources(ctx, id, change, watermark)
	if change != nil && errors.Is(err, store.ErrStateConflict) {
		conflict("operation_conflict")
		return
	}
	if errors.Is(err, store.ErrCaseSourceIntegrity) {
		api.Error(w, 409, "audit_integrity_failed")
		return
	}
	if errors.Is(err, store.ErrCaseSourceWatermark) {
		api.Error(w, 409, "case_source_watermark_mismatch")
		return
	}
	if err != nil {
		s.operationsError(w, err)
		return
	}
	if change != nil {
		api.JSON(w, http.StatusCreated, map[string]any{"case_id": id, "revision": record.Revision, "operation_id": change.Operation})
		return
	}
	total := len(history)
	items := make([]store.SourceReceipt, 0, limit)
	for index := total - offset - 1; index >= 0 && len(items) < limit; index-- {
		item := history[index]
		if item.State == "" {
			item.State = s.sourceState(ctx, record, item.SourceDecision)
		}
		items = append(items, item)
	}
	consistency := "current_unpinned"
	if watermark != "" {
		consistency = "watermark_matched"
	}
	api.JSON(w, 200, map[string]any{"case_id": id, "revision": record.Revision, "items": items, "total": total, "offset": offset, "limit": limit,
		"watermark": currentWatermark, "page_consistency": consistency, "scope": "review_references", "audit_valid": true})
}
