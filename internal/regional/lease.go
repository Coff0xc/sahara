package regional

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

var ErrFenced = errors.New("regional worker is expired, superseded or out of sequence")

type Lease struct {
	Scope                       enterprise.EventScope
	Worker                      string
	Epoch, Position, DeadlineMS int64
}

// Evaluate the deadline at the writer, including after a lock wait. Don't
// accept a client timestamp or PostgreSQL's transaction-start timestamp.
func (l *Ledger) nowSQL() string {
	if l.backend == Postgres {
		return "CAST(FLOOR(EXTRACT(EPOCH FROM clock_timestamp())*1000) AS BIGINT)"
	}
	return "CAST(unixepoch('subsec')*1000 AS INTEGER)"
}

// Acquire never extends another owner's lease. A worker which failed to
// receive the previous response must wait for expiry and re-read Position.
func (l *Ledger) Acquire(ctx context.Context, s enterprise.EventScope, id string, ttl time.Duration) (Lease, error) {
	if !s.Valid() || !validID(id) || ttl < 100*time.Millisecond || ttl > 5*time.Minute {
		return Lease{}, ErrFenced
	}
	tx, err := l.begin(ctx, false)
	if err != nil {
		return Lease{}, err
	}
	defer tx.Rollback()
	if _, err = l.lockWriter(ctx, tx, s); err != nil {
		return Lease{}, err
	}
	var token = Lease{Scope: s, Worker: id}
	now := l.nowSQL()
	query := `UPDATE regional_sites SET worker=$1,epoch=epoch+1,deadline_ms=` + now + `+$2
 WHERE site=$3 AND home=$4 AND deadline_ms<=` + now + ` AND epoch<9223372036854775807 RETURNING epoch,checkpoint,deadline_ms`
	err = tx.QueryRowContext(ctx, query, id, ttl.Milliseconds(), partition(s), s.Binding.Key()).Scan(&token.Epoch, &token.Position, &token.DeadlineMS)
	if errors.Is(err, sql.ErrNoRows) {
		return Lease{}, ErrFenced
	}
	if err != nil {
		return Lease{}, err
	}
	if err = tx.Commit(); err != nil {
		return Lease{}, err
	}
	return token, nil
}

// Apply is the local shadow consumer. A receipt and its durable cursor
// commit together. It has no network transport and makes no delivery claim.
func (l *Ledger) Apply(ctx context.Context, token Lease, seq int64) error {
	tx, err := l.begin(ctx, false)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = l.apply(ctx, tx, token, seq); err != nil {
		return err
	}
	return tx.Commit()
}

func (l *Ledger) apply(ctx context.Context, tx *sql.Tx, token Lease, seq int64) error {
	if !token.Scope.Valid() || !validID(token.Worker) || token.Epoch < 1 || seq < 1 {
		return ErrFenced
	}
	site := partition(token.Scope)
	// Acquire the write lock before evaluating the expiry condition. In
	// particular a blocked UPDATE must not use a pre-wait clock reading.
	locked, err := tx.ExecContext(ctx, `UPDATE regional_sites SET checkpoint=checkpoint
 WHERE site=$1 AND home=$2 AND worker=$3 AND epoch=$4 AND checkpoint=$5 AND seq>checkpoint`, site, token.Scope.Binding.Key(), token.Worker, token.Epoch, seq-1)
	if err != nil {
		return err
	}
	if n, err := locked.RowsAffected(); err != nil || n != 1 {
		return ErrFenced
	}
	if _, err = l.lockWriter(ctx, tx, token.Scope); err != nil {
		return err
	}
	record, err := readEvent(tx.QueryRowContext(ctx, eventQuery+"AND e.seq=$2", site, seq), token.Scope)
	if err != nil {
		return err
	}
	if record.confirmed {
		return ErrIntegrity
	}
	receipt, err := tx.ExecContext(ctx, `INSERT INTO regional_receipts(site,seq,event,epoch)
 SELECT o.site,o.seq,o.event,s.epoch FROM regional_outbox o
 JOIN regional_sites s ON s.site=o.site
 JOIN regional_events e ON e.site=o.site AND e.seq=o.seq AND e.event=o.event
 WHERE o.site=$1 AND o.seq=$2`, site, seq)
	if err != nil {
		return err
	}
	if n, err := receipt.RowsAffected(); err != nil || n != 1 {
		return ErrIntegrity
	}
	moved, err := tx.ExecContext(ctx, `UPDATE regional_sites SET checkpoint=$1 WHERE site=$2 AND epoch=$3 AND worker=$4
 AND deadline_ms>`+l.nowSQL(), seq, site, token.Epoch, token.Worker)
	if err != nil {
		return err
	}
	if n, err := moved.RowsAffected(); err != nil || n != 1 {
		return ErrFenced
	}
	return nil
}
