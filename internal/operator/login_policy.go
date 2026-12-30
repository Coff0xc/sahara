package operator

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"time"
)

// LoginGrant does not carry the issuer's subject, the local subject digest or
// a credential. Binding changes with every revision of the signed local grant.
type LoginGrant struct {
	Account
	Binding string `json:"-"`
}

func (r Registry) loginGrant(a record, profile [32]byte) LoginGrant {
	return LoginGrant{
		Account: a.Account,
		Binding: r.sign("oidc-login-v1", string(profile[:])+"\x00"+a.Head+"\x00"+a.Digest),
	}
}

// LoginBinding is recorded only after the provider and current grant were
// checked. Do not join by display name, provider email or local ID alone.
func (r Registry) LoginBinding(ctx context.Context, a Account, profile [32]byte, now time.Time) (string, error) {
	row, err := r.lookup(ctx, a.ID, now)
	if err != nil {
		return "", err
	}
	if a.Login != OIDC || row.Account != a {
		return "", ErrInvalid
	}
	return r.loginGrant(row, profile).Binding, nil
}

// ActiveLogins enumerates a single, bounded snapshot of signed grants.
// A missing registry cannot establish readiness for enforced sign-in.
func (r Registry) ActiveLogins(ctx context.Context, profile [32]byte, now time.Time) ([]LoginGrant, error) {
	db, err := r.open(ctx, false, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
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
	rows, err := r.currentRecords(ctx, tx)
	if err != nil {
		return nil, err
	}
	var grants []LoginGrant
	for _, a := range rows {
		if a.Login == OIDC && a.At(now).Status == "active" {
			grants = append(grants, r.loginGrant(a, profile))
		}
	}
	return grants, nil
}
