package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/Coff0xc/sahara/internal/canonical"
)

// ErrWorkflowInvestigationAuthority means that the retained materialized
// investigation cannot be reconciled with its signed history. It must not
// be served as an authoritative prior decision.
var ErrWorkflowInvestigationAuthority = errors.New("workflow investigation history does not match its signed receipts")

func (s *Store) verifyInvestigationAudit(ctx context.Context, tx *sql.Tx) error {
	valid, err := s.VerifyAuditTransaction(ctx, tx)
	if err != nil {
		return err
	}
	if !valid {
		return ErrWorkflowInvestigationAuthority
	}
	return nil
}

type investigationAuditReceipt struct {
	Digest            string `json:"revision_sha256"`
	Generation        int    `json:"generation"`
	Revision          int    `json:"revision"`
	Reason            string `json:"reason"`
	Status            string `json:"status"`
	PreviousWatermark *int64 `json:"previous_watermark"`
}

type investigationAuditRow struct {
	created                             float64
	action, detail, previous, signature string
}

// The original writer hashes the revision with its predecessor's watermark
// before assigning the new audit sequence. Keep that historical contract.
func (s *Store) verifyInvestigationReceipt(ctx context.Context, tx *sql.Tx, revision WorkflowInvestigationRevision) (int64, error) {
	var audit investigationAuditRow
	err := tx.QueryRowContext(ctx, `SELECT created,action,detail,previous,hash FROM audit WHERE id=?`, revision.Watermark).
		Scan(&audit.created, &audit.action, &audit.detail, &audit.previous, &audit.signature)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrWorkflowInvestigationAuthority
	}
	if err != nil {
		return 0, err
	}
	return s.verifyInvestigationAuditRow(revision, audit)
}

func (s *Store) verifyInvestigationAuditRow(revision WorkflowInvestigationRevision, audit investigationAuditRow) (int64, error) {
	message, err := canonical.Marshal([]any{revision.Watermark, audit.created, audit.action, audit.detail, audit.previous})
	if err != nil {
		return 0, err
	}
	mac := hmac.New(sha256.New, s.AuditKey)
	mac.Write(message)
	var receipt investigationAuditReceipt
	if !hmac.Equal([]byte(audit.signature), []byte(hex.EncodeToString(mac.Sum(nil)))) || audit.action != "workflow_investigation_recorded" ||
		json.Unmarshal([]byte(audit.detail), &receipt) != nil || receipt.PreviousWatermark == nil ||
		*receipt.PreviousWatermark < 0 || *receipt.PreviousWatermark >= revision.Watermark || receipt.Generation != revision.Generation ||
		receipt.Revision != revision.Revision || receipt.Reason != revision.Reason || receipt.Status != revision.Status {
		return 0, ErrWorkflowInvestigationAuthority
	}
	// The audit sequence was still the predecessor's sequence when hashed.
	revision.Watermark = *receipt.PreviousWatermark
	record, err := json.Marshal(revision)
	if err != nil {
		return 0, err
	}
	digest := sha256.Sum256(record)
	if receipt.Digest != hex.EncodeToString(digest[:]) {
		return 0, ErrWorkflowInvestigationAuthority
	}
	return *receipt.PreviousWatermark, nil
}

// Retention removes complete closed histories only. A retained group must
// therefore start at revision one, contain every signed predecessor, and
// include the last signed successor. Check the complete group even when a
// caller requests an older watermark or only one row of a page.
func (s *Store) verifiedInvestigationHead(ctx context.Context, tx *sql.Tx, origin string, generation int) (WorkflowInvestigationRevision, error) {
	var head WorkflowInvestigationRevision
	rows, err := tx.QueryContext(ctx, `SELECT `+investigationColumns+`,
 COALESCE(a.created,0),COALESCE(a.action,''),COALESCE(a.detail,''),COALESCE(a.previous,''),COALESCE(a.hash,'')
 FROM workflow_investigation_revisions i LEFT JOIN audit a ON a.id=i.watermark
 WHERE origin_event=? AND generation=? ORDER BY revision`, origin, generation)
	if err != nil {
		return head, err
	}
	defer rows.Close()
	for rows.Next() {
		var r WorkflowInvestigationRevision
		var audit investigationAuditRow
		if err := rows.Scan(&r.Watermark, &r.OriginEvent, &r.Generation, &r.Revision, &r.DestinationEvent, &r.NodeID, &r.Status, &r.Reason, &r.RecordedAt,
			&audit.created, &audit.action, &audit.detail, &audit.previous, &audit.signature); err != nil {
			return head, err
		}
		previous, err := s.verifyInvestigationAuditRow(r, audit)
		if err != nil {
			return head, err
		}
		if r.Revision != head.Revision+1 || previous != head.Watermark || r.Watermark <= head.Watermark {
			return head, ErrWorkflowInvestigationAuthority
		}
		head = r
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return head, err
	}
	if head.Watermark == 0 {
		return head, sql.ErrNoRows
	}
	var successor bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit WHERE id>? AND action='workflow_investigation_recorded'
 AND json_extract(detail,'$.previous_watermark')=?)`, head.Watermark, head.Watermark).Scan(&successor); err != nil {
		return head, err
	}
	if successor {
		return head, ErrWorkflowInvestigationAuthority
	}
	return head, nil
}
