package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

// Event references survive retention long enough to explain the gap. Never
// copy a proof, response, session key, address, or evidence envelope here.
// The signed audit sequence, not a clock or an SQLite row count, orders writes.
const workflowInvestigationSchema = `CREATE TABLE IF NOT EXISTS workflow_investigation_revisions (
 watermark INTEGER PRIMARY KEY REFERENCES audit(id),
 origin_event TEXT NOT NULL, generation INTEGER NOT NULL CHECK(generation>0),
 revision INTEGER NOT NULL CHECK(revision>0), destination_event TEXT NOT NULL,
 node_id TEXT NOT NULL, status TEXT NOT NULL CHECK(status IN ('missing','confirmed','review')),
 reason TEXT NOT NULL, recorded_at REAL NOT NULL,
 UNIQUE(origin_event,generation,revision)
);`

type WorkflowInvestigationRevision struct {
	Watermark        int64   `json:"watermark"`
	OriginEvent      string  `json:"origin_event"`
	Generation       int     `json:"generation"`
	Revision         int     `json:"revision"`
	DestinationEvent string  `json:"destination_event"`
	NodeID           string  `json:"node_id"`
	Status           string  `json:"status"`
	Reason           string  `json:"reason"`
	RecordedAt       float64 `json:"recorded_at"`
}

const investigationColumns = "watermark,origin_event,generation,revision,destination_event,node_id,status,reason,recorded_at"

func (r *WorkflowInvestigationRevision) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&r.Watermark, &r.OriginEvent, &r.Generation, &r.Revision, &r.DestinationEvent, &r.NodeID, &r.Status, &r.Reason, &r.RecordedAt)
}

func hasInvestigations(ctx context.Context, db retentionReader) (bool, error) {
	var present bool
	err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='workflow_investigation_revisions')").Scan(&present)
	if err != nil || present {
		return present, err
	}
	var expected bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM audit WHERE action IN ('workflow_investigation_recorded','workflow_investigation_retired'))").Scan(&expected); err != nil {
		return false, err
	}
	if expected {
		return false, ErrWorkflowInvestigationAuthority
	}
	return false, nil
}

func (s *Store) ensureInvestigations(ctx context.Context, tx *sql.Tx) error {
	if _, err := hasInvestigations(ctx, tx); err != nil {
		return err
	}
	return s.managementSchema(ctx, tx, workflowInvestigationSchema+investigationScopeIndexSQL, "workflow_investigation_revisions")
}

func (s *Store) WorkflowInvestigation(ctx context.Context, origin string, generation int, watermark int64) ([]WorkflowInvestigationRevision, error) {
	if origin == "" || generation < 1 || watermark < 0 {
		return nil, sql.ErrNoRows
	}
	return s.investigations(ctx, &investigationHistoryScope{origin, generation, watermark}, "WHERE origin_event=?1 AND generation=?2 AND (?3=0 OR watermark<=?3) ORDER BY revision", origin, generation, watermark)
}

func (s *Store) WorkflowInvestigationPage(ctx context.Context, before int64, limit int) ([]WorkflowInvestigationRevision, error) {
	if before < 0 || limit < 1 || limit > 200 {
		return nil, sql.ErrNoRows
	}
	if before == 0 {
		return s.investigations(ctx, nil, "ORDER BY watermark DESC LIMIT ?", limit)
	}
	return s.investigations(ctx, nil, "WHERE watermark<? ORDER BY watermark DESC LIMIT ?", before, limit)
}

// WorkflowInvestigationAt separates the signed knowledge sequence from the
// effective time already recorded in each revision. The latter is the
// time assigned to the local conclusion, not an independent proof of an
// external observation. A late correction may have an earlier effective time.
type WorkflowInvestigationPoint struct {
	EffectiveAt         float64                        `json:"effective_at"`
	KnowledgeWatermark  int64                          `json:"knowledge_watermark"`
	State               string                         `json:"state"`
	HistoryAvailability string                         `json:"history_availability"`
	Decision            *WorkflowInvestigationRevision `json:"decision,omitempty"`
}

var ErrWorkflowInvestigationPoint = errors.New("invalid investigation query time or knowledge watermark")

