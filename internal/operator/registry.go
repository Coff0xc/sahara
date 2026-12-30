// Package operator manages named control users. Restoring control.db does
// not roll back the independent account registry or bring back old sessions.
package operator

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

const (
	Analyst       = "analyst"
	Evidence      = "evidence"
	Publisher     = "publisher"
	Auditor       = "auditor"
	Approver      = "approver"
	Administrator = "administrator"
	MaxUsers      = 512
	MaxRevisions  = 4096
)

var (
	ErrInvalid   = errors.New("invalid operator credentials or session")
	ErrIntegrity = errors.New("operator registry integrity check failed")
	ErrConflict  = errors.New("operator ID, status or revision conflict")
	ErrLimit     = errors.New("operator registry limit reached")
	validID      = regexp.MustCompile("^[a-z][a-z0-9-]{0,31}$")
)

type Account struct {
	ID       string `json:"id"`
	Role     string `json:"role"`
	Login    string `json:"login,omitempty"`
	Revision int    `json:"revision"`
	Issued   int64  `json:"issued_at"`
	Expires  int64  `json:"expires_at"`
	Status   string `json:"status"`
}

func (a Account) At(now time.Time) Account {
	if a.Status == "active" {
		if now.Unix() >= a.Expires {
			a.Status = "expired"
		}
		if now.Unix() < a.Issued {
			a.Status = "not_yet_valid"
		}
	}
	return a
}
func ValidRole(role string) bool {
	switch role {
	case Analyst, Evidence, Publisher, Auditor, Approver, Administrator:
		return true
	}
	return false
}

type record struct {
	Account
	Digest   string `json:"digest"`
	Password string `json:"password_hash"`
	Head     string `json:"head"`
}
type Change struct {
	Account
	Action     string            `json:"action"`
	Changed    int64             `json:"changed_at"`
	Previous   string            `json:"previous"`
	Management *ManagementRecord `json:"management,omitempty"`
}

type Registry struct{ StateDir, AuditKey string }

func (r Registry) sign(scope, data string) string {
	mac := hmac.New(sha256.New, []byte(r.AuditKey))
	mac.Write([]byte("sahara/operator/v1/" + scope + "\x00"))
	mac.Write([]byte(data))
	return hex.EncodeToString(mac.Sum(nil))
}

const schema = `
CREATE TABLE IF NOT EXISTS operators (
    id TEXT PRIMARY KEY, revision INTEGER NOT NULL, record TEXT NOT NULL, mac TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS operator_changes (
    id TEXT NOT NULL, revision INTEGER NOT NULL, record TEXT NOT NULL, mac TEXT NOT NULL,
    PRIMARY KEY (id,revision));
PRAGMA user_version=1;`

