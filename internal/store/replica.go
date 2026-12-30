package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/google/uuid"
)

// A paired store has a single pinned writer. Its TEMP triggers run inside
// SQLite, including for cascades and changes made by persistent triggers.
// The second WAL must be on storage independent of the control volume.
// SQLite cannot guarantee cross-file atomicity during a power failure. A
// different commit ID on either side therefore stops the next write.
const pairSchema = `CREATE TABLE IF NOT EXISTS recovery_pair (
 id INTEGER PRIMARY KEY CHECK(id=1), commit_id TEXT NOT NULL, writing INTEGER NOT NULL DEFAULT 0
);`

var ErrReplica = errors.New("control replica unavailable or inconsistent")

type replica struct {
	writer     *sql.Conn
	path       string
	info       os.FileInfo
	failed     atomic.Bool
	checkpoint *checkpointWorker
}

func (r *replica) available() bool {
	if r.failed.Load() {
		return false
	}
	if err := privatefile.CheckDatabase(r.path); err != nil {
		return false
	}
	info, err := privatefile.StatRegular(r.path)
	return err == nil && os.SameFile(info, r.info)
}

func (s *Store) ReplicaReady() bool {
	return s.replica == nil && !s.paired || s.replica != nil && s.replica.available()
}

type mirrorTable struct{ name, cols, values, predicate, pk, assign, changed string }

func ident(v string) string { return `"` + strings.ReplaceAll(v, `"`, `""`) + `"` }

