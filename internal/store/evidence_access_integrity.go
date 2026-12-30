package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
)

var ErrEvidenceAuthority = errors.New("evidence approval queue disagrees with signed audit history")

const (
	pendingEvidenceTTL  = 15 * time.Minute
	approvedEvidenceTTL = 10 * time.Minute
)

// The active approval queue is a projection of the signed audit receipts.
// The original receipt includes the non-authorizing session reference in
// actor_session. Existing receipts require no migration or secret exposure.
type evidenceAuditReceipt struct {
	Request   EvidenceRequest `json:"request"`
	Actor     string          `json:"actor"`
	Role      string          `json:"actor_role"`
	Reference string          `json:"actor_session"`
}

func (r evidenceAuditReceipt) apply(action string, prior EvidenceRequest) (EvidenceRequest, error) {
	item := r.Request
	if !casework.ValidID(item.ID) || !(AccessInput{Resource: item.Resource, Object: item.Object, Reason: item.Reason}).Valid() || r.Actor == "" || r.Reference == "" {
		return EvidenceRequest{}, ErrEvidenceAuthority
	}
	if action == "evidence_requested" {
		if prior.ID != "" || r.Role != "evidence" || item.Requester != r.Actor || item.State != "pending" || item.Version != 1 || item.Decided != 0 || item.Reviewer != "" || item.Expires-item.Requested != int64(pendingEvidenceTTL/time.Second) {
			return EvidenceRequest{}, ErrEvidenceAuthority
		}
		item.Reference = r.Reference
		return item, nil
	}
	if prior.ID == "" || r.Role != "approver" || r.Actor == prior.Requester {
		return EvidenceRequest{}, ErrEvidenceAuthority
	}
	var decision string
	switch action {
	case "evidence_approved":
		decision = "approve"
	case "evidence_rejected":
		decision = "reject"
	case "evidence_revoked":
		decision = "revoke"
	default:
		return EvidenceRequest{}, ErrEvidenceAuthority
	}
	expected, err := evidenceDecision(prior, r.Actor, decision, prior.Version, item.Decided)
	item.Reference = prior.Reference
	if err != nil || item != expected {
		return EvidenceRequest{}, ErrEvidenceAuthority
	}
	return item, nil
}

// verifiedEvidenceReceipts must run in the same transaction as its consumer.
// Check every link in the audit before selecting receipts. Include
// all decisions for a request with any unexpired receipt, even if approval
// shortened the original pending lifetime. Expired rows can be pruned by
// the existing retention path without altering historical receipts.
func (s *Store) verifiedEvidenceReceipts(ctx context.Context, tx *sql.Tx, at int64) (map[string]EvidenceRequest, error) {
	valid, err := s.VerifyAuditTransaction(ctx, tx)
	if err != nil {
		return nil, err
	}
	if !valid {
		return nil, ErrEvidenceAuthority
	}
	const actions = `'evidence_requested','evidence_approved','evidence_rejected','evidence_revoked'`
	// An approval can shrink a pending window from 15 to 10 minutes. A
	// previously expired and a current request may therefore overlap in
	// the candidate set, each with up to three signed transitions.
	rows, err := tx.QueryContext(ctx, `WITH candidates AS (
 SELECT DISTINCT json_extract(detail,'$.request.id') AS request_id FROM audit
 WHERE action IN (`+actions+`) AND json_extract(detail,'$.request.expires_at')>?
 ) SELECT action,detail FROM audit
 WHERE action IN (`+actions+`) AND json_extract(detail,'$.request.id') IN (SELECT request_id FROM candidates)
 ORDER BY id LIMIT ?`, at, MaxEvidenceRequests*6+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	projected := make(map[string]EvidenceRequest)
	count := 0
	for rows.Next() {
		var action, detail string
		var receipt evidenceAuditReceipt
		if err := rows.Scan(&action, &detail); err != nil {
			return nil, err
		}
		count++
		if count > MaxEvidenceRequests*6 || json.Unmarshal([]byte(detail), &receipt) != nil {
			return nil, ErrEvidenceAuthority
		}
		item, err := receipt.apply(action, projected[receipt.Request.ID])
		if err != nil {
			return nil, err
		}
		projected[item.ID] = item
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for id, item := range projected {
		if item.Expires <= at {
			delete(projected, id)
		}
	}
	if len(projected) > MaxEvidenceRequests {
		return nil, ErrEvidenceAuthority
	}
	return projected, nil
}

func (s *Store) verifyEvidenceQueue(ctx context.Context, tx *sql.Tx, at int64) error {
	projected, err := s.verifiedEvidenceReceipts(ctx, tx, at)
	if err != nil {
		return err
	}
	queue, err := tx.QueryContext(ctx, "SELECT "+evidenceFields+" FROM evidence_access_requests WHERE expires>? LIMIT ?", at, MaxEvidenceRequests+1)
	if err != nil {
		return err
	}
	defer queue.Close()
	for queue.Next() {
		item, err := scanAccess(queue)
		if err != nil {
			return err
		}
		expected, ok := projected[item.ID]
		if !ok || item != expected {
			return ErrEvidenceAuthority
		}
		delete(projected, item.ID)
	}
	if err := queue.Err(); err != nil {
		return err
	}
	if len(projected) != 0 {
		return ErrEvidenceAuthority
	}
	return nil
}
