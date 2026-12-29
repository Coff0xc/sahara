package control

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/siemimport"
)

const externalBase = "/api/v1/external-observations"

func (s *Server) externalObservationRoutes(mux *http.ServeMux) {
	mux.Handle("GET "+externalBase+"/sources", s.admin(http.HandlerFunc(s.externalSources)))
	mux.Handle("GET "+externalBase+"/{source}/records", s.admin(http.HandlerFunc(s.externalRecords)))
	mux.Handle("GET "+externalBase+"/{source}/records/{event}", s.admin(http.HandlerFunc(s.externalReference)))
	mux.Handle("POST "+externalBase+"/import", s.admin(http.HandlerFunc(s.externalImport)))
	mux.Handle("POST "+externalBase+"/reconcile", s.admin(http.HandlerFunc(s.reconcileReceiver)))
	mux.Handle("GET "+externalBase+"/intelligence", s.admin(http.HandlerFunc(s.intelligence)))
	mux.Handle("POST "+externalBase+"/intelligence", s.admin(http.HandlerFunc(s.intelligence)))
	mux.Handle("POST "+externalBase+"/prune", s.admin(http.HandlerFunc(s.externalPrune)))
}

func (s *Server) externalDirectory() string {
	return filepath.Join(s.Config.StateDir, "external-observations")
}

func externalQuery(r *http.Request, allowed ...string) (url.Values, bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(r.URL.RawQuery) > 400 {
		return nil, false
	}
	for k, v := range q {
		found := false
		for _, a := range allowed {
			if k == a {
				found = true
				break
			}
		}
		if !found || len(v) != 1 || v[0] == "" {
			return nil, false
		}
	}
	return q, true
}

func externalLimit(q url.Values) (int, bool) {
	if !q.Has("limit") {
		return 50, true
	}
	n, err := strconv.Atoi(q.Get("limit"))
	return n, err == nil && n >= 1 && n <= siemimport.MaxPage
}

func (s *Server) externalAudit(ctx context.Context, action string, detail map[string]any) error {
	return s.Store.Write(ctx, func(tx *sql.Tx) error { return s.Store.Audit(ctx, tx, action, detail) })
}

func (s *Server) externalError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, siemimport.ErrInput):
		api.Error(w, 422, "invalid_external_observation")
	case errors.Is(err, siemimport.ErrConflict):
		api.Error(w, 409, "external_observation_conflict")
	case errors.Is(err, siemimport.ErrNotFound):
		api.Error(w, 404, "not_found")
	default:
		s.storageError(w, err)
	}
}

func (s *Server) externalSources(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q, ok := externalQuery(r, "after", "limit")
	limit, valid := externalLimit(q)
	if !ok || !valid {
		s.externalError(w, siemimport.ErrInput)
		return
	}
	page, err := siemimport.Sources(r.Context(), s.externalDirectory(), q.Get("after"), limit)
	if err != nil {
		s.externalError(w, err)
		return
	}
	if err := s.externalAudit(r.Context(), "external_observations_read", map[string]any{"view": "sources", "count": len(page.Items)}); err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, struct {
		siemimport.SourcePage
		RetentionDays   int  `json:"retention_days"`
		ArchiveRequired bool `json:"retention_archive_required"`
	}{page, s.Config.RetentionDays, s.Config.RetentionArchiveRequired})
}

func (s *Server) externalRecords(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q, ok := externalQuery(r, "after", "limit")
	limit, valid := externalLimit(q)
	after := int64(0)
	if q.Has("after") {
		var err error
		after, err = strconv.ParseInt(q.Get("after"), 10, 64)
		valid = valid && err == nil
	}
	if !ok || !valid {
		s.externalError(w, siemimport.ErrInput)
		return
	}
	source := r.PathValue("source")
	page, err := siemimport.Records(r.Context(), s.externalDirectory(), source, after, limit)
	if err != nil {
		s.externalError(w, err)
		return
	}
	if err := s.externalAudit(r.Context(), "external_observations_read", map[string]any{"view": "records", "source_id": source, "after": after, "count": len(page.Items)}); err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, page)
}

func (s *Server) externalReference(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if _, ok := externalQuery(r); !ok {
		s.externalError(w, siemimport.ErrInput)
		return
	}
	ref, err := siemimport.Lookup(r.Context(), s.externalDirectory(), r.PathValue("source"), r.PathValue("event"))
	if err != nil {
		s.externalError(w, err)
		return
	}
	if err := s.externalAudit(r.Context(), "external_observations_read", map[string]any{"view": "reference", "source_id": ref.Source, "event_id": ref.ID, "state": ref.State}); err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, ref)
}

