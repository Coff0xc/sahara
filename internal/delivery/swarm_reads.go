package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// This bounded journal lives in the privately provisioned sensor database.
// The active sensor owns in-flight entries until it completes the write. A
// restarted sensor with a new owner can replay interrupted entries as unknown.
// Opening the database for inspection does not change any rows.
const readOutboxSchema = `
CREATE TABLE IF NOT EXISTS swarm_read_outbox(
 id TEXT PRIMARY KEY, sensor_id TEXT NOT NULL, generation INTEGER NOT NULL,
 owner TEXT NOT NULL, payload TEXT NOT NULL, retry_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS swarm_read_order ON swarm_read_outbox(sensor_id,generation,retry_at);`

var errInvalidRead = errors.New("invalid swarm read record")

func pendingRead(o swarm.ReadOutcome) swarm.ReadOutcome {
	o.State, o.Reason = "result_unknown", "interrupted"
	return o
}

// PutSwarmRead atomically reserves capacity for the result and its observation.
// A full journal rejects a new read without evicting any unacknowledged record.
func (box *Outbox) PutSwarmRead(ctx context.Context, observation model.Observation, generation int, outcome swarm.ReadOutcome) error {
	b := swarm.ReadBatch{SensorID: observation.SensorID, Generation: generation, Outcomes: []swarm.ReadOutcome{pendingRead(outcome)}}
	if box.readOwner == "" || observation.EventID.String() != outcome.EventID || string(observation.Method) != outcome.Method ||
		observation.Transport != "http" || observation.Respond || !b.Valid() {
		return errInvalidRead
	}
	return box.put(ctx, observation, &b)
}

// CompleteSwarmRead replaces only this writer's exact reservation, once.
func (box *Outbox) CompleteSwarmRead(ctx context.Context, sensorID string, generation int, outcome swarm.ReadOutcome) error {
	b := swarm.ReadBatch{SensorID: sensorID, Generation: generation, Outcomes: []swarm.ReadOutcome{outcome}}
	if box.readOwner == "" || !b.Valid() || outcome.State == "result_unknown" {
		return errInvalidRead
	}
	pending, _ := json.Marshal(pendingRead(outcome))
	payload, _ := json.Marshal(outcome)
	res, err := box.DB.ExecContext(ctx, `UPDATE swarm_read_outbox SET owner='',payload=?
 WHERE id=? AND sensor_id=? AND generation=? AND owner=? AND payload=?`,
		string(payload), outcome.EventID, sensorID, generation, box.readOwner, string(pending))
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return ErrObservationConflict
	}
	return nil
}

// NextReadBatch skips in-flight writers and observations awaiting delivery.
// A generation change never relabels previous results with the new identity.
func (box *Outbox) NextReadBatch(ctx context.Context, sensorID string, generation int, now time.Time) (swarm.ReadBatch, error) {
	b := swarm.ReadBatch{SensorID: sensorID, Generation: generation}
	rows, err := box.DB.QueryContext(ctx, `SELECT r.id,r.payload FROM swarm_read_outbox r
 WHERE r.sensor_id=? AND r.generation=? AND r.owner<>? AND r.retry_at<=?
 AND NOT EXISTS (SELECT 1 FROM outbox o WHERE o.id=r.id)
 ORDER BY r.retry_at,r.rowid LIMIT ?`, sensorID, generation, box.readOwner, now.Unix(), swarm.ReadBatchLimit)
	if err != nil {
		return swarm.ReadBatch{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return swarm.ReadBatch{}, err
		}
		var outcome swarm.ReadOutcome
		if json.Unmarshal([]byte(raw), &outcome) != nil || outcome.EventID != id {
			return swarm.ReadBatch{}, errInvalidRead
		}
		normalized, _ := json.Marshal(outcome)
		if string(normalized) != raw {
			return swarm.ReadBatch{}, errInvalidRead
		}
		b.Outcomes = append(b.Outcomes, outcome)
	}
	if err := rows.Err(); err != nil {
		return swarm.ReadBatch{}, err
	}
	if len(b.Outcomes) > 0 && !b.Valid() {
		return swarm.ReadBatch{}, errInvalidRead
	}
	return b, nil
}

// ResolveReadBatch deletes an acknowledged batch, or retains the exact records
// until retryAt when an individual outcome was rejected. Never remove a record
// whose contents changed while the authenticated request was in flight.
func (box *Outbox) ResolveReadBatch(ctx context.Context, b swarm.ReadBatch, retryAt time.Time) error {
	if !b.Valid() {
		return errInvalidRead
	}
	tx, err := box.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	query := "DELETE FROM swarm_read_outbox"
	if !retryAt.IsZero() {
		query = "UPDATE swarm_read_outbox SET retry_at=?"
	}
	for _, outcome := range b.Outcomes {
		payload, _ := json.Marshal(outcome)
		args := []any{outcome.EventID, b.SensorID, b.Generation, box.readOwner, string(payload)}
		if !retryAt.IsZero() {
			args = append([]any{retryAt.Unix()}, args...)
		}
		res, err := tx.ExecContext(ctx, query+" WHERE id=? AND sensor_id=? AND generation=? AND owner<>? AND payload=?", args...)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return ErrObservationConflict
		}
	}
	return tx.Commit()
}
