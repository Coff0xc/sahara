package operator

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"errors"
	"os"
	"strings"
	"time"
)

const OIDC = "oidc"

// Identity is accepted from verified claims (or the local provisioning CLI).
// The opaque subject must never be inferred from a name, email or group.
type Identity struct {
	Issuer   string `json:"-"`
	ClientID string `json:"-"`
	Subject  string `json:"-"`
}

func (i Identity) valid() bool {
	if !strings.HasPrefix(i.Issuer, "https://") || len(i.Issuer) > 1024 || i.ClientID == "" || len(i.ClientID) > 256 || i.Subject == "" || len(i.Subject) > 255 {
		return false
	}
	for _, s := range []string{i.Issuer, i.ClientID, i.Subject} {
		for _, r := range s {
			if r < 0x21 || r > 0x7e {
				return false
			}
		}
	}
	return true
}

func (r Registry) subjectDigest(i Identity) string {
	return r.sign("oidc", i.Issuer+"\x00"+i.ClientID+"\x00"+i.Subject)
}

// Bounded scan of authenticated records avoids maintaining a second unsigned
// lookup index. A revoked subject stays reserved to its historical operator.
func (r Registry) matchSubject(ctx context.Context, tx *sql.Tx, digest string) (Account, error) {
	rows, err := tx.QueryContext(ctx, selectRecords+" ORDER BY id LIMIT ?", MaxUsers+1)
	if err != nil {
		return Account{}, err
	}
	defer rows.Close()
	var match Account
	for n := 0; rows.Next(); n++ {
		if n >= MaxUsers {
			return Account{}, ErrLimit
		}
		row, err := r.decode(rows)
		if err != nil {
			return Account{}, err
		}
		if row.Login == OIDC && hmac.Equal([]byte(row.Digest), []byte(digest)) {
			if match.ID != "" {
				return Account{}, ErrIntegrity
			}
			match = row.Account
		}
	}
	if err := rows.Err(); err != nil {
		return Account{}, err
	}
	if match.ID == "" {
		return Account{}, sql.ErrNoRows
	}
	return match, nil
}

func (r Registry) FederatedAccount(ctx context.Context, id Identity, now time.Time) (Account, error) {
	if !id.valid() {
		return Account{}, ErrInvalid
	}
	db, err := r.open(ctx, false, false)
	if errors.Is(err, os.ErrNotExist) {
		return Account{}, ErrInvalid
	}
	if err != nil {
		return Account{}, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Account{}, err
	}
	defer tx.Rollback()
	a, err := r.matchSubject(ctx, tx, r.subjectDigest(id))
	if errors.Is(err, sql.ErrNoRows) || err == nil && a.At(now).Status != "active" {
		return Account{}, ErrInvalid
	}
	if err != nil {
		return Account{}, err
	}
	return a, nil
}