func (s *Store) WorkflowInvestigationAt(ctx context.Context, origin string, generation int, watermark int64, effectiveAt float64) (WorkflowInvestigationPoint, error) {
	if origin == "" || generation < 1 || watermark < 0 || effectiveAt < 0 || math.IsNaN(effectiveAt) || math.IsInf(effectiveAt, 0) {
		return WorkflowInvestigationPoint{}, ErrWorkflowInvestigationPoint
	}
	point := WorkflowInvestigationPoint{EffectiveAt: effectiveAt, State: "unknown", HistoryAvailability: investigationHistoryUnknown}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		exists, err := hasInvestigations(ctx, tx)
		if err != nil {
			return err
		}
		if err := s.verifyInvestigationAudit(ctx, tx); err != nil {
			return err
		}
		var head int64
		if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(id),0) FROM audit").Scan(&head); err != nil {
			return err
		}
		if watermark > head {
			return ErrWorkflowInvestigationPoint
		}
		point.KnowledgeWatermark = watermark
		if watermark == 0 {
			point.KnowledgeWatermark = head
		}
		if !exists {
			return nil
		}
		if _, err := s.verifiedInvestigationHead(ctx, tx, origin, generation); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				point.HistoryAvailability, err = s.missingInvestigationStatus(ctx, tx, origin, generation, point.KnowledgeWatermark)
				return err
			}
			return err
		}
		point.HistoryAvailability = "retained"
		var chosen WorkflowInvestigationRevision
		err = chosen.scan(tx.QueryRowContext(ctx, `SELECT `+investigationColumns+`
 FROM workflow_investigation_revisions
 WHERE origin_event=? AND generation=? AND watermark<=? AND recorded_at<=?
 ORDER BY revision DESC LIMIT 1`, origin, generation, point.KnowledgeWatermark, effectiveAt))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		point.State, point.Decision = "known", &chosen
		return nil
	})
	if err != nil {
		return WorkflowInvestigationPoint{}, err
	}
	return point, nil
}

type investigationHistoryScope struct {
	origin     string
	generation int
	watermark  int64
}

