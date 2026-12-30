package simflow

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
)

const pgLedgerTimeout = 8 * time.Second

const pgLedgerLock = "SELECT pg_advisory_xact_lock(1397115953,hashtext(current_schema()::text))"

const pgLedgerSchema = `CREATE TABLE workspaces_v1 (
    digest bytea PRIMARY KEY CHECK(octet_length(digest)=32),
    expires timestamptz NOT NULL,
    version bigint NOT NULL CHECK(version>=0),
    snapshot bytea NOT NULL CHECK(octet_length(snapshot)<=262144),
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
		return nil, ErrLedgerUnavailable
	}
	cfg, err := settings.connection()
	if err != nil {
		return nil, ErrLedgerUnavailable
	}
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(30 * time.Minute)
	l := &Ledger{db: db, realm: sha256.Sum256([]byte(realm)), now: time.Now, postgres: true}
	if l.initializePostgres(settings) != nil {
		db.Close()
		return nil, ErrLedgerUnavailable
	}
	return l, nil
}

func (l *Ledger) initializePostgres(settings *ledgerPostgresSettings) error {
	ctx, cancel := context.WithTimeout(context.Background(), pgLedgerTimeout)
	defer cancel()
	tx, err := l.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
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
	var recognized bool
	err = tx.QueryRowContext(ctx, `SELECT c.relkind='r' AND c.relpersistence='p'
		AND coalesce(obj_description(c.oid,'pg_class'),'')='sahara.simflow.v1'
		FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		WHERE n.nspname=current_schema() AND c.relname='workspaces_v1'`).Scan(&recognized)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err := tx.ExecContext(ctx, pgLedgerSchema); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "COMMENT ON TABLE workspaces_v1 IS 'sahara.simflow.v1'"); err != nil {
			return err
		}
	case err != nil:
		return err
	case !recognized:
		return ErrLedgerUnavailable
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM workspaces_v1 WHERE expires<=clock_timestamp()"); err != nil {
		return err
	}
	return tx.Commit()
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
	if _, err := tx.ExecContext(ctx, "DELETE FROM workspaces_v1 WHERE expires<=clock_timestamp()"); err != nil {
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

func (l *Ledger) savePostgres(key [32]byte, version int64, data []byte, sum [32]byte) error {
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
	err = tx.QueryRowContext(ctx, "SELECT version FROM workspaces_v1 WHERE digest=$1 FOR UPDATE", key[:]).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrLedgerConflict
	}
	if err != nil {
		return ErrLedgerUnavailable
	}
	if current != version {
		return ErrLedgerConflict
	}
	res, err := tx.ExecContext(ctx, `UPDATE workspaces_v1 SET version=version+1,snapshot=$1,checksum=$2
        WHERE digest=$3 AND version=$4 AND expires>clock_timestamp()`, data, sum[:], key[:], version)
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
	if tx.Commit() != nil {
		return ErrLedgerUnavailable
	}
	return nil
}
