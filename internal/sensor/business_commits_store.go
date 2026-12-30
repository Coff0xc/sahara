package sensor

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/swarm"
	"github.com/google/uuid"
)

// Keep the observation outbox's private SQLite connection and lifecycle,
// without changing observation depths, replay lanes or their capacity.
// Databases created before this extension acquire the table on first use.
const businessCommitSchema = `CREATE TABLE IF NOT EXISTS business_commit_outbox(
 owner TEXT NOT NULL, generation INTEGER NOT NULL, event TEXT NOT NULL,
 created_ns INTEGER NOT NULL, PRIMARY KEY(owner,generation,event))`

func (v *Runtime) businessCommitOwner() string {
	return privacy.Digest(v.Config.PrivacyKey, strings.Join([]string{
		"business-commits-v1", v.Config.EnterpriseSite, v.Config.NodeID, v.Config.SensorID,
	}, "\x00"), 64)
}

func validBusinessEvent(ref string) bool {
	id, err := uuid.Parse(ref)
	return err == nil && id != uuid.Nil && id.String() == ref
}

// The business transaction is already committed. Use a separate, bounded
// context so a disconnected visitor cannot cancel persistence of its receipt.
func (v *Runtime) storeBusinessCommit(generation int, c businessCommit) bool {
	if v.Outbox == nil || v.Outbox.DB == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	tx, err := v.Outbox.DB.BeginTx(ctx, nil)
	if err != nil {
		return false
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, businessCommitSchema); err != nil {
		return false
	}
	owner := v.businessCommitOwner()
	if _, err = tx.ExecContext(ctx, `INSERT INTO business_commit_outbox(owner,generation,event,created_ns)
 VALUES(?,?,?,?) ON CONFLICT(owner,generation,event) DO NOTHING`,
		owner, generation, c.event, c.at.UnixNano()); err != nil {
		return false
	}
	// Bound the whole file even if a state directory is reused across
	// identities. Duplicate enqueue attempts never renew the original TTL.
	if _, err = tx.ExecContext(ctx, `DELETE FROM business_commit_outbox WHERE rowid <=
 (SELECT rowid FROM business_commit_outbox ORDER BY rowid DESC LIMIT 1 OFFSET ?)`, businessCommitLimit); err != nil {
		return false
	}
	return tx.Commit() == nil
}

// Reading directly on each HTTP heartbeat avoids a restart-only
// import step and preserves unacknowledged rows across lost responses.
func (v *Runtime) storedBusinessEvents(generation int, now time.Time) []string {
	if v.Outbox == nil || v.Outbox.DB == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	db := v.Outbox.DB
	owner := v.businessCommitOwner()
	cutoff := now.Add(-time.Hour).UnixNano()
	// Expire stale references even when there is no current publication.
	// No table in an older, idle outbox is equivalent to an empty queue.
	if _, err := db.ExecContext(ctx, `DELETE FROM business_commit_outbox
 WHERE created_ns<=? OR (owner=? AND generation<?)`, cutoff, owner, generation); err != nil || generation < 1 {
		return nil
	}
	rows, err := db.QueryContext(ctx, `SELECT event FROM business_commit_outbox
 WHERE owner=? AND generation=? AND created_ns>? AND created_ns<=?
 ORDER BY rowid LIMIT ?`, owner, generation, cutoff, now.UnixNano(), businessCommitLimit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var events []string
	for rows.Next() {
		var ref string
		if rows.Scan(&ref) != nil {
			return nil
		}
		if validBusinessEvent(ref) {
			events = append(events, ref)
			if len(events) == swarm.MaxBusinessCommits {
				break
			}
		}
	}
	if rows.Err() != nil {
		return nil
	}
	return events
}

func (v *Runtime) removeBusinessEvents(batch *swarm.BusinessCommits) {
	if v.Outbox == nil || v.Outbox.DB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	events, _ := json.Marshal(batch.Events)
	// Exact deletion in one statement. On failure the center deduplicates
	// the next delivery, including after a process restart.
	_, _ = v.Outbox.DB.ExecContext(ctx, `DELETE FROM business_commit_outbox
 WHERE owner=? AND generation=? AND event IN (SELECT value FROM json_each(?))`,
		v.businessCommitOwner(), batch.Generation, string(events))
}
