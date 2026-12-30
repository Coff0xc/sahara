package store

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
)

// RegionalActivityPairProof binds a stopped, independently compared primary
// and recovery copy to the exact signed pair commit and source audit head.
// It records the pre-migration pair, rather than the later active pair ID.
type RegionalActivityPairProof struct {
	CommitID  string `json:"commit_id"`
	AuditHead string `json:"audit_head"`
	Signature string `json:"signature"`
	HighWater int64  `json:"high_water"`
	Events    int64  `json:"events"`
	Tables    int    `json:"tables"`
}

func (p RegionalActivityPairProof) valid() bool {
	return enterprise.ActivityOperationID(p.CommitID) && activityDigestValid(p.AuditHead) && activityDigestValid(p.Signature) && p.HighWater >= 0 && p.Events >= 0 && p.Tables > 0
}

func closedRegionalPairFile(path string) (os.FileInfo, error) {
	if !filepath.IsAbs(path) || privatefile.CheckDatabase(path) != nil {
		return nil, ErrReplica
	}
	info, err := privatefile.StatRegular(path)
	if err != nil || info.Size() <= 0 {
		return nil, ErrReplica
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, ErrReplica
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, ErrReplica
	}
	// The preexisting paired writer requires WAL on both databases. Reading
	// its on-disk mode avoids silently converting a damaged or substituted
	// closed copy to WAL during failed migration activation.
	var header [20]byte
	if _, err := io.ReadFull(f, header[:]); err != nil || string(header[:16]) != "SQLite format 3\x00" || header[18] != 2 || header[19] != 2 {
		return nil, ErrReplica
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			return nil, ErrReplica
		}
	}
	return info, nil
}

// The ordinary pair's existing signed manifest and both-way final row
// comparison remain mandatory. An offline migration also pins the primary
// high water and exact recovery-table layout, including empty optional tables.
// writing is zero during exclusive read/open, one only within Store.Write.
func (s *Store) regionalActivityPairProofTx(ctx context.Context, tx *sql.Tx, writing int) (RegionalActivityPairProof, []mirrorTable, error) {
	var proof RegionalActivityPairProof
	if err := s.checkManifest(ctx, tx, false); err != nil {
		return proof, nil, ErrReplica
	}
	var manifestRows int
	if err := tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM recovery.manifest),commit_id,high_water,signature,
 COALESCE((SELECT hash FROM recovery.copy_audit ORDER BY id DESC LIMIT 1),''),
 (SELECT total FROM recovery.copy_center_counts WHERE kind='total' AND name='events') FROM recovery.manifest WHERE id=1`).Scan(
		&manifestRows, &proof.CommitID, &proof.HighWater, &proof.Signature, &proof.AuditHead, &proof.Events); err != nil || manifestRows != 1 {
		return RegionalActivityPairProof{}, nil, ErrReplica
	}
	var primaryCommit, primaryAudit string
	var primaryWriting int
	var primaryWater, primaryEvents, actualEvents int64
	if err := tx.QueryRowContext(ctx, `SELECT commit_id,writing,COALESCE((SELECT hash FROM main.audit ORDER BY id DESC LIMIT 1),''),
 COALESCE((SELECT seq FROM main.sqlite_sequence WHERE name='siem_offsets'),0),
 (SELECT total FROM main.center_counts WHERE kind='total' AND name='events'),(SELECT COUNT(*) FROM main.events)
 FROM main.recovery_pair WHERE id=1`).Scan(&primaryCommit, &primaryWriting, &primaryAudit, &primaryWater, &primaryEvents, &actualEvents); err != nil ||
		primaryCommit != proof.CommitID || primaryWriting != writing || primaryAudit != proof.AuditHead || primaryWater != proof.HighWater || primaryEvents != proof.Events || actualEvents != primaryEvents {
		return RegionalActivityPairProof{}, nil, ErrReplica
	}
	var integrity string
	if err := tx.QueryRowContext(ctx, `PRAGMA recovery.integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		return RegionalActivityPairProof{}, nil, ErrReplica
	}
	tables, err := mirrorTables(ctx, tx)
	if err != nil {
		return RegionalActivityPairProof{}, nil, err
	}
	proof.Tables = len(tables)
	if !proof.valid() {
		return RegionalActivityPairProof{}, nil, ErrReplica
	}
	expected := map[string]string{"manifest": `CREATE TABLE manifest(id INTEGER PRIMARY KEY CHECK(id=1),commit_id TEXT,high_water INTEGER,signature TEXT)`}
	for _, table := range tables {
		expected["copy_"+table.name] = "CREATE TABLE " + table.copyDefinition()
	}
	rows, err := tx.QueryContext(ctx, `SELECT type,name,COALESCE(sql,'') FROM recovery.sqlite_schema WHERE name NOT GLOB 'sqlite_*' ORDER BY name`)
	if err != nil {
		return RegionalActivityPairProof{}, nil, ErrReplica
	}
	defer rows.Close()
	for rows.Next() {
		var kind, name, ddl string
		if rows.Scan(&kind, &name, &ddl) != nil {
			return RegionalActivityPairProof{}, nil, ErrReplica
		}
		want, found := expected[name]
		if kind != "table" || !found || normalizedBoundaryTrigger(ddl) != normalizedBoundaryTrigger(want) {
			return RegionalActivityPairProof{}, nil, ErrReplica
		}
		delete(expected, name)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil || len(expected) != 0 {
		return RegionalActivityPairProof{}, nil, ErrReplica
	}
	for _, table := range tables {
		if err := table.compare(ctx, tx); err != nil {
			return RegionalActivityPairProof{}, nil, err
		}
	}
	return proof, tables, nil
}

