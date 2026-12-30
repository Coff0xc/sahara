package operator

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"golang.org/x/crypto/bcrypt"
)

// Mutation is accepted only by the local control owner. Never serialize
// its Password, return a raw login key, or accept an unversioned edit.
type Mutation struct {
	ID, Action, Role, Output string
	Revision                 int
	Lifetime                 time.Duration
	Password                 []byte   `json:"-"`
	Identity                 Identity `json:"-"`
}

func (m Mutation) validate() error {
	if !validID.MatchString(m.ID) {
		return errors.New("require lowercase operator ID (1-32 characters, starting with a letter)")
	}
	creating := m.Action == "create" || m.Action == "enroll"
	if (creating && m.Revision != 0) || (!creating && m.Revision < 1) {
		return errors.New("supply the current --revision for account changes")
	}
	if creating || m.Action == "role" {
		if !ValidRole(m.Role) {
			return errors.New("require role analyst, evidence, publisher, auditor, approver or OIDC-only administrator")
		}
		if m.Action == "create" && m.Role == Administrator {
			return errors.New("administrator requires an enrolled OIDC identity")
		}
	} else if m.Role != "" {
		return ErrConflict
	}
	if m.Action != "enroll" && m.Identity != (Identity{}) {
		return ErrConflict
	}
	switch m.Action {
	case "enroll", "renew":
		if (m.Action == "enroll" && !m.Identity.valid()) || len(m.Password) > 0 || m.Output != "" || m.Lifetime < time.Minute || m.Lifetime > 365*24*time.Hour {
			return errors.New("OIDC enrollment requires an issuer, client ID and subject; lifetime is 1m to 8760h")
		}
	case "create", "rotate":
		if filepath.Ext(m.Output) != ".token" || m.Lifetime < time.Minute || m.Lifetime > 365*24*time.Hour {
			return errors.New("require a new .token file and lifetime from 1 minute to 365 days")
		}
		if !utf8.Valid(m.Password) || utf8.RuneCount(m.Password) < 15 || len(m.Password) > 72 ||
			bytes.IndexFunc(m.Password, unicode.IsControl) >= 0 || len(bytes.TrimSpace(m.Password)) == 0 {
			return errors.New("password must contain at least 15 characters and at most 72 UTF-8 bytes, without control characters")
		}
	case "role", "suspend", "resume", "revoke":
		if len(m.Password) > 0 || m.Output != "" || m.Lifetime != 0 {
			return ErrConflict
		}
	default:
		return errors.New("unknown operator action")
	}
	return nil
}

