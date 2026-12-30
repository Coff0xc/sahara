package simflow

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
)

const pgLedgerTimeout = 8 * time.Second

// Never wrap a driver, file or certificate error. Only fixed, actionable
// startup diagnostics may reach the operator.
var (
	errLedgerPGFile    = fmt.Errorf("%w: check TRAP_SIMFLOW_POSTGRES_FILE contents and private permissions", ErrLedgerUnavailable)
	errLedgerPGConnect = fmt.Errorf("%w: check writable PostgreSQL endpoint, IP certificate and SCRAM access", ErrLedgerUnavailable)
	errLedgerPGSchema  = fmt.Errorf("%w: check dedicated simulation schema, grants and format", ErrLedgerUnavailable)
	errLedgerPGUpgrade = fmt.Errorf("%w: start the schema and workspace table owner first to upgrade", ErrLedgerUnavailable)
)

const pgLedgerLock = "SELECT pg_advisory_xact_lock(1397115953,hashtext(current_schema()::text))"

const pgLedgerSchema = `CREATE TABLE workspaces_v1 (
    digest bytea PRIMARY KEY CHECK(octet_length(digest)=32),
    expires timestamptz NOT NULL,
    version bigint NOT NULL CHECK(version>=0),
    snapshot bytea NOT NULL CHECK(octet_length(snapshot)<=5242880),
    checksum bytea NOT NULL CHECK(octet_length(checksum)=32)
)`

// OpenPostgresLedger uses an operator-provisioned private schema. The caller
// verifies the local volume and supplies the same realm as for OpenLedger.
func OpenPostgresLedger(path, realm string) (*Ledger, error) {
	if strings.TrimSpace(realm) == "" || len(realm) > 1024 {
		return nil, ErrLedgerUnavailable
	}
	settings, err := readLedgerPostgres(path)
	if err != nil {
		return nil, errLedgerPGFile
	}
	cfg, err := settings.connection()
	if err != nil {
		return nil, errLedgerPGFile
	}
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(30 * time.Minute)
	l := &Ledger{db: db, realm: sha256.Sum256([]byte(realm)), now: time.Now, postgres: true}
	if err := l.initializePostgres(settings); err != nil {
		db.Close()
		if err == errLedgerPGConnect || err == errLedgerPGUpgrade {
			return nil, err
		}
		return nil, errLedgerPGSchema
	}
	return l, nil
}

