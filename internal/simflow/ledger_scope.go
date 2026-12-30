package simflow

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"sync/atomic"
	"time"
)

// Only the most recent successful local write is remembered. Peer visibility
// and the ability to use the ledger are always checked against live PG.
type ledgerScopeCache struct {
	last atomic.Pointer[[32]byte]
}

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
	// A readable scope row alone does not make the new business journal or
	// its acknowledgement queue usable. Check effective grants on each table.
	const check = `SELECT count(*), coalesce(bool_and(
		c.relkind='r' AND c.relpersistence='p' AND NOT c.relrowsecurity AND
		has_table_privilege(c.oid,'SELECT') AND has_table_privilege(c.oid,'UPDATE') AND
		has_table_privilege(c.oid,'INSERT') AND has_table_privilege(c.oid,'DELETE') AND
		CASE c.relname
			WHEN 'workspaces_v1' THEN coalesce(obj_description(c.oid,'pg_class'),'')='sahara.simflow.v3'
			WHEN 'ledger_scope_v1' THEN coalesce(obj_description(c.oid,'pg_class'),'')='sahara.simflow.scope.v1'
			ELSE true END),false) AND NOT pg_is_in_recovery(),
		count(*) FILTER (WHERE c.relname='ledger_scope_v1')
		FROM pg_class c JOIN pg_namespace n ON c.relnamespace=n.oid
		WHERE n.nspname=current_schema() AND c.relname IN
		('workspaces_v1','business_journal_v1','business_confirmations_v1','ledger_scope_v1')`
	var count, marker int
	var valid bool
	if tx.QueryRowContext(ctx, check).Scan(&count, &valid, &marker) != nil || !valid || count-marker != 3 {
		return ErrLedgerUnavailable
	}
	if marker == 0 {
		// Only the first initializer needs DDL. A DML-only role can retry on
		// its next heartbeat after the schema owner has installed the table.
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(1397115954,hashtext(current_schema()::text))"); err != nil {
			return err
		}
		if tx.QueryRowContext(ctx, check).Scan(&count, &valid, &marker) != nil || !valid || count-marker != 3 {
			return ErrLedgerUnavailable
		}
		if marker == 0 {
			if _, err := tx.ExecContext(ctx, witnessSchema); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "COMMENT ON TABLE ledger_scope_v1 IS 'sahara.simflow.scope.v1'")
			return err
		}
	}
	return nil
}

// Never lock the current row on a read-only refresh. Use the DB clock for
// rotation and reject any nonce from before this PG instance started. The
// write and peer read share a single statement snapshot. Cleanup claims only
// a bounded batch of expired rows, skipping those another probe is using.
const witnessExchange = `WITH existing AS MATERIALIZED (
	SELECT nonce FROM ledger_scope_v1
	WHERE zone=$1 AND member=$2 AND nonce=$3
	AND written > statement_timestamp()-interval '9 seconds'
	AND written BETWEEN pg_postmaster_start_time() AND statement_timestamp()
), rotated AS (
	INSERT INTO ledger_scope_v1(zone,member,nonce,written)
	SELECT $1,$2,$4,statement_timestamp() WHERE NOT EXISTS (SELECT FROM existing)
	ON CONFLICT(zone,member) DO UPDATE SET nonce=EXCLUDED.nonce,written=EXCLUDED.written
	RETURNING nonce
), pruned AS (
	DELETE FROM ledger_scope_v1 WHERE ctid IN (
		SELECT ctid FROM ledger_scope_v1 WHERE EXISTS (SELECT FROM rotated)
		AND written < statement_timestamp()-interval '30 seconds'
		AND (zone,member) <> ($1,$2)
		LIMIT 64 FOR UPDATE SKIP LOCKED
	)
), peers AS (
	SELECT nonce FROM ledger_scope_v1 WHERE zone=$1 AND member<>$2
	AND written BETWEEN greatest(pg_postmaster_start_time(),statement_timestamp()-interval '30 seconds') AND statement_timestamp()
	ORDER BY written DESC, member LIMIT 63
)
SELECT true AS own,nonce FROM existing UNION ALL SELECT true,nonce FROM rotated
UNION ALL SELECT false,nonce FROM peers ORDER BY own DESC`

// ScopeWitness is only for negotiated, authenticated control heartbeats.
// Encoded slots are the live local marker followed by the recent markers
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
	// Failures clear the cache before the next probe, including canceled
	// transactions and reconnects. A new ledger never adopts another
	// process's nonce, even if the node identifier and realm are unchanged.
	last := l.scope.last.Swap(nil)
	tx, err := l.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return "-"
	}
	defer tx.Rollback()
	if ensureWitnessTable(ctx, tx) != nil {
		return "-"
	}
	zone := sha256.Sum256(append([]byte("sahara/scope/zone/v1\x00"), l.realm[:]...))
	member := sha256.Sum256(append(zone[:], node...))
	var next [32]byte
	rand.Read(next[:])
	var previous []byte
	if last != nil {
		previous = last[:]
	}
	rows, err := tx.QueryContext(ctx, witnessExchange, zone[:], member[:], previous, next[:])
	if err != nil {
		return "-"
	}
	defer rows.Close()
	var wire []byte
	var issued [32]byte
	for rows.Next() {
		var own bool
		var nonce []byte
		if rows.Scan(&own, &nonce) != nil || len(nonce) != 32 || own != (len(wire) == 0) {
			return "-"
		}
		if own {
			copy(issued[:], nonce)
		}
		wire = appendWitness(wire, zone, nonce)
	}
	if len(wire) == 0 || rows.Err() != nil || ctx.Err() != nil || tx.Commit() != nil {
		return "-"
	}
	l.scope.last.Store(&issued)
	return base64.RawURLEncoding.EncodeToString(wire)
}

func appendWitness(dst []byte, zone [32]byte, nonce []byte) []byte {
	sum := sha256.Sum256(append(zone[:], nonce...))
	return append(dst, sum[:16]...)
}
