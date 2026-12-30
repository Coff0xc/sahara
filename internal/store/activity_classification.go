package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
)

// ClassifyLocalActivities reads only explicitly identified accepted internal
// status receipts in the confirmed site's signed audit snapshot. An activated
// regional authority owns those receipts; local history cannot prove current
// regional coverage. No operational source is consulted in that case.
func (s *Store) ClassifyLocalActivities(ctx context.Context, binding enterprise.Binding, query enterprise.ActivityClassificationQuery, now time.Time) (enterprise.ActivityClassificationReport, error) {
	var report enterprise.ActivityClassificationReport
	actor, _ := ctx.Value(actorKey{}).(auditActor)
	if actor.ID == "" || actor.Role != operator.Analyst || actor.Reference == "" {
		return report, enterprise.ErrScope
	}
	if !query.Valid(now) {
		return report, enterprise.ErrClassification
	}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		if err := requireEnterpriseHome(ctx, tx, binding, false); err != nil {
			return err
		}
		if err := s.verifyActivityAudit(ctx, tx); err != nil {
			return err
		}
		scope, err := enterpriseEventScopeTx(ctx, tx, binding)
		if err != nil {
			return err
		}
		enabled, err := regionalActivityLayout(ctx, tx)
		if err != nil {
			return err
		}
		if enabled {
			report, err = enterprise.ClassifyAcceptedActivities(scope, query, nil, now)
			return err
		}
		samples := make([]enterprise.ClassificationSample, 0, len(query.EventIDs))
		for _, id := range query.EventIDs {
			record, found, err := readActivityRecord(ctx, tx, scope, id)
			if err != nil {
				return err
			}
			if !found {
				continue
			}
			grant, found, err := readActivityAuthorization(ctx, tx, record.Operation)
			if err != nil {
				return err
			}
			if !found || grant.Scope != scope {
				return errors.New("accepted activity authorization is unavailable")
			}
			var legacy bool
			if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events WHERE id=?) OR EXISTS(SELECT 1 FROM ssh_lifecycle WHERE id=?)`, id, id).Scan(&legacy); err != nil {
				return err
			}
			if legacy {
				return errors.New("accepted activity identity is ambiguous")
			}
			sample, err := enterprise.AcceptedActivityClassificationSample(grant, record)
			if err != nil {
				return errors.New("accepted activity receipt cannot be verified")
			}
			if sample.Activity.Observed.Before(query.From) || !sample.Activity.Observed.Before(query.Until) || sample.Activity.Received.After(now) {
				continue
			}
			samples = append(samples, sample)
		}
		report, err = enterprise.ClassifyAcceptedActivities(scope, query, samples, now)
		return err
	})
	if err != nil {
		return enterprise.ActivityClassificationReport{}, err
	}
	return report, nil
}
