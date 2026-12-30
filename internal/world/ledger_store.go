package world

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"

	_ "modernc.org/sqlite"
)

const ledgerDatabase = "purchase-ledger.db"
const ledgerApplicationID = 0x53484c47 // SHLG

const ledgerSchema = `
CREATE TABLE ledger_world (
 id INTEGER PRIMARY KEY CHECK(id=1),
 spec TEXT NOT NULL, state TEXT NOT NULL,
 genesis_sha TEXT NOT NULL CHECK(length(genesis_sha)=64),
 current_sha TEXT NOT NULL CHECK(length(current_sha)=64),
 head_sha TEXT NOT NULL CHECK(length(head_sha)=64)
);
CREATE TABLE ledger_credentials (
 actor_id TEXT PRIMARY KEY,
 token_sha TEXT UNIQUE NOT NULL CHECK(length(token_sha)=64)
);
CREATE TABLE ledger_events (
 seq INTEGER PRIMARY KEY CHECK(seq>0),
 command_id TEXT UNIQUE NOT NULL,
 event TEXT NOT NULL
);
`

// Ledger is the authoritative, durable synthetic purchase domain. Its wire
// format, schema identity and API remain compatible with existing worlds.
type Ledger struct {
	*domainLedger[LedgerSpec, LedgerState, LedgerCommand, LedgerEvent]
}

var purchaseDomain = domainLedgerSpec[LedgerSpec, LedgerState, LedgerCommand, LedgerEvent]{
	filename: ledgerDatabase, applicationID: ledgerApplicationID, version: LedgerVersion,
	initialize: initializeLedger, validate: validateLedgerState, reduce: reduceLedger,
	event: purchaseEvent,
}

type LedgerVerification struct {
	WorldID       string `json:"world_id"`
	Revision      int64  `json:"revision"`
	Events        int64  `json:"events"`
	GenesisSHA256 string `json:"genesis_sha256"`
	StateSHA256   string `json:"state_sha256"`
	HeadSHA256    string `json:"head_sha256"`
}

// CreateLedger provisions a new local purchase world with unique actor tokens.
func CreateLedger(ctx context.Context, dir string, spec LedgerSpec, tokens map[string]string) (*Ledger, error) {
	ledger, err := createDomainLedger(ctx, dir, spec, tokens, purchaseDomain)
	if err != nil {
		return nil, err
	}
	return &Ledger{ledger}, nil
}

func OpenLedger(ctx context.Context, dir string) (*Ledger, error) {
	ledger, err := openDomainLedger(ctx, dir, purchaseDomain)
	if err != nil {
		return nil, err
	}
	return &Ledger{ledger}, nil
}

func (ledger *Ledger) Preview(ctx context.Context, cred LedgerCredential, command LedgerCommand) (LedgerPreview, error) {
	p, err := ledger.preview(ctx, cred, command)
	if err != nil {
		return LedgerPreview{}, err
	}
	return LedgerPreview{WorldID: p.WorldID, Actor: p.Actor, Role: p.Role, Command: p.Command,
		BeforeSHA256: p.BeforeSHA256, AfterSHA256: p.AfterSHA256, ChangedOrders: p.Changed, NextState: p.NextState}, nil
}

