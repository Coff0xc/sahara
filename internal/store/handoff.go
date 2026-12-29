package store

import (
	"context"
	"database/sql"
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
	rows, err := tx.QueryContext(ctx, `SELECT s.session_id,s.id,d.session_id,d.id,h.destination,h.from_http
 FROM workflow_handoffs h JOIN events s ON s.id=h.origin_event JOIN events d ON d.id=h.redeemed_event
 WHERE s.session_id=? OR d.session_id=?
 ORDER BY d.created,d.id LIMIT 50`, sessionID, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	links := []HandoffLink{}
	for rows.Next() {
		var l HandoffLink
		if err := rows.Scan(&l.OriginSession, &l.OriginEvent, &l.DestinationSession, &l.DestinationEvent, &l.Destination, &l.FromHTTP); err != nil {
			return nil, err
		}
		links = append(links, l)
	}
	return links, rows.Err()
}

// A retry can recover a committed receipt only while the originating
// reference is still valid in the current policy window.
func RetainedHandoff(ctx context.Context, tx *sql.Tx, event, node, scope string, now float64) (bool, error) {
	var exists bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workflow_handoffs
        WHERE redeemed_event=? AND node_id=? AND policy_scope=? AND expires_at>?)`, event, node, scope, now).Scan(&exists)
	return exists, err
}
