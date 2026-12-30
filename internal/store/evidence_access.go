package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/google/uuid"
)

// The table is a short-lived approval queue. Decisions, reads and their
// principals also enter the existing signed audit log in the same commit.
const evidenceAccessSchema = `
CREATE TABLE IF NOT EXISTS evidence_access_requests(
 id TEXT PRIMARY KEY,
 requester TEXT NOT NULL, session_ref TEXT NOT NULL,
 resource TEXT NOT NULL, object_id TEXT NOT NULL, reason TEXT NOT NULL,
 state TEXT NOT NULL CHECK (state IN ('pending','approved','rejected','revoked')),
 requested INTEGER NOT NULL, expires INTEGER NOT NULL,
 decided INTEGER NOT NULL DEFAULT 0, reviewer TEXT NOT NULL DEFAULT '',
 version INTEGER NOT NULL,
 UNIQUE(session_ref,resource,object_id)
);
CREATE INDEX IF NOT EXISTS evidence_access_expiry ON evidence_access_requests(expires);
`
const MaxEvidenceRequests = 1024
const maxSessionRequests = 32

var ErrEvidenceApproval = errors.New("evidence approval required")

type EvidenceRequest struct {
	ID        string `json:"id"`
	Requester string `json:"requester"`
	Reference string `json:"-"`
	Resource  string `json:"resource"`
	Object    string `json:"object_id"`
	Reason    string `json:"reason"`
	State     string `json:"state"`
	Requested int64  `json:"requested_at"`
	Expires   int64  `json:"expires_at"`
	Decided   int64  `json:"decided_at,omitempty"`
	Reviewer  string `json:"reviewer,omitempty"`
	Version   int    `json:"version"`
}
type AccessInput struct {
	Resource string `json:"resource"`
	Object   string `json:"object_id"`
	Reason   string `json:"reason"`
}

func (input AccessInput) Valid() bool {
	switch input.Resource {
	case "session", "source", "ssh", "agent", "ai":
	default:
		return false
	}
	switch input.Reason {
	case "triage", "case_review", "integrity_check":
	default:
		return false
	}
	return casework.ValidID(input.Object)
}

const evidenceFields = `id,requester,session_ref,resource,object_id,reason,state,requested,expires,decided,reviewer,version`

type accessScanner interface{ Scan(...any) error }

func scanAccess(row accessScanner) (EvidenceRequest, error) {
	var a EvidenceRequest
	err := row.Scan(&a.ID, &a.Requester, &a.Reference, &a.Resource, &a.Object, &a.Reason, &a.State, &a.Requested, &a.Expires, &a.Decided, &a.Reviewer, &a.Version)
	return a, err
}

func (s *Store) RequestEvidenceAccess(ctx context.Context, input AccessInput, now time.Time) (EvidenceRequest, error) {
	actor, _ := ctx.Value(actorKey{}).(auditActor)
	if !input.Valid() || actor.Role != "evidence" || actor.ID == "" || actor.Reference == "" {
		return EvidenceRequest{}, ErrEvidenceApproval
	}
	started := time.Now()
	var item EvidenceRequest
	err := s.Write(ctx, func(tx *sql.Tx) error {
		if err := s.verifyEvidenceQueue(ctx, tx, now.Add(time.Since(started)).Unix()); err != nil {
			return err
		}
		checkedAt := now.Add(time.Since(started))
		ts := checkedAt.Unix()
		if _, err := tx.ExecContext(ctx, "DELETE FROM evidence_access_requests WHERE expires<=?", ts); err != nil {
			return err
		}
		prev, err := scanAccess(tx.QueryRowContext(ctx, "SELECT "+evidenceFields+" FROM evidence_access_requests WHERE session_ref=? AND resource=? AND object_id=?", actor.Reference, input.Resource, input.Object))
		if err == nil {
			if prev.Requester != actor.ID || prev.Reason != input.Reason || prev.Requested > ts {
				return ErrStateConflict
			}
			item = prev
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var total, own int
		if err := tx.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER(WHERE session_ref=?) FROM evidence_access_requests`, actor.Reference).Scan(&total, &own); err != nil {
			return err
		}
		if total >= MaxEvidenceRequests || own >= maxSessionRequests {
			return ErrOperationCapacity
		}
		item = EvidenceRequest{ID: uuid.NewString(), Requester: actor.ID, Reference: actor.Reference, Resource: input.Resource, Object: input.Object,
			Reason: input.Reason, State: "pending", Requested: ts, Expires: checkedAt.Add(pendingEvidenceTTL).Unix(), Version: 1}
		if _, err := tx.ExecContext(ctx, "INSERT INTO evidence_access_requests ("+evidenceFields+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?)",
			item.ID, item.Requester, item.Reference, item.Resource, item.Object, item.Reason, item.State, item.Requested, item.Expires, 0, "", 1); err != nil {
			return err
		}
		return s.recordEvidenceChange(ctx, tx, "evidence_requested", item, ts)
	})
	return item, err
}

func (s *Store) EvidenceRequests(ctx context.Context, now time.Time) ([]EvidenceRequest, error) {
	actor, _ := ctx.Value(actorKey{}).(auditActor)
	if actor.ID == "" || actor.Reference == "" {
		return nil, ErrEvidenceApproval
	}
	started := time.Now()
	query := "SELECT " + evidenceFields + " FROM evidence_access_requests WHERE requested<=? AND expires>?"
	args := []any{now.Unix(), now.Unix()}
	switch actor.Role {
	case "evidence":
		query += " AND requester=? AND session_ref=?"
		args = append(args, actor.ID, actor.Reference)
	case "approver":
		query += " AND state IN ('pending','approved')"
	default:
		return nil, ErrEvidenceApproval
	}
	items := []EvidenceRequest{}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		if err := s.verifyEvidenceQueue(ctx, tx, now.Add(time.Since(started)).Unix()); err != nil {
			return err
		}
		checkedAt := now.Add(time.Since(started)).Unix()
		args[0], args[1] = checkedAt, checkedAt
		rows, err := tx.QueryContext(ctx, query+" ORDER BY state='pending' DESC,requested,id LIMIT ?", append(args, MaxEvidenceRequests)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			item, err := scanAccess(rows)
			if err != nil {
				return err
			}
			items = append(items, item)
		}
		return rows.Err()
	})
	return items, err
}

func (s *Store) DecideEvidence(ctx context.Context, id, action string, version int, now time.Time) (EvidenceRequest, error) {
	actor, _ := ctx.Value(actorKey{}).(auditActor)
	if actor.ID == "" || actor.Role != "approver" || actor.Reference == "" {
		return EvidenceRequest{}, ErrEvidenceApproval
	}
	started := time.Now()
	var result EvidenceRequest
	err := s.Write(ctx, func(tx *sql.Tx) error {
		if err := s.verifyEvidenceQueue(ctx, tx, now.Add(time.Since(started)).Unix()); err != nil {
			return err
		}
		item, err := scanAccess(tx.QueryRowContext(ctx, "SELECT "+evidenceFields+" FROM evidence_access_requests WHERE id=?", id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrOperationMissing
		}
		if err != nil {
			return err
		}
		ts := now.Add(time.Since(started)).Unix()
		item, err = evidenceDecision(item, actor.ID, action, version, ts)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE evidence_access_requests SET state=?,reviewer=?,decided=?,expires=?,version=? WHERE id=?`,
			item.State, item.Reviewer, item.Decided, item.Expires, item.Version, item.ID); err != nil {
			return err
		}
		result = item
		return s.recordEvidenceChange(ctx, tx, "evidence_"+item.State, item, ts)
	})
	return result, err
}