// PreviewRegionalActivityPair opens only closed immutable SQLite databases.
// A single read transaction independently verifies the pair and extracts the
// signed historical activities or already-active regional confirmation.
// The offline caller holds the same exclusive control maintenance lease as
// backup. Neither database nor its companions are created or repaired here.
func PreviewRegionalActivityPair(ctx context.Context, primary, secondary, key string, b enterprise.Binding) (RegionalActivitySource, *RegionalActivityFence, RegionalActivityPairProof, error) {
	var source RegionalActivitySource
	var proof RegionalActivityPairProof
	p, pErr := closedRegionalPairFile(primary)
	r, rErr := closedRegionalPairFile(secondary)
	if pErr != nil || rErr != nil || os.SameFile(p, r) || len(key) < 32 {
		return source, nil, proof, ErrReplica
	}
	q := url.Values{"mode": {"ro"}, "immutable": {"1"}, "_pragma": {"query_only(ON)", "trusted_schema(OFF)", "temp_store(MEMORY)"}}
	dsn, err := sqliteutil.DSN(primary, q)
	if err != nil {
		return source, nil, proof, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return source, nil, proof, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var version int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil || version != SchemaVersion || VerifyControlAuthority(ctx, db) != nil {
		return source, nil, proof, ErrReplica
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return source, nil, proof, err
	}
	defer conn.Close()
	recoveryURI, err := sqliteutil.DSN(secondary, url.Values{"mode": {"ro"}, "immutable": {"1"}})
	if err != nil {
		return source, nil, proof, err
	}
	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS recovery`, recoveryURI); err != nil {
		return source, nil, proof, err
	}
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return source, nil, proof, err
	}
	defer tx.Rollback()
	s := &Store{DB: db, Path: primary, AuditKey: []byte(key)}
	proof, _, err = s.regionalActivityPairProofTx(ctx, tx, 0)
	if err != nil {
		return source, nil, RegionalActivityPairProof{}, err
	}
	fence, err := s.regionalActivityFence(ctx, tx)
	if err != nil {
		return source, nil, RegionalActivityPairProof{}, err
	}
	if fence == nil {
		source, err = s.regionalActivitySource(ctx, tx, b, &proof)
		if err != nil {
			return RegionalActivitySource{}, nil, RegionalActivityPairProof{}, err
		}
	}
	return source, fence, proof, nil
}

// OpenRegionalActivityMigrationWriter reopens only an already paired source
// at its exact verified closed cut. Unlike ordinary startup, it installs no
// persistent schema additions or new commit until activation actually writes
// both WALs. It is exclusively for the stopped, leased migration command.
func OpenRegionalActivityMigrationWriter(ctx context.Context, primary, secondary, key string, proof RegionalActivityPairProof) (*Store, error) {
	p, pErr := closedRegionalPairFile(primary)
	r, rErr := closedRegionalPairFile(secondary)
	if pErr != nil || rErr != nil || os.SameFile(p, r) || !proof.valid() || len(key) < 32 {
		return nil, ErrReplica
	}
	s, err := Open(ctx, primary, key)
	if err != nil {
		return nil, err
	}
	if !s.paired {
		s.Close()
		return nil, ErrReplica
	}
	if valid, err := s.VerifyAudit(ctx); err != nil || !valid {
		s.Close()
		return nil, ErrReplica
	}
	if err := s.attach(ctx, secondary, &proof); err != nil {
		s.Close()
		return nil, ErrReplica
	}
	return s, nil
}
