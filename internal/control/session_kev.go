package control

import (
	"context"
	"database/sql"

	"github.com/Coff0xc/sahara/internal/operator"
)

// sessionKEVReferences runs inside the authorized session snapshot. The review
// log is optional and restricted to automation readers. A nil slice indicates
// an unavailable source, an empty slice a successful read without references.
func sessionKEVReferences(ctx context.Context, tx *sql.Tx, sessionID string) []string {
	if ctx.Value(policyContextKey{}) != nil {
		// Site observation grants do not grant access to automation records.
		return nil
	}
	if actor, named := ctx.Value(operatorSessionKey{}).(operator.Session); named &&
		!permits(actor.Account.Role, "GET", "GET /api/v1/automation") {
		return nil
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='review_runs')").Scan(&exists); err != nil {
		return nil
	}
	refs := []string{}
	if !exists {
		return refs
	}
	// Both the trigger and the cited event must still belong to this session.
	// No search in text, configured feeds or unrelated event records.
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT json_extract(m.value,'$.advisory') AS ref
 FROM review_runs r
 JOIN events trigger_event ON trigger_event.id=r.event AND trigger_event.session_id=r.session
 JOIN json_each(CAST(r.record AS TEXT),'$.result.matches') m
 JOIN events cited ON cited.id=json_extract(m.value,'$.event') AND cited.session_id=r.session
 WHERE r.session=? AND json_extract(CAST(r.record AS TEXT),'$.result.session')=r.session
 AND json_extract(CAST(r.record AS TEXT),'$.event')=r.event
 AND json_type(CAST(r.record AS TEXT),'$.result.matches')='array'
 AND m.type='object' AND json_type(m.value,'$.advisory')='text'
 ORDER BY ref LIMIT 501`, sessionID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil || len(refs) >= 500 {
			return nil
		}
		refs = append(refs, ref)
	}
	if rows.Err() != nil {
		return nil
	}
	return refs
}
