package control

import (
	"context"
	"time"

	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/store"
)

func (s *Server) pendingReview(ctx context.Context, st reviewState) (*store.ReviewPending, error) {
	if !st.Config.Enabled || !st.Config.Assist {
		return nil, nil
	}
	return s.Store.ReviewPending(ctx, st.Slot, st.Version, st.Cursor)
}

func (s *Server) reviewAISummary(ctx context.Context) (map[string]any, error) {
	states, err := s.reviewStates(ctx)
	if err != nil {
		return nil, err
	}
	var enabled, blocked, first, used int
	for _, st := range states {
		if !st.Config.Enabled || !st.Config.Assist {
			continue
		}
		enabled++
		p, err := s.pendingReview(ctx, st)
		if err != nil {
			return nil, err
		}
		if p != nil {
			blocked++
			if first == 0 {
				first = st.Slot
			}
		}
	}
	var exists bool
	if err := s.Store.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='review_usage')`).Scan(&exists); err != nil {
		return nil, err
	}
	if exists {
		if err := s.Store.DB.QueryRowContext(ctx, `SELECT COALESCE((SELECT calls FROM review_usage WHERE id=1 AND day=?),0)`, time.Now().UTC().Format(time.DateOnly)).Scan(&used); err != nil {
			return nil, err
		}
	}
	lane := s.reviewer.assisted.status()
	return map[string]any{"configured": llm.ReviewConfigured(s.Config), "enabled_rules": enabled, "pending_rules": blocked,
		"first_pending_slot": first, "busy": lane.Busy, "failed": lane.Failed && lane.Enabled, "daily_limit": reviewLimit, "used_today": used}, nil
}
