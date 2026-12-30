package control

import (
	"context"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/regional"
	"github.com/Coff0xc/sahara/internal/store"
)

func (s *Server) openRegionalActivity(ctx context.Context) error {
	f, err := s.Store.RegionalActivityFence(ctx)
	if err != nil {
		return regional.ErrActivityAuthority
	}
	if s.Config.RegionalActivityConfig == "" {
		if f != nil {
			return regional.ErrActivityAuthority
		}
		return nil
	}
	c, err := regional.LoadActivityConfig(s.Config.RegionalActivityConfig)
	b, bindingErr := enterprise.ParseBinding(s.Config.EnterpriseSite)
	if err != nil || bindingErr != nil || f == nil || c.Scope.Binding != b || c.ActivityIdentity != f.Confirmed.ActivityAuthorityIdentity || s.Config.EnterprisePolicyFile == "" {
		return regional.ErrActivityAuthority
	}
	if err := s.Store.RequireEnterpriseHome(ctx, b, false); err != nil {
		return regional.ErrActivityAuthority
	}
	s.regionalActivity, err = regional.OpenConfiguredActivityAuthority(ctx, c, []byte(s.Config.AuditKey), false)
	if err != nil {
		return err
	}
	f, err = s.settleRegionalActivity(ctx)
	if err != nil {
		return err
	}
	status, err := s.regionalActivity.Status(ctx, f.Activation.Checkpoint, f.Confirmed)
	if err != nil || status.Migration == nil || *status.Migration != f.Activation.Migration || status.Checkpoint != f.Confirmed {
		return regional.ErrActivityAuthority
	}
	return nil
}

// A durable intent was already authorized in the local writer, including the
// cross-kind event identity reservation. Completing it does not grant a new
// action or execute anything. The independent local confirmation occurs only
// after the exact regional commit has been reread and verified.
func (s *Server) finishRegionalActivity(ctx context.Context, i store.RegionalActivityIntent) error {
	next, err := s.regionalActivity.Commit(ctx, i.Change, i.Previous)
	if err != nil {
		return err
	}
	latest, err := s.regionalActivity.ConfirmChange(ctx, i.Change, i.Previous, next)
	if err != nil {
		return err
	}
	return s.Store.ConfirmRegionalActivity(ctx, i, next, latest)
}

func (s *Server) settleRegionalActivity(ctx context.Context) (*store.RegionalActivityFence, error) {
	for attempt := 0; attempt < 4; attempt++ {
		f, err := s.Store.RegionalActivityFence(ctx)
		if err != nil || f == nil {
			return nil, regional.ErrActivityAuthority
		}
		if f.Pending != nil {
			err = s.finishRegionalActivity(ctx, *f.Pending)
			if err != nil && !errors.Is(err, store.ErrRegionalActivityChanged) {
				return nil, err
			}
			continue
		}
		return f, nil
	}
	return nil, store.ErrRegionalActivityChanged
}

func (s *Server) authorizeRegionalActivity(ctx context.Context, b enterprise.Binding, input store.ActivityAuthorizationInput, approve func(time.Time) (store.ActivityIssuer, error)) (store.ActivityAuthorization, error) {
	if !enterprise.ActivityOperationID(input.Operation) || input.Generation < 1 || input.Node == "" || !enterprise.ActivityOrigin(input.Origin) || input.Expires <= 0 {
		return store.ActivityAuthorization{}, store.ErrActivityAuthorization
	}
	for attempt := 0; attempt < 4; attempt++ {
		f, err := s.settleRegionalActivity(ctx)
		if err != nil {
			return store.ActivityAuthorization{}, err
		}
		state, found, status, err := s.regionalActivity.Read(ctx, input.Operation, "", f.Activation.Checkpoint, f.Confirmed)
		if err != nil {
			return store.ActivityAuthorization{}, err
		}
		if status.Migration == nil || *status.Migration != f.Activation.Migration {
			return store.ActivityAuthorization{}, regional.ErrActivityAuthority
		}
		if status.Checkpoint != f.Confirmed {
			continue
		}
		grant, intent, err := s.Store.PrepareRegionalActivityGrant(ctx, b, input, state, found, f.Confirmed, status.Grants, approve)
		if errors.Is(err, store.ErrRegionalActivityChanged) {
			continue
		}
		if err != nil {
			return store.ActivityAuthorization{}, err
		}
		if intent != nil {
			if err := s.finishRegionalActivity(ctx, *intent); err != nil {
				return store.ActivityAuthorization{}, err
			}
		}
		return grant, nil
	}
	return store.ActivityAuthorization{}, store.ErrRegionalActivityChanged
}

func (s *Server) admitRegionalActivity(ctx context.Context, b enterprise.Binding, node string, generation int, input store.ActivitySubmission, validate func(store.ActivityIssuer, time.Time) error) (enterprise.EventReceipt, error) {
	if !enterprise.ActivityOperationID(input.Authorization) || !enterprise.ValidActivityInput(input.EventInput, node) {
		return enterprise.EventReceipt{}, enterprise.ErrEvent
	}
	for attempt := 0; attempt < 4; attempt++ {
		f, err := s.settleRegionalActivity(ctx)
		if err != nil {
			return enterprise.EventReceipt{}, err
		}
		state, found, status, err := s.regionalActivity.Read(ctx, input.Authorization, "", f.Activation.Checkpoint, f.Confirmed)
		if err != nil {
			return enterprise.EventReceipt{}, err
		}
		if status.Migration == nil || *status.Migration != f.Activation.Migration {
			return enterprise.EventReceipt{}, regional.ErrActivityAuthority
		}
		if status.Checkpoint != f.Confirmed {
			continue
		}
		receipt, intent, err := s.Store.PrepareRegionalActivityAdmission(ctx, b, node, generation, input, state, found, f.Confirmed, validate)
		if errors.Is(err, store.ErrRegionalActivityChanged) {
			continue
		}
		if err != nil {
			return enterprise.EventReceipt{}, err
		}
		if intent != nil {
			if err := s.finishRegionalActivity(ctx, *intent); err != nil {
				return enterprise.EventReceipt{}, err
			}
		}
		return receipt, nil
	}
	return enterprise.EventReceipt{}, store.ErrRegionalActivityChanged
}

func (s *Server) enterpriseEventFromAuthority(ctx context.Context, b enterprise.Binding, id string) (enterprise.EventEnvelope, error) {
	if s.regionalActivity != nil && enterprise.ActivityEventID(id) {
		owned, prefix, err := s.Store.RegionalActivityOwner(ctx, b, id)
		if err != nil {
			return enterprise.EventEnvelope{}, err
		}
		if owned {
			state, found, status, err := s.regionalActivity.Read(ctx, "", id, prefix)
			if err != nil || !found || status.Migration == nil || status.Checkpoint != prefix || state.Accepted == nil || !state.Accepted.Valid(state.Grant) {
				return enterprise.EventEnvelope{}, regional.ErrActivityAuthority
			}
			return state.Accepted.Receipt.Event, nil
		}
	}
	return s.Store.EnterpriseEvent(ctx, b, id)
}
