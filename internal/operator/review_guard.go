package operator

import (
	"context"
	"time"
)

// WithCurrentReview holds the independent registry's immediate transaction
// while an authorized regional review is committed. Account changes and the
// review have a definite order even when the review uses another database.
// The callback must not operate on the operator registry itself.
func (r Registry) WithCurrentReview(ctx context.Context, account Account, commit func() error) error {
	if !validID.MatchString(account.ID) || account.Role != Approver || commit == nil {
		return ErrInvalid
	}
	db, err := r.open(ctx, true, false)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := verifyRegistryLayout(ctx, tx); err != nil {
		return err
	}
	a, err := r.currentRecord(ctx, tx, account.ID)
	if err != nil || a.Account != account || a.At(time.Now()).Status != "active" {
		return ErrInvalid
	}
	if _, err := r.checkHistory(ctx, tx, a); err != nil {
		return err
	}
	if err := commit(); err != nil {
		return err
	}
	return tx.Rollback()
}