func (r Registry) Apply(ctx context.Context, m Mutation, now time.Time) (Account, error) {
	if err := m.validate(); err != nil {
		return Account{}, err
	}
	issue := m.Action == "create" || m.Action == "rotate"
	var key string
	var hash []byte
	if issue {
		if err := privatefile.CheckDirectory(filepath.Dir(m.Output)); err != nil {
			return Account{}, err
		}
		dest, err := filepath.Abs(m.Output)
		if err != nil {
			return Account{}, err
		}
		state, err := filepath.Abs(r.StateDir)
		if err != nil {
			return Account{}, err
		}
		if rel, err := filepath.Rel(state, dest); err == nil && filepath.IsLocal(rel) {
			return Account{}, errors.New("keep operator keys outside control state")
		}
		hash, err = bcrypt.GenerateFromPassword(m.Password, 12)
		if err != nil {
			return Account{}, err
		}
		key = "op1." + m.ID + "." + rand.Text() + rand.Text()
	}
	creating := m.Action == "create" || m.Action == "enroll"
	db, err := r.open(ctx, true, creating)
	if err != nil {
		return Account{}, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Account{}, err
	}
	defer tx.Rollback()
	if err := verifyRegistryLayout(ctx, tx); err != nil {
		return Account{}, err
	}
	a, err := r.currentRecord(ctx, tx, m.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Account{}, err
	}
	if creating {
		if err == nil {
			return Account{}, ErrConflict
		}
		records, err := r.currentRecords(ctx, tx)
		if err != nil {
			return Account{}, err
		}
		if len(records) >= MaxUsers {
			return Account{}, ErrLimit
		}
		a = record{Account: Account{ID: m.ID, Role: m.Role, Status: "active"}}
		if m.Action == "enroll" {
			a.Login = OIDC
			a.Digest = r.subjectDigest(m.Identity)
			if _, err = r.matchVerifiedSubject(ctx, tx, records, a.Digest); !errors.Is(err, sql.ErrNoRows) {
				if err != nil {
					return Account{}, err
				}
				return Account{}, ErrConflict
			}
		}
	} else {
		if err != nil || a.Revision != m.Revision || a.Status == "revoked" {
			return Account{}, ErrConflict
		}
		// Always leave room for an irreversible revocation.
		if a.Revision >= MaxRevisions || (a.Revision == MaxRevisions-1 && m.Action != "revoke") {
			return Account{}, ErrLimit
		}
		if _, err = r.checkHistory(ctx, tx, a); err != nil {
			return Account{}, err
		}
		if err := transitionAccount(&a, m, now); err != nil {
			return Account{}, err
		}
	}
	if issue || m.Action == "enroll" || m.Action == "renew" {
		a.Issued, a.Expires = now.Unix(), now.Add(m.Lifetime).Unix()
	}
	if issue {
		a.Digest, a.Password = r.sign("login", key), string(hash)
	}
	if _, err := r.recordAccountChange(ctx, tx, &a, m.Action, now, nil); err != nil {
		return Account{}, err
	}
	if issue {
		if err = privatefile.WriteExclusive(m.Output, []byte(key+"\n")); err != nil {
			return Account{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		if issue {
			return Account{}, errors.Join(err, errors.New("key file written, check operator history before use or retry"))
		}
		return Account{}, err
	}
	return a.At(now), nil
}

// Both the local owner and the bounded named management entry point use
// the same account state machine and independently signed change record.
func transitionAccount(a *record, m Mutation, now time.Time) error {
	switch m.Action {
	case "rotate":
		if a.Login != "" {
			return ErrConflict
		}
	case "renew":
		if a.Login != OIDC {
			return ErrConflict
		}
	case "suspend":
		if a.Status != "active" {
			return ErrConflict
		}
		a.Status = "suspended"
	case "resume":
		if a.Status != "suspended" || a.Expires <= now.Unix() {
			return ErrConflict
		}
		a.Status = "active"
	case "revoke":
		a.Status = "revoked"
		if a.Login != OIDC {
			a.Password, a.Digest = "", ""
		}
	case "role":
		if a.Role == m.Role || m.Role == Administrator && a.Login != OIDC {
			return ErrConflict
		}
		a.Role = m.Role
	default:
		return ErrConflict
	}
	return nil
}

func (r Registry) recordAccountChange(ctx context.Context, tx *sql.Tx, a *record, action string, now time.Time, management *ManagementRecord) (Change, error) {
	a.Revision++
	change := Change{Account: a.Account, Action: action, Changed: now.Unix(), Previous: a.Head, Management: management}
	raw, err := json.Marshal(change)
	if err != nil {
		return Change{}, err
	}
	a.Head = r.sign("change", string(raw))
	if _, err := tx.ExecContext(ctx, "INSERT INTO operator_changes VALUES(?,?,?,?)", a.ID, a.Revision, string(raw), a.Head); err != nil {
		return Change{}, err
	}
	body, err := json.Marshal(a)
	if err != nil {
		return Change{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO operators VALUES(?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET revision=excluded.revision,record=excluded.record,mac=excluded.mac`, a.ID, a.Revision, string(body), r.sign("account", string(body))); err != nil {
		return Change{}, err
	}
	return change, nil
}

func (r Registry) History(ctx context.Context, id string) ([]Change, error) {
	if !validID.MatchString(id) {
		return nil, ErrInvalid
	}
	db, err := r.open(ctx, false, false)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := verifyRegistryLayout(ctx, tx); err != nil {
		return nil, err
	}
	a, err := r.currentRecord(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	return r.checkHistory(ctx, tx, a)
}
func (r Registry) checkHistory(ctx context.Context, tx *sql.Tx, a record) ([]Change, error) {
	rows, err := tx.QueryContext(ctx, "SELECT revision,record,mac FROM operator_changes WHERE id=? ORDER BY revision LIMIT ?", a.ID, MaxRevisions+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var changes []Change
	previous := ""
	for rows.Next() {
		var revision int
		var data, mac string
		var item Change
		if err := rows.Scan(&revision, &data, &mac); err != nil {
			return nil, err
		}
		if len(data) > 1024 || !hmac.Equal([]byte(mac), []byte(r.sign("change", data))) ||
			json.Unmarshal([]byte(data), &item) != nil || item.ID != a.ID || revision != len(changes)+1 ||
			item.Revision != revision || item.Previous != previous || revision > MaxRevisions || !validManagedChange(item) {
			return nil, ErrIntegrity
		}
		previous = mac
		changes = append(changes, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if previous != a.Head || len(changes) != a.Revision || changes[len(changes)-1].Account != a.Account {
		return nil, ErrIntegrity
	}
	return changes, nil
}