func createLedgerFile(ctx context.Context, dir, filename string, appID, version int, spec, state any, hashes map[string]string) error {
	if dir == "" {
		return fmt.Errorf("%w: state directory required", ErrLedgerRule)
	}
	path := filepath.Join(dir, filename)
	if err := privatefile.PrepareDatabase(path); err != nil {
		return err
	}
	if err := privatefile.CheckDirectory(filepath.Dir(path)); err != nil {
		return err
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); err == nil {
			return fmt.Errorf("%w: ledger already exists or has companion files", ErrLedgerConflict)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	stage, err := privatefile.MkdirTemp(dir, ".domain-ledger-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	file := filepath.Join(stage, filename)
	created, err := privatefile.CreateExclusive(file)
	if err != nil {
		return err
	}
	if err := created.Close(); err != nil {
		return err
	}
	db, err := openLedgerDB(ctx, file)
	if err != nil {
		return err
	}
	initializeErr := initializeLedgerDB(ctx, db, appID, version, spec, state, hashes)
	if err := errors.Join(initializeErr, db.Close()); err != nil {
		return err
	}
	if err := privatefile.Publish(file, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errors.Join(ErrLedgerConflict, err)
		}
		return err
	}
	return nil
}

func initializeLedgerDB(ctx context.Context, db *sql.DB, appID, version int, spec, state any, hashes map[string]string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=%d;", appID, version)+ledgerSchema); err != nil {
		return err
	}
	genesisSHA := ledgerDigest(spec)
	if _, err := tx.ExecContext(ctx, "INSERT INTO ledger_world(id,spec,state,genesis_sha,current_sha,head_sha) VALUES(1,?,?,?,?,?)", ledgerJSON(spec), ledgerJSON(state), genesisSHA, ledgerDigest(state), genesisSHA); err != nil {
		return err
	}
	for actorID, hash := range hashes {
		if _, err := tx.ExecContext(ctx, "INSERT INTO ledger_credentials(actor_id,token_sha) VALUES(?,?)", actorID, hash); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Open only an existing private ledger database. Domain validation follows
// in the same existing SQLite authority; no missing database is initialized.
func openLedgerFile(ctx context.Context, dir, filename string) (*sql.DB, error) {
	if dir == "" {
		return nil, fmt.Errorf("%w: state directory required", ErrLedgerRule)
	}
	path := filepath.Join(dir, filename)
	if err := privatefile.CheckDirectory(filepath.Dir(path)); err != nil {
		return nil, err
	}
	if _, err := privatefile.StatRegular(path); err != nil {
		return nil, err
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := privatefile.StatRegular(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	db, err := openLedgerDB(ctx, path)
	if err != nil {
		return nil, err
	}
	return db, nil
}

func openLedgerDB(ctx context.Context, path string) (*sql.DB, error) {
	dsn, err := sqliteutil.DSN(path, url.Values{"mode": {"rw"}, "_pragma": {"busy_timeout(5000)", "synchronous(FULL)", "foreign_keys(1)", "trusted_schema(OFF)"}, "_txlock": {"immediate"}})
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

type ledgerLayoutQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// No user-provided DDL or triggers are part of the ledger's contract. The
// expected implicit indexes enforce actor, credential and command identity.
// Compare SQLite's exact stored statements, not only application_id or
// user_version, before opening and on every authoritative transaction.
func verifyLedgerLayout(ctx context.Context, query ledgerLayoutQuery, appID, version int) error {
	for _, pragma := range []struct {
		query string
		want  int
	}{
		{"PRAGMA application_id", appID},
		{"PRAGMA user_version", version},
		{"PRAGMA trusted_schema", 0},
	} {
		var actual int
		if err := query.QueryRowContext(ctx, pragma.query).Scan(&actual); err != nil {
			return err
		}
		if actual != pragma.want {
			return fmt.Errorf("%w: unsupported ledger schema configuration", ErrLedgerIntegrity)
		}
	}
	type key struct{ kind, name, table string }
	statements := strings.Split(strings.TrimSpace(ledgerSchema), ";")
	expected := map[key]string{
		{"table", "ledger_world", "ledger_world"}:                                strings.TrimSpace(statements[0]),
		{"table", "ledger_credentials", "ledger_credentials"}:                    strings.TrimSpace(statements[1]),
		{"table", "ledger_events", "ledger_events"}:                              strings.TrimSpace(statements[2]),
		{"index", "sqlite_autoindex_ledger_credentials_1", "ledger_credentials"}: "",
		{"index", "sqlite_autoindex_ledger_credentials_2", "ledger_credentials"}: "",
		{"index", "sqlite_autoindex_ledger_events_1", "ledger_events"}:           "",
	}
	rows, err := query.QueryContext(ctx, "SELECT type,name,tbl_name,COALESCE(sql,'') FROM sqlite_schema LIMIT 7")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var actual key
		var ddl string
		if err := rows.Scan(&actual.kind, &actual.name, &actual.table, &ddl); err != nil {
			return err
		}
		if want, ok := expected[actual]; !ok || want != ddl {
			return fmt.Errorf("%w: unexpected ledger layout", ErrLedgerIntegrity)
		}
		delete(expected, actual)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(expected) != 0 {
		return fmt.Errorf("%w: incomplete ledger layout", ErrLedgerIntegrity)
	}
	return nil
}

func ledgerJSON(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

func ledgerTokenHash(token string) (string, bool) {
	if len(token) != 43 {
		return "", false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(decoded) != 32 || base64.RawURLEncoding.EncodeToString(decoded) != token {
		return "", false
	}
	hash := sha256.Sum256(decoded)
	return hex.EncodeToString(hash[:]), true
}

func validateDomainTokens(actorIDs []string, tokens map[string]string) (map[string]string, error) {
	if len(tokens) != len(actorIDs) {
		return nil, fmt.Errorf("%w: every local actor needs its own token", ErrLedgerRule)
	}
	seen, hashes := map[string]bool{}, map[string]string{}
	for _, actorID := range actorIDs {
		hash, valid := ledgerTokenHash(tokens[actorID])
		if !valid || seen[hash] {
			return nil, fmt.Errorf("%w: invalid or duplicate actor token", ErrLedgerRule)
		}
		seen[hash], hashes[actorID] = true, hash
	}
	return hashes, nil
}

// Every genesis identity has exactly one canonical private token hash. A
// malformed, missing or unrelated credential row invalidates the authority;
// revoked identities keep their original row but cannot authenticate.
func validateDomainCredentialLayout(ctx context.Context, tx *sql.Tx, actorIDs []string) error {
	rows, err := tx.QueryContext(ctx, "SELECT actor_id,token_sha FROM ledger_credentials ORDER BY actor_id LIMIT ?", len(actorIDs)+1)
	if err != nil {
		return err
	}
	defer rows.Close()
	index := 0
	for rows.Next() {
		var actorID, hash string
		if err := rows.Scan(&actorID, &hash); err != nil {
			return err
		}
		raw, err := hex.DecodeString(hash)
		if index >= len(actorIDs) || actorID != actorIDs[index] || err != nil || len(raw) != sha256.Size || hex.EncodeToString(raw) != hash {
			return fmt.Errorf("%w: invalid ledger credential layout", ErrLedgerIntegrity)
		}
		index++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if index != len(actorIDs) {
		return fmt.Errorf("%w: missing ledger credential", ErrLedgerIntegrity)
	}
	return nil
}

func authenticateDomain(ctx context.Context, tx *sql.Tx, state domainState, cred LedgerCredential) (LedgerActor, error) {
	actor, found := state.ledgerActor(cred.Actor)
	digest, valid := ledgerTokenHash(cred.Token)
	if !found || !valid || !actor.Active {
		return LedgerActor{}, ErrLedgerPermission
	}
	var stored string
	if err := tx.QueryRowContext(ctx, "SELECT token_sha FROM ledger_credentials WHERE actor_id=?", cred.Actor).Scan(&stored); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return LedgerActor{}, ErrLedgerPermission
		}
		return LedgerActor{}, err
	}
	if subtle.ConstantTimeCompare([]byte(stored), []byte(digest)) != 1 {
		return LedgerActor{}, ErrLedgerPermission
	}
	return actor, nil
}
