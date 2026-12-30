package simflow

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
)

const confirmationIndex = "CREATE INDEX business_pending_v1 ON business_confirmations_v1(owner,generation,created_ns,event)"

// BusinessConfirmation is an internal, post-admission reference. Owner is
// the keyed sensor identity digest, never a node name or a client value.
type BusinessConfirmation struct {
	Owner      string
	Generation int
	Event      string
	At         time.Time
}

func confirmationOwner(realm [32]byte, owner string) ([]byte, error) {
	if len(owner) != 64 || strings.ToLower(owner) != owner {
		return nil, ErrLedgerInvalid
	}
	raw, err := hex.DecodeString(owner)
	if err != nil {
		return nil, ErrLedgerInvalid
	}
	scoped := sha256.Sum256(append(realm[:], raw...))
	return scoped[:], nil
}

func validConfirmationEvent(event string) bool {
	id, err := uuid.Parse(event)
	return err == nil && id != uuid.Nil && id.String() == event
}

func (l *Ledger) enqueue(ctx context.Context, tx *sql.Tx, c *BusinessConfirmation) error {
	if c == nil {
		return nil
	}
	owner, err := confirmationOwner(l.realm, c.Owner)
	if err != nil || c.Generation < 1 || !validConfirmationEvent(c.Event) || c.At.IsZero() || c.At.UnixNano() <= 0 {
		return ErrLedgerUnavailable
	}
	// Every entry consumes a new receipt in a bounded workspace. A second
	// per-sensor quota would let an old center without ACK support block
	// unrelated workspaces. Prune only obsolete generations and expired
	// entries, without a per-sensor lock across concurrent workspace writes.
	if _, err := tx.ExecContext(ctx, `DELETE FROM business_confirmations_v1
        WHERE owner=$1 AND (generation<$2 OR (generation=$2 AND created_ns<=$3))`,
		owner, c.Generation, c.At.Add(-time.Hour).UnixNano()); err != nil {
		return ErrLedgerUnavailable
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO business_confirmations_v1(owner,generation,event,created_ns)
        VALUES ($1,$2,$3,$4)`,
		owner, c.Generation, c.Event, c.At.UnixNano())
	if err != nil {
		return ErrLedgerUnavailable
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return ErrLedgerUnavailable
	}
	return nil
}

// PendingBusinessCommits returns a bounded, non-destructive heartbeat page.
// The original sensor may send again until the exact events are acknowledged.
func (l *Ledger) PendingBusinessCommits(owner string, generation int, now time.Time, limit int) ([]string, error) {
	if l == nil || generation < 1 || limit <= 0 {
		return nil, nil
	}
	scope, err := confirmationOwner(l.realm, owner)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	rows, err := l.db.QueryContext(ctx, `SELECT event FROM business_confirmations_v1
    WHERE owner=$1 AND generation=$2 AND created_ns>$3 AND created_ns<=$4
    ORDER BY created_ns,event LIMIT $5`, scope, generation, now.Add(-time.Hour).UnixNano(), now.UnixNano(), min(limit, 24))
	if err != nil {
		return nil, ErrLedgerUnavailable
	}
	defer rows.Close()
	var events []string
	for rows.Next() {
		var event string
		if rows.Scan(&event) != nil || !validConfirmationEvent(event) {
			return nil, ErrLedgerUnavailable
		}
		events = append(events, event)
	}
	if rows.Err() != nil {
		return nil, ErrLedgerUnavailable
	}
	return events, nil
}

func (l *Ledger) AcknowledgeBusinessCommits(owner string, generation int, events []string) error {
	if l == nil || len(events) == 0 {
		return nil
	}
	scope, err := confirmationOwner(l.realm, owner)
	if err != nil || generation < 1 || len(events) > 24 {
		return ErrLedgerInvalid
	}
	for _, event := range events {
		if !validConfirmationEvent(event) {
			return ErrLedgerInvalid
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	const base = "DELETE FROM business_confirmations_v1 WHERE owner=$1 AND generation=$2 AND event IN "
	data, _ := json.Marshal(events)
	query := base + "(SELECT value FROM json_each($3))"
	if l.postgres {
		query = base + "(SELECT json_array_elements_text($3::json))"
	}
	if _, err := l.db.ExecContext(ctx, query, scope, generation, string(data)); err != nil {
		return ErrLedgerUnavailable
	}
	return nil
}
