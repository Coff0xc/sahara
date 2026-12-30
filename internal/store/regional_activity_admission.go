package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/google/uuid"
)

func (s *Store) currentRegionalActivity(ctx context.Context, tx *sql.Tx, prefix enterprise.ActivityCheckpoint) (*RegionalActivityFence, error) {
	f, err := s.regionalActivityFence(ctx, tx)
	if err != nil || f == nil {
		return nil, ErrRegionalActivity
	}
	if f.Confirmed != prefix || f.Pending != nil {
		return nil, ErrRegionalActivityChanged
	}
	return f, nil
}

// PrepareRegionalActivityGrant is the same named administrator and current
// registration boundary used by the legacy intake. Region reads happen before
// this transaction and have to equal the signed local confirmed prefix. Once
// a new intent is durable, subsequent retries finalize that exact grant.
func (s *Store) PrepareRegionalActivityGrant(ctx context.Context, b enterprise.Binding, input ActivityAuthorizationInput,
	state enterprise.ActivityState, found bool, prefix enterprise.ActivityCheckpoint, grants int, approve func(time.Time) (ActivityIssuer, error)) (ActivityAuthorization, *RegionalActivityIntent, error) {
	var grant ActivityAuthorization
	var intent *RegionalActivityIntent
	actor, _ := ctx.Value(actorKey{}).(auditActor)
	if actor.ID == "" || actor.Role != operator.Administrator || actor.Reference == "" || approve == nil ||
		!enterprise.ActivityOperationID(input.Operation) || input.Generation < 1 || input.Node == "" || !enterprise.ActivityOrigin(input.Origin) || input.Expires <= 0 {
		return grant, nil, ErrActivityAuthorization
	}
	err := s.Write(ctx, func(tx *sql.Tx) error {
		f, err := s.currentRegionalActivity(ctx, tx, prefix)
		if err != nil {
			return err
		}
		scope, directory, err := activeActivityScope(ctx, tx, b, input.Node, input.Generation)
		if err != nil {
			return err
		}
		if scope != f.Confirmed.Scope {
			return enterprise.ErrScope
		}
		if _, err := directory.Resolve(b, input.Node, input.Generation); err != nil {
			return err
		}
		now := time.Now().UTC()
		issuer, err := approve(now)
		if err != nil {
			return err
		}
		if issuer.Account.Role != operator.Administrator || issuer.Account.Login != operator.OIDC || actor.ID != "operator:"+issuer.Account.ID || actor.Reference != issuer.Session || issuer.Policy == "" {
			return ErrActivityAuthorization
		}
		if found {
			if !state.Grant.Valid() || state.Grant.Scope != scope || state.Grant.ActivityAuthorizationInput != input || state.Grant.Issuer != issuer {
				return ErrActivityConflict
			}
			grant = state.Grant
			return nil
		}
		if input.Expires <= now.Unix() || input.Expires > now.Add(time.Hour).Unix() || input.Expires > issuer.Expires {
			return ErrActivityAuthorization
		}
		if grants < 0 || grants >= enterprise.MaxActivityAuthorizations {
			return enterprise.ErrEventLimit
		}
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		grant = ActivityAuthorization{ActivityAuthorizationInput: input, Scope: scope, EventID: id.String(), Issued: now.Unix(), Issuer: issuer}
		var occupied bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit WHERE (action='enterprise_activity_authorized' AND json_extract(detail,'$.grant.event_id')=?) OR
 (action='regional_activity_reserved' AND json_extract(detail,'$.event_id')=? AND json_extract(detail,'$.kind')='grant')) OR
 EXISTS(SELECT 1 FROM events WHERE id=?) OR EXISTS(SELECT 1 FROM ssh_lifecycle WHERE id=?)`, grant.EventID, grant.EventID, grant.EventID, grant.EventID).Scan(&occupied); err != nil {
			return err
		}
		if occupied {
			return ErrActivityConflict
		}
		intent, err = s.reserveRegionalActivity(ctx, tx, f, grant.Operation, grant.EventID, enterprise.ActivityChange{Grant: &grant})
		return err
	})
	if err != nil {
		return ActivityAuthorization{}, nil, err
	}
	return grant, intent, nil
}

// PrepareRegionalActivityAdmission keeps the old status-only input, current
// node registration and grant expiry/issuer checks. The local writer decides
// whether the event ID already belongs to v1/SSH and durably reserves it
// before a regional transaction can become visible.
func (s *Store) PrepareRegionalActivityAdmission(ctx context.Context, b enterprise.Binding, node string, generation int, input ActivitySubmission,
	state enterprise.ActivityState, found bool, prefix enterprise.ActivityCheckpoint, validate func(ActivityIssuer, time.Time) error) (enterprise.EventReceipt, *RegionalActivityIntent, error) {
	var receipt enterprise.EventReceipt
	var intent *RegionalActivityIntent
	e := input.EventInput
	if !enterprise.ActivityOperationID(input.Authorization) || !enterprise.ValidActivityInput(e, node) || validate == nil {
		return receipt, nil, enterprise.ErrEvent
	}
	digest, err := enterprise.ActivityInputDigest(e)
	if err != nil {
		return receipt, nil, err
	}
	id := e.Observation.EventID.String()
	err = s.Write(ctx, func(tx *sql.Tx) error {
		f, err := s.currentRegionalActivity(ctx, tx, prefix)
		if err != nil {
			return err
		}
		scope, directory, err := activeActivityScope(ctx, tx, b, node, generation)
		if err != nil {
			return err
		}
		grant := state.Grant
		if scope != f.Confirmed.Scope || !found || !grant.Valid() || grant.Operation != input.Authorization || grant.Scope != scope || grant.EventID != id || grant.Node != node || grant.Generation != generation || grant.Origin != e.Origin {
			return ErrActivityAuthorization
		}
		now := time.Now().UTC()
		e.Received = now
		next, err := enterprise.NewEventLedger(1).RecordVerified(scope, e, enterprise.EventAuthority{Directory: directory, Node: node, Generation: generation, Origin: grant.Origin})
		if err != nil {
			return err
		}
		reason := ""
		if state.Accepted != nil {
			if !state.Accepted.Valid(grant) {
				return ErrRegionalActivity
			}
			receipt = state.Accepted.Receipt
			if digest == state.Accepted.InputDigest {
				receipt.Status = "replayed"
				return nil
			}
			if now.Unix() >= grant.Expires {
				return ErrActivityAuthorization
			}
			reason = enterprise.ActivityDifferentContent
		} else {
			if now.Unix() >= grant.Expires || e.Observed.Before(time.Unix(grant.Issued, 0)) || e.Observed.After(now.Add(5*time.Minute)) {
				return ErrActivityAuthorization
			}
			if err := validate(grant.Issuer, now); err != nil {
				return err
			}
			var legacy bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events WHERE id=?) OR EXISTS(SELECT 1 FROM ssh_lifecycle WHERE id=?) OR
 EXISTS(SELECT 1 FROM audit WHERE action='enterprise_activity_quarantined' AND json_extract(detail,'$.event_id')=? AND json_extract(detail,'$.reason')='legacy_identity_conflict')`, id, id, id).Scan(&legacy); err != nil {
				return err
			}
			if legacy || len(state.Conflicts) > 0 {
				reason = enterprise.ActivityLegacyIdentity
			}
		}
		if reason != "" {
			receipt.Status, receipt.RejectedDigest = "quarantined", next.ContentDigest
			for _, previous := range state.Conflicts {
				if !previous.Valid(grant, state.Accepted) {
					return ErrRegionalActivity
				}
				if previous.InputDigest == digest {
					receipt.RejectedDigest = previous.RejectedDigest
					return nil
				}
			}
			if len(state.Conflicts) >= enterprise.MaxActivityConflicts {
				return enterprise.ErrEventLimit
			}
			q := enterprise.ActivityConflict{Binding: b.Key(), Lineage: scope.Lineage, EventID: id, InputDigest: digest, RejectedDigest: receipt.RejectedDigest, Reason: reason}
			if !q.Valid(grant, state.Accepted) {
				return ErrRegionalActivity
			}
			intent, err = s.reserveRegionalActivity(ctx, tx, f, grant.Operation, id, enterprise.ActivityChange{Conflict: &q})
			return err
		}
		receipt = next
		record := enterprise.ActivityRecord{Operation: grant.Operation, Binding: b.Key(), EventID: id, InputDigest: digest, Receipt: receipt}
		if !record.Valid(grant) {
			return ErrRegionalActivity
		}
		intent, err = s.reserveRegionalActivity(ctx, tx, f, grant.Operation, id, enterprise.ActivityChange{Accepted: &record})
		return err
	})
	if err != nil {
		return enterprise.EventReceipt{}, nil, err
	}
	return receipt, intent, nil
}

// RegionalActivityOwner checks the signed shared event-ID fence in the local
// snapshot. The caller reads an event only from the confirmed region.
func (s *Store) RegionalActivityOwner(ctx context.Context, b enterprise.Binding, id string) (bool, enterprise.ActivityCheckpoint, error) {
	if !enterprise.ActivityEventID(id) {
		return false, enterprise.ActivityCheckpoint{}, nil
	}
	var owned bool
	var checkpoint enterprise.ActivityCheckpoint
	err := s.Read(ctx, func(tx *sql.Tx) error {
		if err := requireEnterpriseHome(ctx, tx, b, false); err != nil {
			return err
		}
		scope, err := enterpriseEventScopeTx(ctx, tx, b)
		if err != nil {
			return err
		}
		f, err := s.regionalActivityFence(ctx, tx)
		if err != nil || f == nil || f.Confirmed.Scope != scope {
			return ErrRegionalActivity
		}
		checkpoint = f.Confirmed
		owned, err = s.hasEnterpriseActivityTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if owned && f.Pending != nil && f.Pending.Kind == "accepted" && f.Pending.EventID == id {
			return ErrRegionalActivity
		}
		return nil
	})
	return owned, checkpoint, err
}