func (l *Ledger) initializePostgres(settings *ledgerPostgresSettings) error {
	ctx, cancel := context.WithTimeout(context.Background(), pgLedgerTimeout)
	defer cancel()
	tx, err := l.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return errLedgerPGConnect
	}
	defer tx.Rollback()
	var database, user, schema string
	if tx.QueryRowContext(ctx, "SELECT current_database(),current_user,current_schema()").Scan(&database, &user, &schema) != nil ||
		database != settings.Database || user != settings.User || schema != settings.Schema {
		return ErrLedgerUnavailable
	}
	// Serialize first use of this schema across independently starting hosts.
	if _, err := tx.ExecContext(ctx, pgLedgerLock); err != nil {
		return err
	}
	// Never prune a pre-existing, unrelated table or an unlogged replacement.
	var format string
	err = tx.QueryRowContext(ctx, `SELECT CASE WHEN c.relkind='r' AND c.relpersistence='p'
		THEN coalesce(obj_description(c.oid,'pg_class'),'') ELSE '' END
		FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		WHERE n.nspname=current_schema() AND c.relname='workspaces_v1'`).Scan(&format)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err := tx.ExecContext(ctx, pgLedgerSchema); err != nil {
			return err
		}
	case err != nil:
		return err
	case format == "sahara.simflow.v1":
		// Keep the relation, grants, snapshots and sequence numbers intact.
		if _, err := tx.ExecContext(ctx, `ALTER TABLE workspaces_v1
			DROP CONSTRAINT workspaces_v1_snapshot_check,
			ADD CONSTRAINT workspaces_v1_snapshot_check CHECK(octet_length(snapshot)<=5242880)`); err != nil {
			return errLedgerPGUpgrade
		}
	case format != "sahara.simflow.v2" && format != "sahara.simflow.v3":
		return ErrLedgerUnavailable
	}
	if format != "sahara.simflow.v3" {
		for _, stmt := range []string{
			`CREATE TABLE business_journal_v1 (
				digest bytea NOT NULL CHECK(octet_length(digest)=32),
				seq integer NOT NULL CHECK(seq BETWEEN 1 AND 4096),
				entries bytea NOT NULL CHECK(octet_length(entries) BETWEEN 1 AND 5242880),
				PRIMARY KEY(digest,seq))`,
			`CREATE TABLE business_confirmations_v1 (
				owner bytea NOT NULL CHECK(octet_length(owner)=32),
				generation bigint NOT NULL CHECK(generation>0),
				event text NOT NULL CHECK(length(event)=36),
				created_ns bigint NOT NULL,
				PRIMARY KEY(owner,generation,event))`,
			confirmationIndex,
			"COMMENT ON TABLE workspaces_v1 IS 'sahara.simflow.v3'",
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return errLedgerPGUpgrade
			}
		}
	}
	// A partially provisioned role cannot deliver confirmations or read a
	// peer's journal. Refuse it before accepting any workspace operations.
	var usable bool
	if err := tx.QueryRowContext(ctx, `SELECT count(*)=3 AND bool_and(
		c.relkind='r' AND c.relpersistence='p' AND NOT c.relrowsecurity
		AND has_table_privilege(c.oid,'SELECT') AND has_table_privilege(c.oid,'UPDATE')
		AND has_table_privilege(c.oid,'INSERT') AND has_table_privilege(c.oid,'DELETE'))
		FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		WHERE n.nspname=current_schema() AND c.relname IN
		('workspaces_v1','business_journal_v1','business_confirmations_v1')`).Scan(&usable); err != nil || !usable {
		return errLedgerPGSchema
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM business_confirmations_v1 WHERE created_ns<=$1", l.now().Add(-time.Hour).UnixNano()); err != nil {
		return err
	}
	if err := prunePostgres(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func prunePostgres(ctx context.Context, tx *sql.Tx) error {
	// One statement uses exactly the deleted set even at the expiry boundary.
	_, err := tx.ExecContext(ctx, `WITH expired AS (DELETE FROM workspaces_v1 WHERE expires<=clock_timestamp() RETURNING digest)
		DELETE FROM business_journal_v1 j USING expired e WHERE j.digest=e.digest`)
	return err
}

func (l *Ledger) insertPostgres(key [32]byte, data []byte, sum [32]byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), pgLedgerTimeout)
	defer cancel()
	tx, err := l.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return ErrLedgerUnavailable
	}
	defer tx.Rollback()
	// Only allocation needs a schema-wide quota lock. A separate statement
	// after acquiring it sees any slots taken by the previous allocator.
	if _, err := tx.ExecContext(ctx, pgLedgerLock); err != nil {
		return ErrLedgerUnavailable
	}
	if err := prunePostgres(ctx, tx); err != nil {
		return ErrLedgerUnavailable
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO workspaces_v1(digest,expires,version,snapshot,checksum)
        SELECT $1,clock_timestamp()+$2 * interval '1 second',0,$3,$4
        WHERE (SELECT count(*) FROM workspaces_v1)<$5`, key[:], ledgerTTL.Seconds(), data, sum[:], maxSessions)
	if err != nil {
		return ErrLedgerUnavailable
	}
	n, err := res.RowsAffected()
	if err != nil {
		return ErrLedgerUnavailable
	}
	if n == 0 {
		return ErrLedgerCapacity
	}
	if tx.Commit() != nil {
		return ErrLedgerUnavailable
	}
	return nil
}

func (l *Ledger) savePostgres(key [32]byte, version int64, write journalWrite) error {
	ctx, cancel := context.WithTimeout(context.Background(), pgLedgerTimeout)
	defer cancel()
	tx, err := l.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return ErrLedgerUnavailable
	}
	defer tx.Rollback()
	// Lock before sampling the database clock. A writer may have waited
	// for a concurrent update past the fixed expiry.
	var current int64
	err = tx.QueryRowContext(ctx, "SELECT version FROM workspaces_v1 WHERE digest=$1 AND version=$2 FOR UPDATE", key[:], version).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrLedgerConflict
	}
	if err != nil {
		return ErrLedgerUnavailable
	}
	if current != version {
		return ErrLedgerConflict
	}
	const update = `UPDATE workspaces_v1 SET version=version+1,snapshot=$1,checksum=$2
		WHERE digest=$3 AND version=$4 AND expires>clock_timestamp()`
	// Return the changed digest directly to the append. A stale writer
	// inserts no journal rows and never touches the confirmation queue.
	var res sql.Result
	if len(write.entries) > 0 {
		res, err = tx.ExecContext(ctx, "WITH changed AS ("+update+` RETURNING digest)
			INSERT INTO business_journal_v1(digest,seq,entries) SELECT digest,$5,$6 FROM changed`,
			write.data, write.sum[:], key[:], version, write.head.Count, write.entries)
	} else {
		res, err = tx.ExecContext(ctx, update, write.data, write.sum[:], key[:], version)
	}
	if err != nil {
		return ErrLedgerUnavailable
	}
	n, err := res.RowsAffected()
	if err != nil {
		return ErrLedgerUnavailable
	}
	if n == 0 {
		return ErrLedgerConflict
	}
	if err := l.enqueue(ctx, tx, write.confirmation); err != nil {
		return err
	}
	if tx.Commit() != nil {
		return ErrLedgerUnavailable
	}
	return nil
}
