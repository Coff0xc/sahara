package regional

import (
	"context"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

type ActivityAuthorityStatus struct {
	Checkpoint ActivityCheckpoint `json:"checkpoint"`
	Migration  *ActivityMigration `json:"migration,omitempty"`
	Grants     int                `json:"grants"`
	Accepted   int                `json:"accepted"`
	Conflicts  int                `json:"conflicts"`
}

func (h *activityHistory) status() ActivityAuthorityStatus {
	s := ActivityAuthorityStatus{Checkpoint: h.checkpoint, Migration: h.migration, Grants: len(h.byEvent)}
	for _, state := range h.byEvent {
		if state.Accepted != nil {
			s.Accepted++
		}
		s.Conflicts += len(state.Conflicts)
	}
	return s
}

func (a *ActivityAuthority) Status(ctx context.Context, prefixes ...ActivityCheckpoint) (ActivityAuthorityStatus, error) {
	tx, err := a.begin(ctx, true)
	if err != nil {
		return ActivityAuthorityStatus{}, ErrActivityAuthority
	}
	defer tx.Rollback()
	h, err := a.check(ctx, tx, prefixes...)
	if err != nil {
		return ActivityAuthorityStatus{}, err
	}
	return h.status(), nil
}

// Import requires the exact verified source history, in audit order. A
// partial failure rolls back every record, and retry can confirm an already
// committed identical import. A live authority is never overwritten.
func (a *ActivityAuthority) Import(ctx context.Context, source ActivityMigration, changes []ActivityChange) (ActivityAuthorityStatus, error) {
	if source.SourceSequence <= 0 || source.SourceSequence < int64(len(changes)) || !nonzeroSHA(source.SourceHead) ||
		len(changes) > enterprise.MaxActivityAuthorizations*(2+enterprise.MaxActivityConflicts) {
		return ActivityAuthorityStatus{}, ErrActivityAuthority
	}
	digest, err := enterprise.ActivityChangesSHA256(changes)
	if err != nil || digest != source.ChangesSHA256 {
		return ActivityAuthorityStatus{}, ErrActivityAuthority
	}
	tx, err := a.begin(ctx, false)
	if err != nil {
		return ActivityAuthorityStatus{}, ErrActivityAuthority
	}
	defer tx.Rollback()
	if err := a.lock(ctx, tx); err != nil {
		return ActivityAuthorityStatus{}, err
	}
	h, err := a.check(ctx, tx)
	if err != nil {
		return ActivityAuthorityStatus{}, err
	}
	if h.migration != nil {
		if *h.migration != source || h.checkpoint.Sequence != int64(len(changes))+1 {
			return ActivityAuthorityStatus{}, enterprise.ErrActivityConflict
		}
		return h.status(), nil
	}
	if h.checkpoint.Sequence != 0 {
		return ActivityAuthorityStatus{}, ErrActivityAuthority
	}
	for _, change := range changes {
		if err := h.apply(change); err != nil {
			return ActivityAuthorityStatus{}, err
		}
		if err := a.append(ctx, tx, h, change.Key(), activityEntry{Change: &change}); err != nil {
			return ActivityAuthorityStatus{}, err
		}
	}
	if err := a.append(ctx, tx, h, "migration", activityEntry{Migration: &source}); err != nil {
		return ActivityAuthorityStatus{}, err
	}
	h.migration = &source
	if err := tx.Commit(); err != nil {
		return ActivityAuthorityStatus{}, ErrActivityAuthority
	}
	return h.status(), nil
}
