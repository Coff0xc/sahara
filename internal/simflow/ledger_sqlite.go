package simflow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

const ledgerSchemaV1 = `CREATE TABLE workspaces (
    digest BLOB PRIMARY KEY CHECK(length(digest)=32),
    expires INTEGER NOT NULL,
    version INTEGER NOT NULL CHECK(version>=0),
    snapshot BLOB NOT NULL CHECK(length(snapshot)<=262144),
    checksum BLOB NOT NULL CHECK(length(checksum)=32)
) STRICT, WITHOUT ROWID`

var ledgerSchema = strings.Replace(ledgerSchemaV1, "<=262144", "<=5242880", 1)

// OpenLedger is for a dedicated, local SQLite file in an existing private
// directory. The caller supplies a stable unambiguous site/generation tuple.
// Neither value may come from a protocol request.
func OpenLedger(path, realm string) (*Ledger, error) {
	if len(realm) > 1024 || strings.TrimSpace(realm) == "" || !filepath.IsAbs(path) ||
		filepath.Clean(path) != path || strings.HasPrefix(filepath.ToSlash(path), "//") ||
		strings.Contains(path[len(filepath.VolumeName(path)):], ":") ||
		privatefile.CheckDirectory(filepath.Dir(path)) != nil {
		return nil, ErrLedgerUnavailable
	}
	// Two processes may both observe absence. Validate the winner's file
	// and sidecars again before opening with mode=rw.
	if err := privatefile.EnsureStateDatabase(path); err != nil {
		if !errors.Is(err, os.ErrExist) || privatefile.EnsureStateDatabase(path) != nil {
			return nil, ErrLedgerUnavailable
		}
	}
	dsn, err := sqliteutil.DSN(path, url.Values{
		"mode": {"rw"}, "_txlock": {"immediate"},
		"_pragma": {"busy_timeout(5000)", "synchronous(FULL)", "trusted_schema(OFF)", "temp_store(MEMORY)", "secure_delete(ON)"},
	})
	if err != nil {
		return nil, ErrLedgerUnavailable
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, ErrLedgerUnavailable
	}
	db.SetMaxOpenConns(1)
	l := &Ledger{db: db, realm: sha256.Sum256([]byte(realm)), now: time.Now}
	if err := l.initialize(); err != nil {
		db.Close()
		return nil, ErrLedgerUnavailable
	}
	return l, nil
}

// Refuse other databases and unrecognized formats without adding tables.
func (l *Ledger) initialize() error {
	tx, err := l.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var app, version, objects int
	if err := tx.QueryRow("PRAGMA application_id").Scan(&app); err != nil {
		return err
	}
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if err := tx.QueryRow("SELECT count(*) FROM sqlite_schema").Scan(&objects); err != nil {
		return err
	}
	switch {
	case app == 0 && version == 0 && objects == 0:
		if _, err := tx.Exec(ledgerSchema); err != nil {
			return err
		}
		if _, err := tx.Exec("PRAGMA application_id=0x53464c31; PRAGMA user_version=2"); err != nil {
			return err
		}
	case app == 0x53464c31 && (version == 1 || version == 2) && objects == 1:
		var schema string
		if tx.QueryRow("SELECT sql FROM sqlite_schema WHERE type='table' AND name='workspaces'").Scan(&schema) != nil ||
			(version == 1 && schema != ledgerSchemaV1) || (version == 2 && schema != ledgerSchema) {
			return ErrLedgerUnavailable
		}
		if version == 1 {
			// SQLite cannot widen a CHECK in place. This immediate transaction
			// keeps every digest, byte, version and expiry intact, or rolls back.
			for _, statement := range []string{
				"ALTER TABLE workspaces RENAME TO workspaces_v1", ledgerSchema,
				"INSERT INTO workspaces SELECT digest,expires,version,snapshot,checksum FROM workspaces_v1",
				"DROP TABLE workspaces_v1", "PRAGMA user_version=2",
			} {
				if _, err := tx.Exec(statement); err != nil {
					return err
				}
			}
		}
	default:
		return ErrLedgerUnavailable
	}
	if _, err := tx.Exec("DELETE FROM workspaces WHERE expires<=?", l.now().UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
}

func (l *Ledger) checkCapacity() error {
	var count int
	var err error
	if l.postgres {
		ctx, cancel := context.WithTimeout(context.Background(), pgLedgerTimeout)
		defer cancel()
		err = l.db.QueryRowContext(ctx, "SELECT count(*) FROM workspaces_v1 WHERE expires > clock_timestamp()").Scan(&count)
	} else {
		err = l.db.QueryRow("SELECT count(*) FROM workspaces WHERE expires > ?", l.now().UnixMilli()).Scan(&count)
	}
	if err != nil {
		return ErrLedgerUnavailable
	}
	if count >= maxSessions {
		return ErrLedgerCapacity
	}
	return nil
}

func (l *Ledger) insert(key [32]byte) error {
	data, err := encodeLedger(&session{})
	if err != nil {
		return ErrLedgerUnavailable
	}
	sum := sha256.Sum256(data)
	if l.postgres {
		return l.insertPostgres(key, data, sum)
	}
	tx, err := l.db.Begin()
	if err != nil {
		return ErrLedgerUnavailable
	}
	defer tx.Rollback()
	now := l.now()
	if _, err := tx.Exec("DELETE FROM workspaces WHERE expires<=?", now.UnixMilli()); err != nil {
		return ErrLedgerUnavailable
	}
	res, err := tx.Exec(`INSERT INTO workspaces(digest,expires,version,snapshot,checksum)
		SELECT ?,?,0,?,? WHERE (SELECT count(*) FROM workspaces) < ?`,
		key[:], now.Add(ledgerTTL).UnixMilli(), data, sum[:], maxSessions)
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

func (l *Ledger) load(code string) (*session, int64, error) {
	if !ValidLedgerCode(code) {
		return nil, 0, ErrLedgerInvalid
	}
	key := l.key(code)
	var data, checksum []byte
	var version, expires int64
	var err error
	if l.postgres {
		ctx, cancel := context.WithTimeout(context.Background(), pgLedgerTimeout)
		defer cancel()
		err = l.db.QueryRowContext(ctx, `SELECT version,snapshot,checksum FROM workspaces_v1
			WHERE digest=$1 AND expires > clock_timestamp()`, key[:]).Scan(&version, &data, &checksum)
	} else {
		err = l.db.QueryRow("SELECT version,expires,snapshot,checksum FROM workspaces WHERE digest=?", key[:]).Scan(&version, &expires, &data, &checksum)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, ErrLedgerInvalid
	}
	if err != nil {
		return nil, 0, ErrLedgerUnavailable
	}
	if !l.postgres && expires <= l.now().UnixMilli() {
		return nil, 0, ErrLedgerInvalid
	}
	sum := sha256.Sum256(data)
	if !bytes.Equal(sum[:], checksum) {
		return nil, 0, ErrLedgerUnavailable
	}
	s, err := decodeLedger(data)
	return s, version, err
}

func (l *Ledger) save(key [32]byte, version int64, s *session) error {
	data, err := encodeLedger(s)
	if err != nil {
		return ErrLedgerUnavailable
	}
	sum := sha256.Sum256(data)
	if l.postgres {
		return l.savePostgres(key, version, data, sum)
	}
	// Take the write lock before sampling expiry, after external delivery.
	tx, err := l.db.Begin()
	if err != nil {
		return ErrLedgerUnavailable
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE workspaces SET version=version+1, snapshot=?, checksum=?
		WHERE digest=? AND version=? AND expires>?`, data, sum[:], key[:], version, l.now().UnixMilli())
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