// Build from the trusted local schema, never from DDL supplied by a replica.
// Named columns also handle historical differences in ALTER TABLE order.
func mirrorTables(ctx context.Context, tx *sql.Tx) ([]mirrorTable, error) {
	rows, err := tx.QueryContext(ctx, `SELECT t.name,c.name,c.pk FROM main.sqlite_schema t
 JOIN pragma_table_info(t.name,'main') c WHERE t.type='table' AND t.name NOT GLOB 'sqlite_*'
 AND t.name<>'recovery_pair' ORDER BY t.name,c.cid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tables []mirrorTable
	for rows.Next() {
		var name, col string
		var pk int
		if err = rows.Scan(&name, &col, &pk); err != nil {
			return nil, err
		}
		if len(tables) == 0 || tables[len(tables)-1].name != name {
			tables = append(tables, mirrorTable{name: name})
		}
		t := &tables[len(tables)-1]
		if t.cols != "" {
			t.cols += ","
			t.values += ","
			t.assign += ","
			t.changed += " OR "
		}
		c := ident(col)
		t.cols += c
		t.values += "NEW." + c
		t.assign += c + "=NEW." + c
		t.changed += "OLD." + c + " IS NOT NEW." + c
		if pk > 0 {
			if t.pk != "" {
				t.pk += ","
				t.predicate += " AND "
			}
			t.pk += c
			t.predicate += c + " IS OLD." + c
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, t := range tables {
		if t.pk == "" {
			return nil, fmt.Errorf("missing primary key on %s", t.name)
		}
	}
	return tables, nil
}

func (t mirrorTable) copyDefinition() string {
	return fmt.Sprintf(`%s (%s, PRIMARY KEY(%s)) WITHOUT ROWID`, ident("copy_"+t.name), t.cols, t.pk)
}

func (t mirrorTable) compare(ctx context.Context, tx *sql.Tx) error {
	a, b := "SELECT "+t.cols+" FROM main."+ident(t.name), "SELECT "+t.cols+" FROM recovery."+ident("copy_"+t.name)
	var different bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS("+a+" EXCEPT "+b+") OR EXISTS("+b+" EXCEPT "+a+")").Scan(&different); err != nil {
		return err
	}
	if different {
		return fmt.Errorf("%w: table %s differs", ErrReplica, t.name)
	}
	return nil
}

func (t mirrorTable) install(ctx context.Context, tx *sql.Tx, initial bool) error {
	table, copyName := ident(t.name), ident("copy_"+t.name)
	if initial {
		// No type coercion, cascades or application triggers on the secondary.
		statement := fmt.Sprintf(`CREATE TABLE recovery.%s;
 INSERT INTO recovery.%s(%s) SELECT %s FROM main.%s`, t.copyDefinition(), copyName, t.cols, t.cols, table)
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	} else if err := t.compare(ctx, tx); err != nil {
		return err
	}
	return t.installTriggers(ctx, tx, initial)
}

func (t mirrorTable) installTriggers(ctx context.Context, tx *sql.Tx, initial bool) error {
	table, copyName := ident(t.name), ident("copy_"+t.name)
	// DML inside SQLite triggers must be unqualified. Require that the only
	// possible target for each copy_* table is the attached recovery database.
	for _, op := range []struct{ action, sql string }{
		{"INSERT", "INSERT INTO " + copyName + "(" + t.cols + ") VALUES(" + t.values + ")"},
		{"UPDATE", "UPDATE " + copyName + " SET " + t.assign + " WHERE " + t.predicate},
		{"DELETE", "DELETE FROM " + copyName + " WHERE " + t.predicate},
	} {
		// A stale writer opened before pairing must not bypass the second WAL.
		// The flag is set and cleared under the same IMMEDIATE transaction.
		if initial {
			guard := fmt.Sprintf(`CREATE TRIGGER %s BEFORE %s ON main.%s
 WHEN EXISTS(SELECT 1 FROM recovery_pair WHERE writing=0)
 BEGIN SELECT RAISE(ABORT,'protected control writer required'); END`, ident("protect_"+op.action+"_"+t.name), op.action, table)
			if _, err := tx.ExecContext(ctx, guard); err != nil {
				return err
			}
		}
		// Account for triggers that update a counter by zero and unchanged
		// fields in UPSERTs. They do not change the recoverable row image.
		when := ""
		if op.action == "UPDATE" {
			when = "WHEN " + t.changed
		}
		stmt := fmt.Sprintf(`CREATE TEMP TRIGGER %s AFTER %s ON main.%s %s BEGIN %s;
 SELECT RAISE(ABORT,'replica row mismatch') WHERE changes()<>1; END`, ident("replicate_"+op.action+"_"+t.name), op.action, table, when, op.sql)
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// OpenWriter must be used by every process serving mutations, including the
// optional gateway. Offline backup and verification only need Open.
func OpenWriter(ctx context.Context, path, key, secondary string) (*Store, error) {
	s, err := Open(ctx, path, key)
	if err != nil {
		return nil, err
	}
	if secondary == "" {
		if !s.paired {
			return s, nil
		}
		s.Close()
		return nil, fmt.Errorf("%w: paired store requires TRAP_RECOVERY_REPLICA", ErrReplica)
	}
	if valid, err := s.VerifyAudit(ctx); err != nil || !valid {
		s.Close()
		return nil, errors.New("cannot pair an invalid control audit chain")
	}
	if err = s.attach(ctx, secondary, nil); err != nil {
		s.Close()
		return nil, fmt.Errorf("%w: %w", ErrReplica, err)
	}
	if err = s.startCheckpoints(); err != nil {
		s.Close()
		return nil, fmt.Errorf("%w: %w", ErrReplica, err)
	}
	return s, nil
}

func (s *Store) attach(ctx context.Context, path string, migration *RegionalActivityPairProof) error {
	if migration != nil && (!s.paired || !migration.valid()) {
		return ErrReplica
	}
	if !filepath.IsAbs(path) {
		return errors.New("replica requires an absolute file path")
	}
	if err := privatefile.CheckDatabase(path); err != nil {
		return fmt.Errorf("replica requires a private database directory: %w", err)
	}
	if !s.paired {
		file, err := privatefile.CreateExclusive(path)
		if err != nil {
			return err
		}
		if err = file.Close(); err != nil {
			return err
		}
	}
	info, err := privatefile.StatRegular(path)
	if err != nil {
		return fmt.Errorf("replica requires a private regular file: %w", err)
	}
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return err
	}
	r := &replica{writer: conn, info: info, path: path}
	s.replica = r
	uri, err := sqliteutil.DSN(path, url.Values{"mode": {"rw"}})
	if err != nil {
		return err
	}
	if _, err = conn.ExecContext(ctx, "ATTACH DATABASE ? AS recovery", uri); err != nil {
		return err
	}
	var mode string
	if err = conn.QueryRowContext(ctx, "PRAGMA recovery.journal_mode=WAL").Scan(&mode); err != nil || mode != "wal" {
		return errors.New("replica requires WAL support")
	}
	// Keep the writer's temporary statement and savepoint journals in memory.
	// A process restart discards uncommitted groups. Both durable WALs still
	// require FULL synchronization before acknowledging any observation.
	if _, err = conn.ExecContext(ctx, `PRAGMA temp_store=MEMORY;
 PRAGMA recovery.synchronous=FULL; PRAGMA wal_autocheckpoint=0;
 PRAGMA main.journal_size_limit=33554432; PRAGMA recovery.journal_size_limit=33554432;
 PRAGMA main.cache_size=-32768; PRAGMA recovery.cache_size=-32768`); err != nil {
		return err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var conflict bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE name GLOB 'copy_*')`).Scan(&conflict); err != nil || conflict {
		return ErrReplica
	}
	if !s.paired {
		if _, err = tx.ExecContext(ctx, `CREATE TABLE recovery.manifest(id INTEGER PRIMARY KEY CHECK(id=1),commit_id TEXT,high_water INTEGER,signature TEXT);
 INSERT INTO main.recovery_pair(id,commit_id) VALUES(1,'');
 INSERT INTO recovery.manifest VALUES(1,'',0,'');`); err != nil {
			return err
		}
	} else if err = s.checkManifest(ctx, tx, true); err != nil {
		return err
	}
	// A paired store skips the standalone schema migration on Open. Add
	// lookup-only indices on the primary inside the validated attach
	// transaction. The recovery file mirrors rows and needs no such indices.
	if migration != nil {
		// Recheck the independently verified stopped cut and install only
		// its temporary mirrors. Actual activation performs the next commit.
		proof, tables, err := s.regionalActivityPairProofTx(ctx, tx, 0)
		if err != nil || proof != *migration {
			return ErrReplica
		}
		for _, table := range tables {
			if err := table.installTriggers(ctx, tx, false); err != nil {
				return fmt.Errorf("install %s: %w", table.name, err)
			}
		}
	} else {
		if _, err = tx.ExecContext(ctx, workflowObjectIndexes); err != nil {
			return err
		}
		tables, err := mirrorTables(ctx, tx)
		if err != nil {
			return err
		}
		for _, table := range tables {
			if err = table.install(ctx, tx, !s.paired); err != nil {
				return fmt.Errorf("install %s: %w", table.name, err)
			}
		}
		if err = s.advanceReplica(ctx, tx); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.paired = true
	return nil
}

func (s *Store) signature(commit string, water int64, auditHead string, events int64) string {
	mac := hmac.New(sha256.New, s.AuditKey)
	fmt.Fprintf(mac, "sahara-replica-v1/%d/%s/%d/%s/%d", SchemaVersion, commit, water, auditHead, events)
	return fmt.Sprintf("%x", mac.Sum(nil))
}

func (s *Store) checkManifest(ctx context.Context, tx *sql.Tx, paired bool) error {
	var commit, signature, auditHead string
	var water, events int64
	if err := tx.QueryRowContext(ctx, `SELECT commit_id,high_water,signature,
        COALESCE((SELECT hash FROM recovery.copy_audit ORDER BY id DESC LIMIT 1),''),
        (SELECT total FROM recovery.copy_center_counts WHERE kind='total' AND name='events')
        FROM recovery.manifest WHERE id=1`).Scan(&commit, &water, &signature, &auditHead, &events); err != nil {
		return err
	}
	if water < 0 || !hmac.Equal([]byte(signature), []byte(s.signature(commit, water, auditHead, events))) {
		return ErrReplica
	}
	if paired {
		var primary string
		if err := tx.QueryRowContext(ctx, "SELECT commit_id FROM main.recovery_pair WHERE id=1 AND writing=0").Scan(&primary); err != nil || primary != commit {
			return ErrReplica
		}
	}
	return nil
}

func (s *Store) advanceReplica(ctx context.Context, tx *sql.Tx) error {
	if !s.replica.available() {
		return ErrReplica
	}
	var water, events int64
	var auditHead string
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT seq FROM main.sqlite_sequence WHERE name='siem_offsets'),0),
        COALESCE((SELECT hash FROM main.audit ORDER BY id DESC LIMIT 1),''),
        (SELECT total FROM main.center_counts WHERE kind='total' AND name='events')
 FROM main.recovery_pair p JOIN recovery.manifest m ON m.commit_id=p.commit_id WHERE m.id=1 AND p.id=1`).Scan(&water, &auditHead, &events); err != nil {
		return fmt.Errorf("%w: %w", ErrReplica, err)
	}
	commit := uuid.NewString()
	if _, err := tx.ExecContext(ctx, "UPDATE main.recovery_pair SET commit_id=?,writing=0 WHERE id=1", commit); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE recovery.manifest SET commit_id=?,high_water=?,signature=? WHERE id=1", commit, water, s.signature(commit, water, auditHead, events))
	return err
}
