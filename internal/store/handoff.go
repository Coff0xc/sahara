package store

import (
	"context"
	"database/sql"
	"errors"
)

// History follows retained origin events. A consumed reference stays spent
// even if its destination is pruned before its origin.
const handoffSchema = `CREATE TABLE IF NOT EXISTS workflow_handoffs (
 proof TEXT PRIMARY KEY,
 node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 destination TEXT NOT NULL CHECK(destination IN ('ssh','mcp')),
 policy_scope TEXT NOT NULL,
 origin_event TEXT NOT NULL UNIQUE REFERENCES events(id) ON DELETE CASCADE,
 redeemed_event TEXT NOT NULL DEFAULT '',
 expires_at REAL NOT NULL,
 from_http INTEGER NOT NULL CHECK(from_http IN (0,1))
);
CREATE INDEX IF NOT EXISTS workflow_handoffs_redeemed ON workflow_handoffs(redeemed_event);`

type Handoff struct {
	Proof, NodeID, Destination, Scope, Origin string
	Expires                                   float64
	FromHTTP                                  bool
}

func InsertHandoff(ctx context.Context, tx *sql.Tx, h Handoff) error {
	_, err := insertHandoff(ctx, tx, h)
	return err
}

func insertHandoff(ctx context.Context, tx *sql.Tx, h Handoff) (sql.Result, error) {
	return tx.ExecContext(ctx, `INSERT INTO workflow_handoffs
 (proof,node_id,destination,policy_scope,origin_event,expires_at,from_http)
 VALUES(?,?,?,?,?,?,?) ON CONFLICT(proof) DO NOTHING`,
		h.Proof, h.NodeID, h.Destination, h.Scope, h.Origin, h.Expires, h.FromHTTP)
}

func RedeemHandoff(ctx context.Context, tx *sql.Tx, proof, node, destination, scope, event string, now float64) (bool, bool, error) {
	var fromHTTP bool
	err := tx.QueryRowContext(ctx, `UPDATE workflow_handoffs SET redeemed_event=?
 WHERE proof=? AND node_id=? AND destination=? AND policy_scope=? AND redeemed_event='' AND expires_at>?
 AND NOT EXISTS(SELECT 1 FROM workflow_handoff_revocations r WHERE r.origin_event=workflow_handoffs.origin_event)
 RETURNING from_http`, event, proof, node, destination, scope, now).Scan(&fromHTTP)
	if err == sql.ErrNoRows {
		return false, false, nil
	}
	return err == nil, fromHTTP, err
}

type HandoffLink struct {
	OriginSession      string `json:"origin_session"`
	OriginEvent        string `json:"origin_event"`
	DestinationSession string `json:"destination_session"`
	DestinationEvent   string `json:"destination_event"`
	Destination        string `json:"destination"`
	FromHTTP           bool   `json:"from_http"`
}

func HandoffLinks(ctx context.Context, tx *sql.Tx, sessionID string) ([]HandoffLink, error) {
	return handoffLinks(ctx, tx, sessionID, nil)
}

// CurrentHandoffLinks exposes the confirmed portion of the retained links.
// A withdrawn link remains available in authenticated investigation history,
// but may no longer establish a current task relationship.
func (s *Store) CurrentHandoffLinks(ctx context.Context, tx *sql.Tx, sessionID string) ([]HandoffLink, error) {
	return handoffLinks(ctx, tx, sessionID, s)
}

func handoffLinks(ctx context.Context, tx *sql.Tx, sessionID string, authority *Store) ([]HandoffLink, error) {
	rows, err := tx.QueryContext(ctx, `SELECT s.session_id,s.id,d.session_id,d.id,h.destination,h.from_http,h.node_id
 FROM workflow_handoffs h JOIN events s ON s.id=h.origin_event JOIN events d ON d.id=h.redeemed_event
 WHERE s.session_id=? OR d.session_id=?
 ORDER BY d.created,d.id LIMIT 50`, sessionID, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	links := []HandoffLink{}
	var candidates []handoffInvestigationCandidate
	for rows.Next() {
		var l HandoffLink
		var node string
		if err := rows.Scan(&l.OriginSession, &l.OriginEvent, &l.DestinationSession, &l.DestinationEvent, &l.Destination, &l.FromHTTP, &node); err != nil {
			return nil, err
		}
		links = append(links, l)
		if authority != nil {
			candidates = append(candidates, handoffInvestigationCandidate{l.OriginEvent, l.DestinationEvent, node})
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if authority == nil || len(candidates) == 0 {
		return links, nil
	}
	supported, err := authority.currentHandoffSupport(ctx, tx, candidates)
	if err != nil {
		return nil, err
	}
	confirmed := links[:0]
	for _, link := range links {
		if supported[link.OriginEvent] {
			confirmed = append(confirmed, link)
		}
	}
	return confirmed, nil
}

// ReceiptForSessionTx resolves a read to the original redemption, never to
// the latest request. Pruning the destination must not reopen the handoff.
func ReceiptForSessionTx(ctx context.Context, tx *sql.Tx, proof, node, scope, session string, now float64) (event, response string, err error) {
	err = tx.QueryRowContext(ctx, `SELECT d.id,d.response
 FROM workflow_handoffs h JOIN events d ON d.id=h.redeemed_event
 WHERE h.proof=? AND h.node_id=? AND h.destination='mcp' AND h.policy_scope=?
 AND d.session_id=? AND d.target='job_review_receipt' AND h.expires_at>?
 AND NOT EXISTS (SELECT 1 FROM workflow_handoff_revocations r WHERE r.origin_event=h.origin_event)`,
		proof, node, scope, session, now).Scan(&event, &response)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return event, response, err
}