func (s *Store) recordEvidenceChange(ctx context.Context, tx *sql.Tx, action string, item EvidenceRequest, at int64) error {
	if err := s.Audit(ctx, tx, action, map[string]any{"request": item}); err != nil {
		return err
	}
	// The changed materialized row and signed receipt must describe the
	// same completed operation before the writer can claim success.
	return s.verifyEvidenceQueue(ctx, tx, at)
}

func evidenceDecision(item EvidenceRequest, reviewer, action string, version int, ts int64) (EvidenceRequest, error) {
	if reviewer == item.Requester {
		return EvidenceRequest{}, ErrEvidenceApproval
	}
	if version != item.Version || ts < item.Requested || ts >= item.Expires || ts < item.Decided {
		return EvidenceRequest{}, ErrStateConflict
	}
	switch {
	case action == "approve" && item.State == "pending":
		item.State = "approved"
		item.Expires = ts + int64(approvedEvidenceTTL/time.Second)
	case action == "reject" && item.State == "pending":
		item.State = "rejected"
	case action == "revoke" && item.State == "approved":
		item.State = "revoked"
	default:
		return EvidenceRequest{}, ErrStateConflict
	}
	item.Decided, item.Reviewer, item.Version = ts, reviewer, version+1
	return item, nil
}

// Require an approval for exactly one object and one active operator
// session. A source address and a session body are distinct resources.
func (s *Store) authorizedAccess(ctx context.Context, tx *sql.Tx, resource, object string, now time.Time) (string, error) {
	actor, _ := ctx.Value(actorKey{}).(auditActor)
	if actor.Role != "evidence" || actor.ID == "" || actor.Reference == "" {
		return "", ErrEvidenceApproval
	}
	started := time.Now()
	if err := s.verifyEvidenceQueue(ctx, tx, now.Unix()); err != nil {
		return "", err
	}
	checkedAt := now.Add(time.Since(started)).Unix()
	var id string
	err := tx.QueryRowContext(ctx, `SELECT id FROM evidence_access_requests WHERE
      requester=? AND session_ref=? AND resource=? AND object_id=? AND state='approved'
      AND reviewer<>requester AND reviewer<>'' AND requested<=decided AND decided<=? AND expires>?`,
		actor.ID, actor.Reference, resource, object, checkedAt, checkedAt).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrEvidenceApproval
	}
	return id, err
}

func (s *Store) CheckEvidenceAccess(ctx context.Context, resource, object string) error {
	return s.Read(ctx, func(tx *sql.Tx) error {
		_, err := s.authorizedAccess(ctx, tx, resource, object, time.Now())
		return err
	})
}

// Recheck inside the existing read-audit transaction, so a revocation
// committed after HTTP admission but before this read still takes effect.
func (s *Store) bindEvidenceApproval(ctx context.Context, tx *sql.Tx, action string, detail map[string]any) error {
	actor, _ := ctx.Value(actorKey{}).(auditActor)
	if actor.Role != "evidence" {
		return nil
	}
	var resource, field string
	switch action {
	case "evidence_accessed":
		resource, field = "session", "session_id"
	case "source_identity_accessed":
		resource, field = "source", "session_id"
	case "ssh_connection_evidence_accessed":
		resource, field = "ssh", "connection_id"
	case "agent_evidence_read":
		resource, field = "agent", "event_id"
	case "ai_decoy_evidence_read":
		resource, field = "ai", "event_id"
	default:
		return nil
	}
	object, _ := detail[field].(string)
	id, err := s.authorizedAccess(ctx, tx, resource, object, time.Now())
	if err != nil {
		return err
	}
	detail["approval_id"] = id
	return nil
}
