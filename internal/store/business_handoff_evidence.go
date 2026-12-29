package store

import (
	"context"
	"database/sql"
	"errors"
)

// BusinessHandoffEvidenceTx checks the stored chain in the same transaction
// that issues or replays a business response. A reference alone is not a
// substitute for its originating event or its retained evidence.
func BusinessHandoffEvidenceTx(ctx context.Context, tx *sql.Tx, proof, node, destination, scope, receipt string) (bool, error) {
	var fromHTTP bool
	var generation int
	var origin, redeemed string
	err := tx.QueryRowContext(ctx, `SELECT h.origin_event,h.redeemed_event,h.from_http,n.version
 FROM workflow_handoffs h
 JOIN nodes n ON n.id=h.node_id AND n.revoked=0
 JOIN event_evidence v ON v.event_id=h.origin_event AND v.node_id=h.node_id AND v.sealed<>''
 WHERE h.proof=? AND h.node_id=? AND h.destination=? AND h.policy_scope=? AND h.redeemed_event=?
 AND NOT EXISTS (SELECT 1 FROM workflow_handoff_revocations r WHERE r.origin_event=h.origin_event)
 AND (h.redeemed_event='' OR EXISTS (SELECT 1 FROM event_evidence z
 WHERE z.event_id=h.redeemed_event AND z.node_id=h.node_id AND z.sealed<>''))`, proof, node, destination, scope, receipt).Scan(&origin, &redeemed, &fromHTTP, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	present, err := hasInvestigations(ctx, tx)
	if err != nil {
		return false, err
	}
	allowed := func(source, recipient string) (bool, error) {
		if !present {
			return true, nil
		}
		var status, linked string
		var version int
		err := tx.QueryRowContext(ctx, `SELECT status,destination_event,generation FROM workflow_investigation_revisions
 WHERE origin_event=? AND node_id=? ORDER BY watermark DESC LIMIT 1`, source, node).Scan(&status, &linked, &version)
		// Pre-upgrade exchanges have no revision. Only the retained, node-owned
		// evidence above can justify those exchanges; do not manufacture a revision.
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		if version != generation || status == "review" {
			return false, nil
		}
		if recipient == "" {
			return status == "missing" && linked == "", nil
		}
		return status == "confirmed" && linked == recipient, nil
	}
	if ok, err := allowed(origin, redeemed); err != nil || !ok || !fromHTTP || destination != "mcp" {
		return ok, err
	}

	// A direct SSH review needs no HTTP parent. For a joined review, both ends
	// of the exact SSH join are required, even after a preview was issued.
	var parent, join string
	err = tx.QueryRowContext(ctx, `SELECT h.origin_event,h.redeemed_event
 FROM events preview JOIN events link ON link.session_id=preview.session_id
 JOIN workflow_handoffs h ON h.redeemed_event=link.id
 JOIN event_evidence a ON a.event_id=h.origin_event AND a.node_id=h.node_id AND a.sealed<>''
 JOIN event_evidence z ON z.event_id=h.redeemed_event AND z.node_id=h.node_id AND z.sealed<>''
 WHERE preview.id=? AND h.node_id=? AND h.destination='ssh' AND h.policy_scope=?
 AND NOT EXISTS (SELECT 1 FROM workflow_handoff_revocations r WHERE r.origin_event=h.origin_event)`, origin, node, scope).Scan(&parent, &join)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return allowed(parent, join)
}
