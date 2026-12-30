package control

import (
	"context"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/regional"
	"github.com/Coff0xc/sahara/internal/store"
)

func localReviewIdentity(identity regional.ReviewIdentity) store.RegionalReviewIdentity {
	return store.RegionalReviewIdentity{Format: identity.Format, ID: identity.ID, Backend: string(identity.Backend), Scope: identity.Scope}
}

func localReviewAnchor(checkpoint regional.ReviewCheckpoint) store.RegionalReviewAnchor {
	return store.RegionalReviewAnchor{RegionalReviewIdentity: localReviewIdentity(checkpoint.ReviewIdentity), Sequence: checkpoint.Sequence, Head: checkpoint.Head}
}

func regionalReviewPrefix(anchor store.RegionalReviewAnchor) regional.ReviewCheckpoint {
	return regional.ReviewCheckpoint{ReviewIdentity: regional.ReviewIdentity{Format: anchor.Format, ID: anchor.ID, Backend: regional.Backend(anchor.Backend), Scope: anchor.Scope}, Sequence: anchor.Sequence, Head: anchor.Head}
}

// bindRegionalReviewAnchor establishes the first independently signed local
// checkpoint, or proves the previously acknowledged prefix after restart.
func (s *Server) bindRegionalReviewAnchor(ctx context.Context, previous *store.RegionalReviewAnchor) error {
	for range 4 {
		if previous != nil {
			_, err := s.regionalReview.Checkpoint(ctx, regionalReviewPrefix(*previous))
			return err
		}
		checkpoint, err := s.regionalReview.Checkpoint(ctx)
		if err != nil {
			return err
		}
		err = s.Store.ConfirmRegionalReviewAnchor(ctx, nil, localReviewAnchor(checkpoint), nil)
		if !errors.Is(err, store.ErrRegionalReviewAnchorChanged) {
			return err
		}
		previous, err = s.Store.RegionalReviewAnchor(ctx)
		if err != nil {
			return regional.ErrReviewAuthority
		}
	}
	return regional.ErrReviewAuthority
}

func (s *Server) regionalReviewPrevious(ctx context.Context) (*store.RegionalReviewAnchor, error) {
	previous, err := s.Store.RegionalReviewAnchor(ctx)
	if err != nil || previous == nil {
		return nil, regional.ErrReviewAuthority
	}
	return previous, nil
}

// Confirm the regional receipt and the latest local acknowledgement in one
// regional read snapshot before the independent local CAS. If another request
// advanced the local watermark, repeat the readback rather than the mutation.
func (s *Server) confirmRegionalReviewReceipt(ctx context.Context, previous *store.RegionalReviewAnchor, receipt regional.ReviewReceipt, authorize func(time.Time) error) error {
	for range 4 {
		witnessed := *previous
		witnessed.Sequence, witnessed.Head = receipt.Sequence, receipt.Head
		if _, err := s.regionalReview.Checkpoint(ctx, regionalReviewPrefix(*previous), regionalReviewPrefix(witnessed)); err != nil {
			return err
		}
		next := witnessed
		if next.Sequence < previous.Sequence {
			next = *previous
		}
		err := s.Store.ConfirmRegionalReviewAnchor(ctx, previous, next, func() error { return authorize(time.Now().UTC()) })
		if !errors.Is(err, store.ErrRegionalReviewAnchorChanged) {
			return err
		}
		previous, err = s.regionalReviewPrevious(ctx)
		if err != nil {
			return err
		}
	}
	return regional.ErrReviewAuthority
}
