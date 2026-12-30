package simflow

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"time"
)

// Optional capability, independent of business snapshots and their quota.
// Never create or modify an object that is not our dedicated witness table.
const witnessSchema = `CREATE TABLE ledger_scope_v1 (
	zone bytea NOT NULL CHECK(octet_length(zone)=32),
	member bytea NOT NULL CHECK(octet_length(member)=32),
	nonce bytea NOT NULL CHECK(octet_length(nonce)=32),
	written timestamptz NOT NULL,
	PRIMARY KEY(zone,member)
)`

func ensureWitnessTable(ctx context.Context, tx *sql.Tx) error {
	const check = `SELECT c.relkind='r' AND c.relpersistence='p' AND NOT c.relrowsecurity AND
		coalesce(obj_description(c.oid,'pg_class'),'')='sahara.simflow.scope.v1'
		FROM pg_class c JOIN pg_namespace n ON c.relnamespace=n.oid
		WHERE n.nspname=current_schema() AND c.relname='ledger_scope_v1'`
	var valid bool
	err := tx.QueryRowContext(ctx, check).Scan(&valid)
	if errors.Is(err, sql.ErrNoRows) {
		// Only the first initializer needs DDL. A DML-only role can retry on
		// its next heartbeat after the schema owner has installed the table.
		if _, err = tx.ExecContext(ctx, pgLedgerLock); err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, check).Scan(&valid)
		if errors.Is(err, sql.ErrNoRows) {
			if _, err = tx.ExecContext(ctx, witnessSchema); err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, "COMMENT ON TABLE ledger_scope_v1 IS 'sahara.simflow.scope.v1'")
			return err
		}
	}
	if err != nil || !valid {
		return ErrLedgerUnavailable
	}
	return nil
}

// ScopeWitness is only for negotiated, authenticated control heartbeats.
// Encoded slots are the fresh local marker followed by the recent markers
// read from this ledger. Neither the node key nor the realm goes on the wire.
// Empty means local-only; "-" withdraws a failed PG observation immediately.
func (l *Ledger) ScopeWitness(ctx context.Context, node string) string {
	if l == nil || !l.postgres {
		return ""
	}
	if node == "" || len(node) > 32 {
		return "-"
	}
	ctx, cancel := context.WithTimeout(ctx, 900*time.Millisecond)
	defer cancel()
	tx, err := l.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return "-"
	}
	defer tx.Rollback()
	var eligible bool
	if tx.QueryRowContext(ctx, `SELECT NOT pg_is_in_recovery() AND NOT c.relrowsecurity AND
		c.relkind='r' AND c.relpersistence='p' AND obj_description(c.oid,'pg_class')='sahara.simflow.v2' AND
		has_table_privilege(c.oid,'SELECT') AND has_table_privilege(c.oid,'UPDATE') AND
		has_table_privilege(c.oid,'INSERT') AND has_table_privilege(c.oid,'DELETE')
		FROM pg_class c JOIN pg_namespace n ON c.relnamespace=n.oid
		WHERE n.nspname=current_schema() AND c.relname='workspaces_v1'`).Scan(&eligible) != nil || !eligible || ensureWitnessTable(ctx, tx) != nil {
		return "-"
	}
	zone := sha256.Sum256(append([]byte("sahara/scope/zone/v1\x00"), l.realm[:]...))
	member := sha256.Sum256(append(zone[:], node...))
	var nonce [32]byte
	rand.Read(nonce[:])
	if _, err = tx.ExecContext(ctx, `DELETE FROM ledger_scope_v1 WHERE written < statement_timestamp()-interval '30 seconds'`); err != nil {
		return "-"
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO ledger_scope_v1(zone,member,nonce,written)
		VALUES($1,$2,$3,statement_timestamp()) ON CONFLICT(zone,member) DO UPDATE
		SET nonce=EXCLUDED.nonce,written=EXCLUDED.written`, zone[:], member[:], nonce[:]); err != nil {
		return "-"
	}
	rows, err := tx.QueryContext(ctx, `SELECT nonce FROM ledger_scope_v1 WHERE zone=$1 AND member<>$2
		AND written BETWEEN statement_timestamp()-interval '30 seconds' AND statement_timestamp()
		ORDER BY written DESC LIMIT 63`, zone[:], member[:])
	if err != nil {
		return "-"
	}
	defer rows.Close()
	wire := appendWitness(nil, zone, nonce[:])
	for rows.Next() {
		var other []byte
		if rows.Scan(&other) != nil || len(other) != 32 {
			return "-"
		}
		wire = appendWitness(wire, zone, other)
	}
	if rows.Err() != nil || ctx.Err() != nil || tx.Commit() != nil {
		return "-"
	}
	return base64.RawURLEncoding.EncodeToString(wire)
}

func appendWitness(dst []byte, zone [32]byte, nonce []byte) []byte {
	sum := sha256.Sum256(append(zone[:], nonce...))
	return append(dst, sum[:16]...)
}