func (s *Store) investigations(ctx context.Context, scope *investigationHistoryScope, filter string, args ...any) ([]WorkflowInvestigationRevision, error) {
	out := []WorkflowInvestigationRevision{}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		if exists, err := hasInvestigations(ctx, tx); err != nil || !exists {
			return err
		}
		if err := s.verifyInvestigationAudit(ctx, tx); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT "+investigationColumns+" FROM workflow_investigation_revisions "+filter, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r WorkflowInvestigationRevision
			if err := r.scan(rows); err != nil {
				return err
			}
			out = append(out, r)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		if len(out) == 0 && scope != nil {
			// A pinned query can legitimately precede the first recorded
			// revision. An entirely missing previously recorded history must
			// instead have a verified retirement declaration.
			_, err := s.verifiedInvestigationHead(ctx, tx, scope.origin, scope.generation)
			if errors.Is(err, sql.ErrNoRows) {
				state, err := s.missingInvestigationStatus(ctx, tx, scope.origin, scope.generation, scope.watermark)
				if err != nil {
					return err
				}
				if state == investigationHistoryUnavailable {
					return ErrWorkflowInvestigationAuthority
				}
				return nil
			}
			return err
		}
		type group struct {
			origin     string
			generation int
		}
		verified := make(map[group]bool)
		for _, revision := range out {
			key := group{revision.OriginEvent, revision.Generation}
			if verified[key] {
				continue
			}
			if _, err := s.verifiedInvestigationHead(ctx, tx, key.origin, key.generation); err != nil {
				return err
			}
			verified[key] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) appendInvestigation(ctx context.Context, tx *sql.Tx, r WorkflowInvestigationRevision, status, reason string, at float64) error {
	if r.Watermark != 0 {
		head, err := s.verifiedInvestigationHead(ctx, tx, r.OriginEvent, r.Generation)
		if err != nil {
			return err
		}
		// Reconciliation may fill the previously missing destination from a
		// verified receipt. No other predecessor state may change implicitly.
		original := r
		original.DestinationEvent = head.DestinationEvent
		if original != head || r.DestinationEvent != head.DestinationEvent && (head.Status != "missing" || status != "confirmed" || reason != "evidence_supplemented") {
			return ErrWorkflowInvestigationAuthority
		}
	} else {
		if r.Revision != 0 {
			return ErrWorkflowInvestigationAuthority
		}
		state, err := s.missingInvestigationStatus(ctx, tx, r.OriginEvent, r.Generation, 0)
		if err != nil {
			return err
		}
		if state != investigationHistoryUnknown {
			return ErrWorkflowInvestigationAuthority
		}
	}
	if r.Status == "review" || r.Status == status && r.Reason == reason {
		return nil
	}
	r.Status, r.Reason, r.RecordedAt = status, reason, at
	r.Revision++
	// Bind the revision and its predecessor without retaining event IDs in
	// the permanent audit chain after the investigation itself ages out.
	record, err := json.Marshal(r)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(record)
	if err := s.Audit(ctx, tx, "workflow_investigation_recorded", map[string]any{
		"revision_sha256": hex.EncodeToString(digest[:]),
		"generation":      r.Generation, "revision": r.Revision, "reason": r.Reason, "status": r.Status, "previous_watermark": r.Watermark,
		"origin_commitment": s.investigationOriginCommitment(r.OriginEvent),
	}); err != nil {
		return err
	}
	var watermark int64
	if err := tx.QueryRowContext(ctx, "SELECT max(id) FROM audit").Scan(&watermark); err != nil {
		return err
	}
	if watermark <= r.Watermark {
		return ErrWorkflowInvestigationAuthority
	}
	result, err := tx.ExecContext(ctx, "INSERT INTO workflow_investigation_revisions ("+investigationColumns+") VALUES (?,?,?,?,?,?,?,?,?)",
		watermark, r.OriginEvent, r.Generation, r.Revision, r.DestinationEvent, r.NodeID, r.Status, r.Reason, r.RecordedAt)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrWorkflowInvestigationAuthority
	}
	var stored WorkflowInvestigationRevision
	if err := stored.scan(tx.QueryRowContext(ctx, "SELECT "+investigationColumns+" FROM workflow_investigation_revisions WHERE watermark=?", watermark)); err != nil {
		return err
	}
	r.Watermark = watermark
	if stored != r {
		return ErrWorkflowInvestigationAuthority
	}
	if _, err := s.verifyInvestigationReceipt(ctx, tx, stored); err != nil {
		return err
	}
	return s.invalidateInvestigationTimeline(ctx, tx, stored)
}

// InsertHandoffTx freezes the node generation at issuance, while it is
// knowable. Never label a pre-upgrade handoff with today's registration.
func (s *Store) InsertHandoffTx(ctx context.Context, tx *sql.Tx, h Handoff, now float64) error {
	res, err := insertHandoff(ctx, tx, h)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if err := s.ensureInvestigations(ctx, tx); err != nil {
		return err
	}
	var generation int
	if err := tx.QueryRowContext(ctx, "SELECT version FROM nodes WHERE id=?", h.NodeID).Scan(&generation); err != nil {
		return err
	}
	_, err = s.verifiedInvestigationHead(ctx, tx, h.Origin, generation)
	if errors.Is(err, sql.ErrNoRows) {
		r := WorkflowInvestigationRevision{OriginEvent: h.Origin, NodeID: h.NodeID, Generation: generation}
		return s.appendInvestigation(ctx, tx, r, "missing", "destination_missing", now)
	}
	return err
}

// This is an investigation decision. It cannot refund a spent reference.
func (s *Store) WithdrawWorkflowEvidence(ctx context.Context, origin string, generation int, at time.Time) error {
	if at.IsZero() {
		return sql.ErrNoRows
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		if exists, err := hasInvestigations(ctx, tx); err != nil {
			return err
		} else if !exists {
			return sql.ErrNoRows
		}
		r, err := s.verifiedInvestigationHead(ctx, tx, origin, generation)
		if err != nil {
			return err
		}
		if r.Status != "confirmed" && r.Reason != "evidence_withdrawn" {
			return sql.ErrNoRows
		}
		return s.appendInvestigation(ctx, tx, r, "review", "evidence_withdrawn", model.Epoch(at))
	})
}

