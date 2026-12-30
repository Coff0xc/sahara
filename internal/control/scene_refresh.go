package control

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/store"
)

// Both callers use the same gate, reservation ledger and transaction path.
// No network operation runs inside a store transaction or a release lock.
func (s *Server) generateScene(ctx context.Context, revision int, requestID string, due int64, now time.Time) (string, error) {
	started := time.Now()
	if !s.sceneBusySince.CompareAndSwap(0, started.Unix()) {
		return "busy", nil
	}
	defer s.sceneBusySince.Store(0)
	base, err := s.readSceneState(ctx)
	if err != nil {
		return "", err
	}
	automatic := due != 0
	if base.Revision != revision || automatic && (base.Active == nil || base.NextRefreshAt != due || now.Unix() < due) {
		return "", errSceneConflict
	}
	owner := swarmOwner(ctx)
	if automatic {
		owner = "service:scene-refresh"
		requestID = strconv.Itoa(base.DistributionRevision) + "/" + strconv.FormatInt(due, 10)
	}
	ctx = store.WithSceneRequest(ctx, owner, requestID)
	var proposal llm.SceneProposal
	var observed, committed, reviews map[string][3]int
	reason := "model_unconfigured"
	if llm.ReviewConfigured(s.Config) {
		// Read both windows from the same tenant transaction and release it
		// before making the externally budgeted request.
		err = s.Store.Read(ctx, func(tx *sql.Tx) error {
			var e error
			if observed, e = sceneActivity(ctx, tx, now); e != nil {
				return e
			}
			committed, reviews, e = sceneConfirmed(ctx, tx, now)
			return e
		})
		if err != nil {
			return "", err
		}
		feedback := llm.SceneFeedback{Deployed: s.sceneDeployment(), Active: base.Active, Observed: observed, Committed: committed, Reviews: reviews}
		proposal, reason = llm.GenerateScene(ctx, s.reviewModelConfig(0, 0, s.Config.ReviewCallTimeout()), revision+1, now, feedback)
	}
	// Never report a duplicate as another model failure on the dashboard.
	if reason == "duplicate_request" && !automatic {
		return reason, nil
	}
	settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	err = s.Store.Write(settle, func(tx *sql.Tx) error {
		st, err := s.sceneStateTx(settle, tx)
		if err != nil {
			return err
		}
		if st.Revision != revision || automatic && st.NextRefreshAt != due {
			return errSceneConflict
		}
		st.LastAttempt = sceneAttempt{Reason: reason, At: now.Unix(), Model: proposal.Model, CallID: proposal.CallID, Automatic: automatic, Reserved: proposal.Reserved, UsageState: proposal.UsageState, Usage: proposal.Usage, Price: proposal.Price}
		st.LastAttempt.ElapsedMS = time.Since(started).Milliseconds()
		change := "generation_failed"
		if reason == "" {
			plan := sceneVersion{Scene: proposal.Scene, GeneratedAt: now.Unix(), Model: proposal.Model, CallID: proposal.CallID, Automatic: automatic, ObservedHour: observed, CommittedHour: committed, ReviewHour: reviews}
			if base.Active != nil {
				plan.BasedOnVersion = base.Active.Version
			}
			for _, e := range proposal.Scene.Events {
				plan.Parents = append(plan.Parents, e.Parent)
			}
			if err = s.Store.Audit(settle, tx, "scene_generated", map[string]any{"plan": plan}); err != nil {
				return err
			}
			change = "preview"
			st.LastAttempt.Reason = "accepted"
			st.Revision++
			if automatic {
				change = "refresh"
				st.DistributionRevision = st.Revision
				st.Active = &plan.Scene
			}
		}
		if automatic {
			st.schedule(now)
		}
		return s.Store.Audit(settle, tx, "scene_state", map[string]any{"state": st, "change": change})
	})
	return reason, err
}

func (s *Server) refreshScene(ctx context.Context, now time.Time) error {
	// A schedule created before enterprise policy adoption does not
	// authorize future spending under that policy.
	if s.Config.EnterprisePolicyFile != "" {
		return nil
	}
	st, err := s.readSceneState(ctx)
	if err != nil || st.Active == nil || st.NextRefreshAt == 0 || st.NextRefreshAt > now.Unix() {
		return err
	}
	_, err = s.generateScene(ctx, st.Revision, "", st.NextRefreshAt, now)
	return err
}

func (s *Server) sceneLoop(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if err := s.refreshScene(ctx, now); err != nil && !errors.Is(err, errSceneConflict) && ctx.Err() == nil {
				slog.Warn("scene refresh failed", "component", "control", "error_class", "storage")
			}
		}
	}
}
