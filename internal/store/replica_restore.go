package store

import (
	"context"
	"database/sql"
	"errors"
	"net/url"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
)

// MaterializeReplica reconstructs into a new private staging database. It
// never executes trigger definitions or copies schema from the input file.
// The caller verifies evidence and audit before publishing with backup.Restore.
func MaterializeReplica(ctx context.Context, source, destination, key string) error {
	// Reserve a new path. Never clear tables in an existing database.
	if err := privatefile.CheckDatabaseDirectory(destination); err != nil {
		return err
	}
	file, err := privatefile.CreateExclusive(destination)
	if err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	s, err := Open(ctx, destination, key)
	if err != nil {
		return err
	}
	defer s.Close()
	if s.paired {
		return ErrReplica
	}
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	uri, err := sqliteutil.DSN(source, url.Values{"mode": {"ro"}})
	if err != nil {
		return err
	}
	if _, err = conn.ExecContext(ctx, "ATTACH DATABASE ? AS recovery", uri); err != nil {
		return err
	}
	var integrity string
	if err = conn.QueryRowContext(ctx, "PRAGMA recovery.integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		return ErrReplica
	}
	// Tables are copied as their final row images, not replayed mutations.
	if _, err = conn.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
		return err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = s.checkManifest(ctx, tx, false); err != nil {
		return err
	}
	var ledger bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM recovery.copy_audit WHERE action='ingress_ledger_enabled')").Scan(&ledger); err != nil {
		return err
	}
	if ledger {
		if _, err := tx.ExecContext(ctx, ingressSchema); err != nil {
			return err
		}
	}
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM recovery.copy_audit WHERE action='regression_ledger_enabled')").Scan(&ledger); err != nil {
		return err
	}
	if ledger {
		if _, err := tx.ExecContext(ctx, regressionSchema); err != nil {
			return err
		}
	}
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM recovery.copy_audit WHERE action=?)`, activityActivated).Scan(&ledger); err != nil {
		return err
	}
	if ledger {
		for _, ddl := range regionalActivitySchema {
			if _, err := tx.ExecContext(ctx, ddl); err != nil {
				return err
			}
		}
	}
	if err = restoreManagementSchema(ctx, tx); err != nil {
		return err
	}
	tables, err := mirrorTables(ctx, tx)
	if err != nil {
		return err
	}
	triggers, err := suspendTriggers(ctx, tx)
	if err != nil {
		return err
	}
	for _, table := range tables {
		name := ident(table.name)
		if _, err = tx.ExecContext(ctx, "DELETE FROM main."+name+"; INSERT INTO main."+name+"("+table.cols+") SELECT "+table.cols+" FROM recovery."+ident("copy_"+table.name)); err != nil {
			return err
		}
	}
	for _, ddl := range triggers {
		if _, err = tx.ExecContext(ctx, ddl); err != nil {
			return err
		}
	}
	if _, err = s.regionalActivityFence(ctx, tx); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM main.sqlite_sequence WHERE name='siem_offsets';
 INSERT INTO main.sqlite_sequence(name,seq) SELECT 'siem_offsets',high_water FROM recovery.manifest WHERE id=1`); err != nil {
		return err
	}
	var consistent bool
	if err = tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM pragma_foreign_key_check)
 AND (SELECT COUNT(*) FROM events)=(SELECT total FROM center_counts WHERE kind='total' AND name='events')
 AND (SELECT COUNT(*) FROM requests)=(SELECT COUNT(*) FROM events)
 AND (SELECT high_water FROM recovery.manifest WHERE id=1)>=COALESCE((SELECT MAX(sequence) FROM siem_offsets),0)`).Scan(&consistent); err != nil || !consistent {
		return ErrReplica
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if err = conn.Close(); err != nil {
		return err
	}
	return s.Close()
}

func suspendTriggers(ctx context.Context, tx *sql.Tx) ([]string, error) {
	rows, err := tx.QueryContext(ctx, "SELECT name,sql FROM main.sqlite_schema WHERE type='trigger' ORDER BY rowid")
	if err != nil {
		return nil, err
	}
	var names, ddl []string
	for rows.Next() {
		var n, d string
		if err = rows.Scan(&n, &d); err != nil {
			rows.Close()
			return nil, err
		}
		names = append(names, n)
		ddl = append(ddl, d)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for _, name := range names {
		if _, err = tx.ExecContext(ctx, "DROP TRIGGER main."+ident(name)); err != nil {
			return nil, err
		}
	}
	return ddl, nil
}

// ResetRestoredIdentity is only for an offline, staged backup. Neither the
// original cursor nor the original writer's pairing may survive a restore.
func (s *Store) ResetRestoredIdentity(ctx context.Context) error {
	if s.replica != nil {
		return ErrReplica
	}
	if s.paired {
		if err := s.detachRestoredPair(ctx); err != nil {
			return err
		}
	}
	return s.RenewSIEMStream(ctx)
}

func (s *Store) detachRestoredPair(ctx context.Context) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	tables, err := mirrorTables(ctx, tx)
	if err != nil {
		return err
	}
	for _, t := range tables {
		for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
			if _, err = tx.ExecContext(ctx, "DROP TRIGGER IF EXISTS "+ident("protect_"+op+"_"+t.name)); err != nil {
				return err
			}
		}
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM recovery_pair"); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.paired = false
	return nil
}