func (s *Server) externalImport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q, ok := externalQuery(r, "source", "authorization", "approved", "format", "preview", "supplement")
	supplement := q.Get("supplement") == "true"
	preview := q.Get("preview") == "true"
	if q.Has("supplement") && !supplement || q.Has("preview") && !preview || !ok || q.Get("approved") != "true" {
		s.externalError(w, siemimport.ErrInput)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, siemimport.MaxBytes))
	if err != nil {
		s.externalError(w, siemimport.ErrInput)
		return
	}
	check := siemimport.ProjectionCheck{Fields: []string{"event_id", "sequence", "observed_at", "protocol", "outcome"}}
	if format := q.Get("format"); format != "" {
		raw, err = siemimport.Project(bytes.NewReader(raw), format, q.Get("source"), q.Get("authorization"), &check)
		if err != nil {
			if preview {
				api.JSON(w, 200, map[string]any{"valid": false, "mapping": check})
				return
			}
			s.externalError(w, err)
			return
		}
	}
	b, err := siemimport.Decode(bytes.NewReader(raw), q.Get("source"), q.Get("authorization"))
	if err != nil {
		s.externalError(w, err)
		return
	}
	if preview {
		var parent string
		if supplement {
			candidate, e := siemimport.Supplement(r.Context(), s.externalDirectory(), b.Source, b.Authorization, bytes.NewReader(raw), time.Now(), true)
			if e != nil {
				s.externalError(w, e)
				return
			}
			parent = candidate.Parent
		}
		unknown := 0
		for _, e := range b.Events {
			if e.Outcome == "unknown" {
				unknown++
			}
		}
		api.JSON(w, 200, map[string]any{"valid": true, "mapping": check, "preview": b.Events[:min(5, len(b.Events))], "unknown": unknown, "records": len(b.Events), "gaps": b.Through - b.First + 1 - int64(len(b.Events)), "supplements_batch_sha256": parent})
		return
	}
	detail := map[string]any{"source_id": b.Source, "authorization_id": b.Authorization, "first_sequence": b.First, "through_sequence": b.Through, "records": len(b.Events)}
	if format := q.Get("format"); format != "" {
		detail["projection"] = format
	}
	if supplement {
		detail["supplement"] = true
	}
	if err := s.externalAudit(r.Context(), "external_observation_import_requested", detail); err != nil {
		s.storageError(w, err)
		return
	}
	var receipt siemimport.Receipt
	if supplement {
		receipt, err = siemimport.Supplement(r.Context(), s.externalDirectory(), b.Source, b.Authorization, bytes.NewReader(raw), time.Now(), false)
		detail["supplements_batch_sha256"] = receipt.Parent
	} else {
		receipt, err = siemimport.Import(r.Context(), s.externalDirectory(), b.Source, b.Authorization, bytes.NewReader(raw), time.Now())
	}
	if err != nil {
		s.externalError(w, err)
		return
	}
	detail["batch_sha256"], detail["replay"] = receipt.SHA256, receipt.Replay
	if err := s.externalAudit(r.Context(), "external_observation_imported", detail); err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 201, receipt)
}

func (s *Server) pruneExternal(ctx context.Context, now time.Time) (siemimport.RetentionResult, error) {
	if s.Config.RetentionArchiveRequired {
		return siemimport.RetentionResult{}, siemimport.ErrConflict
	}
	out, err := siemimport.Prune(ctx, s.externalDirectory(), now, s.Config.RetentionDays, func(result siemimport.RetentionResult) error {
		return s.externalAudit(ctx, "external_observation_retention_prepared", map[string]any{"accepted_before": result.Cutoff.Format(time.RFC3339Nano), "records": result.Records, "batches": result.Batches})
	})
	if err != nil || out.Records == 0 {
		return out, err
	}
	err = s.externalAudit(ctx, "external_observation_retention_pruned", map[string]any{"accepted_before": out.Cutoff.Format(time.RFC3339Nano), "records": out.Records, "batches": out.Batches})
	return out, err
}

func (s *Server) maintainExternalObservations(ctx context.Context, now time.Time) {
	if _, err := s.pruneExternal(ctx, now); err != nil {
		slog.Error("external_observation_retention_failed", "component", "control")
	}
}

func (s *Server) externalPrune(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q, ok := externalQuery(r, "confirmed")
	if !ok || q.Get("confirmed") != "true" {
		s.externalError(w, siemimport.ErrInput)
		return
	}
	out, err := s.pruneExternal(r.Context(), time.Now())
	if err != nil {
		s.externalError(w, err)
		return
	}
	api.JSON(w, 200, out)
}