// RecordWorkflowReceipt records a trusted import's missing upstream event.
// The origin ID is a lookup hint only. A match requires a subsequent local
// redemption and the actual event on each end. This never redeems a token.
func (s *Store) RecordWorkflowReceipt(ctx context.Context, origin, destination, node string, generation int, at time.Time) error {
	if origin == destination || uuid.Validate(origin) != nil || uuid.Validate(destination) != nil || generation < 1 || at.IsZero() {
		return sql.ErrNoRows
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		var verified bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM events d JOIN event_evidence v ON d.id=v.event_id JOIN nodes n ON n.id=v.node_id
 WHERE d.id=? AND n.id=? AND n.version=? AND n.revoked=0 AND v.sealed<>''
 AND EXISTS(SELECT 1 FROM json_each(d.signals) WHERE value IN (?,?)))`,
			destination, node, generation, job.SSHJoined, job.MCPJoined).Scan(&verified); err != nil {
			return err
		}
		if !verified {
			return sql.ErrNoRows
		}
		if err := s.ensureInvestigations(ctx, tx); err != nil {
			return err
		}
		r, err := s.verifiedInvestigationHead(ctx, tx, origin, generation)
		if err == nil {
			if r.NodeID != node || r.DestinationEvent != destination {
				return sql.ErrNoRows
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var found bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM events WHERE id=?)", origin).Scan(&found); err != nil {
			return err
		}
		if found {
			return sql.ErrNoRows
		}
		r = WorkflowInvestigationRevision{OriginEvent: origin, DestinationEvent: destination, Generation: generation, NodeID: node}
		return s.appendInvestigation(ctx, tx, r, "missing", "origin_missing", model.Epoch(at))
	})
}

func (s *Store) observeWorkflowReceipt(ctx context.Context, tx *sql.Tx, e Event) error {
	if !slices.Contains(e.Signals, job.SSHJoined) && !slices.Contains(e.Signals, job.MCPJoined) {
		return nil
	}
	var origin string
	err := tx.QueryRowContext(ctx, "SELECT origin_event FROM workflow_handoffs WHERE redeemed_event=?", e.ID).Scan(&origin)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.reconcileInvestigations(ctx, tx, origin, e.Created)
}

// RefreshWorkflowInvestigations is also used after importing delayed
// evidence. Neither reading a report nor replaying a watermark writes data.
func (s *Store) RefreshWorkflowInvestigations(ctx context.Context, at time.Time) error {
	if at.IsZero() {
		return sql.ErrNoRows
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		return s.reconcileInvestigations(ctx, tx, "", model.Epoch(at))
	})
}

// Scan the current head of each investigation. The exact, spent handoff
// connects the two events. Expiry only affects unused handoffs. A later
// rotation cannot reassign a retained proof to a new registration.
// Event metadata alone may survive an interrupted import or evidence purge.
// Require both node-owned envelopes before establishing or keeping a link.
func (s *Store) reconcileInvestigations(ctx context.Context, tx *sql.Tx, origin string, at float64) error {
	_, err := s.reconcileInvestigationsBounded(ctx, tx, origin, at, 0, false)
	return err
}

// Online retention can first settle a limited set of already-due changes.
// When a deletion requires reconciliation, requireAll prevents a partial
// history update from committing with the deleted source evidence.
func (s *Store) reconcileInvestigationsBounded(ctx context.Context, tx *sql.Tx, origin string, at float64, limit int, requireAll bool) (int, error) {
	if exists, err := hasInvestigations(ctx, tx); err != nil || !exists {
		return 0, err
	}
	filter := ""
	args := []any{at, job.SSHJoined, job.MCPJoined}
	if origin != "" {
		filter = " AND i.origin_event=?4"
		args = append(args, origin)
	}
	tail := ""
	if limit > 0 {
		tail = " LIMIT ?"
		count := limit
		if requireAll {
			count++
		}
		args = append(args, count)
	}
	rows, err := tx.QueryContext(ctx, `WITH decisions AS (
 SELECT i.*,coalesce(h.redeemed_event,'') AS receipt,
 CASE
 WHEN r.revoked_at IS NOT NULL THEN 'handoff_revoked'
 WHEN i.destination_event<>'' AND d.id IS NULL THEN 'evidence_pruned'
 WHEN i.status='missing' AND (n.version IS NULL OR n.version<>i.generation OR n.revoked<>0 OR h.node_id<>i.node_id) THEN 'generation_changed'
 WHEN h.origin_event IS NULL AND i.reason='origin_missing' AND i.destination_event<>'' AND i.revision=1 THEN ''
 WHEN h.origin_event IS NULL OR s.id IS NULL THEN 'evidence_pruned'
 WHEN i.status='confirmed' AND (h.node_id<>i.node_id OR h.redeemed_event<>i.destination_event) THEN 'evidence_withdrawn'
 WHEN i.status='confirmed' AND (a.event_id IS NULL OR z.event_id IS NULL) THEN 'evidence_pruned'
 WHEN i.status='confirmed' THEN ''
 WHEN h.redeemed_event='' AND h.expires_at<=?1 THEN 'handoff_expired'
 WHEN h.redeemed_event='' OR d.id IS NULL THEN ''
 WHEN d.id<>h.redeemed_event OR d.session_id=s.session_id THEN ''
 WHEN a.event_id IS NULL THEN 'origin_missing'
 WHEN z.event_id IS NULL THEN 'destination_missing'
 WHEN EXISTS(SELECT 1 FROM json_each(d.signals) WHERE value=CASE h.destination WHEN 'ssh' THEN ?2 ELSE ?3 END)
 THEN 'evidence_supplemented' ELSE '' END AS change_reason
 FROM workflow_investigation_revisions i
 LEFT JOIN workflow_handoffs h ON h.origin_event=i.origin_event
 LEFT JOIN workflow_handoff_revocations r ON r.origin_event=i.origin_event
 LEFT JOIN events s ON s.id=h.origin_event
 LEFT JOIN events d ON d.id=coalesce(nullif(i.destination_event,''),h.redeemed_event)
 LEFT JOIN event_evidence a ON a.event_id=s.id AND a.node_id=i.node_id AND a.sealed<>''
 LEFT JOIN event_evidence z ON z.event_id=d.id AND z.node_id=i.node_id AND z.sealed<>''
 LEFT JOIN nodes n ON n.id=i.node_id
 WHERE i.status<>'review' `+filter+`
 AND NOT EXISTS (SELECT 1 FROM workflow_investigation_revisions newer
 WHERE newer.origin_event=i.origin_event AND newer.generation=i.generation AND newer.revision>i.revision))
 SELECT watermark,origin_event,generation,revision,destination_event,node_id,status,reason,recorded_at,receipt,change_reason
 FROM decisions WHERE change_reason<>'' AND change_reason<>reason ORDER BY watermark`+tail, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type change struct {
		r      WorkflowInvestigationRevision
		reason string
	}
	var updates []change
	for rows.Next() {
		var r WorkflowInvestigationRevision
		var receipt, reason string
		if err := rows.Scan(&r.Watermark, &r.OriginEvent, &r.Generation, &r.Revision, &r.DestinationEvent, &r.NodeID, &r.Status, &r.Reason, &r.RecordedAt, &receipt, &reason); err != nil {
			return 0, err
		}
		if reason == "evidence_supplemented" {
			r.DestinationEvent = receipt
		}
		updates = append(updates, change{r, reason})
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if limit > 0 && requireAll && len(updates) > limit {
		return 0, fmt.Errorf("%w: deletion requires too many investigation revisions", ErrRetentionBoundary)
	}
	for _, c := range updates {
		status := "review"
		switch c.reason {
		case "origin_missing", "destination_missing":
			status = "missing"
		case "evidence_supplemented":
			status = "confirmed"
		}
		if err := s.appendInvestigation(ctx, tx, c.r, status, c.reason, at); err != nil {
			return 0, err
		}
	}
	return len(updates), nil
}
