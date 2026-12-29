package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// The optional ledger contains completion times and counters only. One
// transaction per batch avoids a second synchronous commit for each event.
const ingressSchema = `CREATE TABLE ingress_batches (
 id INTEGER PRIMARY KEY, since_ns INTEGER NOT NULL, until_ns INTEGER NOT NULL,
 payload BLOB NOT NULL CHECK(length(payload) BETWEEN 9 AND 589824 AND length(payload)%9=0),
 CHECK(since_ns < until_ns)
);
CREATE INDEX ingress_batches_until ON ingress_batches(until_ns);`

func (s *Store) AppendIngress(ctx context.Context, since, until int64, data []byte, days int) error {
	if days < 1 || days > 91 {
		days = 91
	}
	if err := s.ensureLedger(ctx, "ingress_batches", ingressSchema, "ingress_ledger_enabled", &s.ingressReady, &s.writeStats.ingressInit); err != nil {
		return err
	}
	return s.writeCounted(ctx, &s.writeStats.ingressFlush, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO ingress_batches(since_ns,until_ns,payload) VALUES(?,?,?)", since, until, data); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM ingress_batches WHERE until_ns<=?", until-int64(days)*int64(24*time.Hour))
		return err
	})
}

// A legacy database with no receipts is a valid read, not proof of coverage.
func (s *Store) VisitIngress(ctx context.Context, from, until int64, visit func(int64, int64, []byte) error) error {
	return s.Read(ctx, func(tx *sql.Tx) error {
		var present bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='ingress_batches')").Scan(&present); err != nil || !present {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT since_ns,until_ns,payload FROM ingress_batches WHERE until_ns>? AND since_ns<? ORDER BY until_ns,id", from, until)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var start, stop int64
			var payload []byte
			if err = rows.Scan(&start, &stop, &payload); err != nil {
				return err
			}
			if start >= stop || len(payload) == 0 || len(payload)%9 != 0 || len(payload) > 589824 {
				return errors.New("invalid ingress batch")
			}
			if err = visit(start, stop, payload); err != nil {
				return err
			}
		}
		return rows.Err()
	})
}
