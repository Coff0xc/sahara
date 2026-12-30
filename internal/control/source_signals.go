package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/investigation"
	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/sourcecontext"
)

// Normal path reads never touch sealed evidence or address references.
func sessionSignalsTx(ctx context.Context, tx *sql.Tx, sessionID string) (sourcecontext.Report, error) {
	var protocol string
	events := make([]sourcecontext.Event, 0, 32)
	err := tx.QueryRowContext(ctx, "SELECT transport FROM sessions WHERE id=?", sessionID).Scan(&protocol)
	if errors.Is(err, sql.ErrNoRows) {
		return sourcecontext.Report{}, investigation.ErrNotFound
	}
	if err != nil {
		return sourcecontext.Report{}, err
	}
	// Extract only the two opt-in enums from a successful first business
	// write. Never load response bodies, session keys, addresses or headers.
	rows, err := tx.QueryContext(ctx, `SELECT seq,created,method,signals,
   CASE WHEN target='job_review_receipt' OR (target='simflow' AND method='POST' AND json_valid(response)
     AND json_extract(response,'$.simflow.entry')='mcp') THEN 1 ELSE 0 END,
   CASE WHEN method='POST' AND target='simflow' AND json_valid(response)
      AND json_extract(response,'$.simflow.kind')='business'
      AND json_extract(response,'$.simflow.entry')='http'
      AND json_extract(response,'$.simflow.group') IN ('manufacturing','logistics','hospitality','support','commerce','operations')
      AND json_extract(response,'$.simflow.action') NOT IN ('list','history','transition','')
      AND json_extract(response,'$.simflow.code')='ok'
      AND json_extract(response,'$.simflow.status')=200
      AND json_type(response,'$.simflow.replayed')='false'
      AND json_extract(response,'$.simflow.self_language') IN ('match','mismatch','unknown')
      AND json_extract(response,'$.simflow.self_time') IN ('match','mismatch','unknown')
    THEN json_extract(response,'$.simflow.self_language') || '/' || json_extract(response,'$.simflow.self_time') ELSE '' END
   FROM events WHERE session_id=? ORDER BY seq DESC LIMIT 257`, sessionID)
	if err != nil {
		return sourcecontext.Report{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var e sourcecontext.Event
		var raw, pair string
		if err := rows.Scan(&e.Seq, &e.At, &e.Method, &raw, &e.MCP, &pair); err != nil {
			return sourcecontext.Report{}, err
		}
		e.Language, e.Clock, _ = strings.Cut(pair, "/")
		if err := json.Unmarshal([]byte(raw), &e.Signals); err != nil {
			return sourcecontext.Report{}, err
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return sourcecontext.Report{}, err
	}
	truncated := len(events) > 256
	events = events[:min(len(events), 256)]
	slices.Reverse(events)
	return sourcecontext.Session(protocol, events, truncated, time.Now().UTC()), nil
}

// This branch uses the existing source-identity route and its object-specific
// evidence grant. The client cannot supply a peer, session claim or lookup key.
func (s *Server) sourceSignals(w http.ResponseWriter, r *http.Request, sessionID string) {
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		api.Error(w, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	local, enabled := s.sourceContext.(*sourcecontext.Local)
	var report sourcecontext.Report
	var event string
	err := s.Store.Read(r.Context(), func(tx *sql.Tx) error {
		var err error
		// Enterprise original-evidence grants do not grant investigation
		// permission. Never include the analyst's event projection there.
		if s.Config.EnterprisePolicyFile != "" {
			report = sourcecontext.EgressReport(time.Now().UTC())
			var present int
			err = tx.QueryRowContext(r.Context(), "SELECT 1 FROM sessions WHERE id=?", sessionID).Scan(&present)
			if errors.Is(err, sql.ErrNoRows) {
				return investigation.ErrNotFound
			}
		} else {
			report, err = sessionSignalsTx(r.Context(), tx, sessionID)
		}
		if err != nil || !enabled {
			return err
		}
		err = tx.QueryRowContext(r.Context(), `SELECT v.id FROM events v JOIN event_evidence e ON e.event_id=v.id
		WHERE v.session_id=? AND e.source_ref!='' ORDER BY v.seq DESC LIMIT 1`, sessionID).Scan(&event)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		s.investigationError(w, err)
		return
	}
	if !enabled {
		report.Egress("disabled")
	} else if event == "" {
		report.Egress("unavailable")
	} else {
		// Revalidate the representative inside the audited evidence transaction.
		result, err := s.Investigation.SingleSourceForContext(r.Context(), sessionID, event)
		if err != nil {
			s.investigationError(w, err)
			return
		}
		report.Egress(result.Status)
		if result.Status == "available" && len(result.Items) == 1 {
			item := result.Items[0]
			if item.EventID != event || privacy.Digest(s.Config.PrivacyKey, "source-v1:"+item.PeerIP, 32) != item.SourceRef {
				api.Error(w, http.StatusServiceUnavailable, "evidence_integrity_failed")
				return
			}
			now := time.Now().UTC()
			report.CheckedAt = now.Unix()
			local.AppendLocal(&report, s.Config.EnterpriseSite, sessionID, event, item.SourceRef, item.PeerIP, item.ObservedAt, now)
		}
	}
	api.JSON(w, http.StatusOK, report)
}
