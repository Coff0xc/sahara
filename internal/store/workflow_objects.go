package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
)

const workflowObjectTargets = "target IN ('" + job.Open + "','" + job.List + "','" + job.Preview + "','" + job.Submit + "')"
const workflowListedTarget = "target='" + job.List + "'"

// These additive indices keep historical response reads proportional to
// workflow events rather than the whole session. Older readers can still
// execute the same queries without the indices.
const workflowObjectIndexes = `CREATE INDEX IF NOT EXISTS main.events_workflow_object_latest
 ON events(session_id,seq DESC) WHERE ` + workflowObjectTargets + `;
 CREATE INDEX IF NOT EXISTS main.events_workflow_list_latest
 ON events(session_id,seq DESC) WHERE ` + workflowListedTarget + `;`

// The admitted object lives in the transactional event journal. Only a
// verified redemption can copy it into another protocol session.
func WorkflowSessionObject(ctx context.Context, tx *sql.Tx, session string) (job.Object, bool, error) {
	return workflowObject(ctx, tx, `SELECT response FROM events
	  WHERE session_id=? AND `+workflowObjectTargets+`
	  AND json_type(CASE WHEN json_valid(response ->> '$.body') THEN response ->> '$.body' ELSE '{}' END, '$.object')='object'
	  ORDER BY seq DESC LIMIT 1`, session)
}

func WorkflowOriginObject(ctx context.Context, tx *sql.Tx, redeemedEvent string) (job.Object, bool, error) {
	return workflowObject(ctx, tx, `SELECT e.response FROM workflow_handoffs h
	  JOIN events e ON e.id=h.origin_event WHERE h.redeemed_event=?`, redeemedEvent)
}

func workflowObject(ctx context.Context, tx *sql.Tx, query string, key string) (job.Object, bool, error) {
	var raw []byte
	err := tx.QueryRowContext(ctx, query, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return job.Object{}, false, nil
	}
	if err != nil {
		return job.Object{}, false, err
	}
	var reply model.Reply
	if err := json.Unmarshal(raw, &reply); err != nil {
		return job.Object{}, false, err
	}
	object, found := job.ReadObject(reply.Body)
	return object, found, nil
}

func WorkflowListedObject(ctx context.Context, tx *sql.Tx, session string) (job.Object, bool, error) {
	return workflowObject(ctx, tx, `SELECT response FROM events
	  WHERE session_id=? AND `+workflowListedTarget+` AND response ->> '$.status'=200
	  ORDER BY seq DESC LIMIT 1`, session)
}