// Only explicit account creation may initialize a missing registry. Use a
// rollback journal so read-only requests cannot create WAL or SHM files.
func (r Registry) open(ctx context.Context, writable, create bool) (*sql.DB, error) {
	if len(r.AuditKey) < 32 || r.StateDir == "" {
		return nil, ErrIntegrity
	}
	if err := privatefile.CheckDirectory(r.StateDir); err != nil {
		return nil, err
	}
	path := filepath.Join(r.StateDir, "operators.db")
	if create {
		f, err := privatefile.CreateExclusive(path)
		if err == nil {
			if err = f.Close(); err != nil {
				return nil, err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	if _, err := privatefile.StatRegular(path); err != nil {
		return nil, err
	}
	for _, s := range []string{"-journal", "-wal", "-shm"} {
		if _, err := privatefile.StatRegular(path + s); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(3000)")
	q.Add("_pragma", "trusted_schema(OFF)")
	if writable {
		q.Set("mode", "rw")
		q.Add("_pragma", "synchronous(FULL)")
		q.Set("_txlock", "immediate")
	}
	dsn, err := sqliteutil.DSN(path, q)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var version int
	if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err == nil {
		switch {
		case version == 0 && create:
			err = initializeRegistry(ctx, db)
		case version != 1:
			err = ErrIntegrity
		}
	}
	if err == nil {
		err = verifyRegistryLayout(ctx, db)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func initializeRegistry(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version == 0 {
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&count); err != nil {
			return err
		}
		if count != 0 {
			return ErrIntegrity
		}
		if _, err := tx.ExecContext(ctx, schema); err != nil {
			return err
		}
	}
	if err := verifyRegistryLayout(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

type scanner interface{ Scan(...any) error }

func (r Registry) decode(row scanner) (record, error) {
	var a record
	var id, data, mac string
	var v int
	if err := row.Scan(&id, &v, &data, &mac); err != nil {
		return record{}, err
	}
	if len(data) > 2048 || !hmac.Equal([]byte(mac), []byte(r.sign("account", data))) ||
		json.Unmarshal([]byte(data), &a) != nil || !validID.MatchString(id) || id != a.ID ||
		v != a.Revision || !ValidRole(a.Role) || v < 1 || v > MaxRevisions || a.Role == Administrator && a.Login != OIDC ||
		(a.Status != "active" && a.Status != "suspended" && a.Status != "revoked") || a.Expires <= a.Issued || !canonicalRegistryDigest(a.Head) ||
		(a.Login != "" && a.Login != OIDC) || (a.Login == OIDC && (a.Password != "" || !canonicalRegistryDigest(a.Digest))) ||
		a.Login == "" && a.Status == "revoked" && (a.Digest != "" || a.Password != "") ||
		a.Login == "" && a.Status != "revoked" && (!canonicalRegistryDigest(a.Digest) || a.Password == "") {
		return record{}, ErrIntegrity
	}
	return a, nil
}

const selectRecords = "SELECT id,revision,record,mac FROM operators"

func (r Registry) List(ctx context.Context, now time.Time) ([]Account, error) {
	result := []Account{}
	db, err := r.open(ctx, false, false)
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := verifyRegistryLayout(ctx, tx); err != nil {
		return nil, err
	}
	records, err := r.currentRecords(ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, a := range records {
		result = append(result, a.Account.At(now))
	}
	return result, nil
}

func (r Registry) lookup(ctx context.Context, id string, now time.Time) (record, error) {
	if !validID.MatchString(id) {
		return record{}, ErrInvalid
	}
	db, err := r.open(ctx, false, false)
	if errors.Is(err, os.ErrNotExist) {
		return record{}, ErrInvalid
	}
	if err != nil {
		return record{}, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return record{}, err
	}
	defer tx.Rollback()
	if err := verifyRegistryLayout(ctx, tx); err != nil {
		return record{}, err
	}
	a, err := r.currentRecord(ctx, tx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return record{}, ErrInvalid
	}
	if err != nil {
		return record{}, err
	}
	// Authenticate and authorize only a record whose complete, independently
	// signed revision history is consistent in the same transaction.
	if _, err := r.checkHistory(ctx, tx, a); err != nil {
		return record{}, err
	}
	if a.At(now).Status != "active" {
		return record{}, ErrInvalid
	}
	return a, nil
}

// Active returns only the current public grant for an enabled operator.
func (r Registry) Active(ctx context.Context, id string, now time.Time) (Account, error) {
	record, err := r.lookup(ctx, id, now)
	return record.Account, err
}

// Authenticate checks the high-entropy key before running the expensive
// password check. The key by itself never grants access to an API route.
func (r Registry) Authenticate(ctx context.Context, key string, password []byte, now time.Time) (Account, error) {
	raw, ok := strings.CutPrefix(key, "op1.")
	id, _, sep := strings.Cut(raw, ".")
	if !ok || !sep || len(key) > 128 || len(password) > 72 {
		return Account{}, ErrInvalid
	}
	a, err := r.lookup(ctx, id, now)
	if err != nil {
		return Account{}, err
	}
	if a.Login != "" || !hmac.Equal([]byte(a.Digest), []byte(r.sign("login", key))) ||
		bcrypt.CompareHashAndPassword([]byte(a.Password), password) != nil {
		return Account{}, ErrInvalid
	}
	return a.Account, nil
}

// Current is intentionally checked on each request, including after a
// suspension followed by reactivation under the same name.
func (r Registry) Current(ctx context.Context, account Account, now time.Time) error {
	a, err := r.lookup(ctx, account.ID, now)
	if err != nil {
		return err
	}
	if a.Account != account {
		return ErrInvalid
	}
	return nil
}
