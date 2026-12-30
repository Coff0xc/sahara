package store

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"time"
)

var ErrAuditFilter = errors.New("invalid audit query")
var auditActorName = regexp.MustCompile("^(legacy:(admin|approver)|(operator|service):[a-z][a-z0-9-]{0,31})$")
var auditActionName = regexp.MustCompile("^[a-z][a-z0-9_]{0,79}$")

type AuditQuery struct {
	Review              *AuditReview
	Before              int64
	Limit               int
	Actor, Action, Node string
	From, Until         int64
	ReconcileModelCalls bool
}

func (q AuditQuery) Valid() bool {
	return q.Limit >= 1 && q.Limit <= 100 && q.Before >= 0 && q.From >= 0 && q.Until >= 0 && q.From < 253402300800 && q.Until < 253402300800 &&
		(q.Until == 0 || q.From < q.Until) && (q.Review == nil || !q.ReconcileModelCalls && q.Review.valid()) &&
		(q.Actor == "" || auditActorName.MatchString(q.Actor)) && (q.Action == "" || auditActionName.MatchString(q.Action)) && (q.Node == "" || searchNode.MatchString(q.Node))
}

type AuditPage struct {
	Snapshot    string                   `json:"snapshot,omitempty"`
	Valid       bool                     `json:"valid"`
	Items       []map[string]any         `json:"items"`
	HeadID      int64                    `json:"head_id"`
	HeadHash    string                   `json:"head_hash"`
	NextBefore  int64                    `json:"next_before,omitempty"`
	ModelCalls  *ModelCallReconciliation `json:"model_calls,omitempty"`
	ModelBudget *ModelBudgetSnapshot     `json:"model_budget,omitempty"`
}

type ModelBudgetSnapshot struct {
	Day                    string                     `json:"day"`
	CallsToday             int64                      `json:"calls_today"`
	ReviewCallsToday       int64                      `json:"review_calls_today"`
	ReviewBudgetConsistent bool                       `json:"review_budget_consistent"`
	ReviewRuleBudgets      []ReviewRuleBudgetSnapshot `json:"review_rule_budgets"`
}

type ReviewRuleBudgetSnapshot struct {
	Slot               int   `json:"slot"`
	CallsToday         int64 `json:"calls_today"`
	LinkedReservations int64 `json:"linked_reservations_today"`
	Consistent         bool  `json:"consistent"`
}

func reviewRuleBudgetSnapshot(ctx context.Context, tx *sql.Tx, budget *ModelBudgetSnapshot, calls *ModelCallReconciliation) error {
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='review_budget')`).Scan(&exists); err != nil {
		return err
	}
	var current [8]int64
	if exists {
		rows, err := tx.QueryContext(ctx, `SELECT slot,calls FROM review_budget WHERE day=?`, budget.Day)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var slot int
			var count int64
			if err := rows.Scan(&slot, &count); err != nil {
				return err
			}
			if slot < 1 || slot > len(current) {
				budget.ReviewBudgetConsistent = false
				continue
			}
			current[slot-1] = count
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	budget.ReviewRuleBudgets = []ReviewRuleBudgetSnapshot{}
	for index, count := range current {
		linked := calls.reviewRuleReservationsToday[index]
		if count == 0 && linked == 0 {
			continue
		}
		consistent := count >= linked
		budget.ReviewRuleBudgets = append(budget.ReviewRuleBudgets, ReviewRuleBudgetSnapshot{Slot: index + 1, CallsToday: count, LinkedReservations: linked, Consistent: consistent})
		budget.ReviewBudgetConsistent = budget.ReviewBudgetConsistent && consistent
	}
	return nil
}

// AuditPage verifies the complete chain and reads the requested rows from
// one snapshot. New writes cannot be presented as part of a verified page.
func (s *Store) AuditPage(ctx context.Context, q AuditQuery) (AuditPage, error) {
	page := AuditPage{Items: []map[string]any{}}
	if !q.Valid() {
		return page, ErrAuditFilter
	}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		valid, err := s.verifyAudit(ctx, tx)
		if err != nil {
			return err
		}
		page.Valid = valid
		if !valid && q.Review != nil {
			// A failed chain cannot substantiate any filtered result.
			return nil
		}
		if q.ReconcileModelCalls {
			page.ModelBudget = &ModelBudgetSnapshot{Day: time.Now().UTC().Format(time.DateOnly)}
			if err := tx.QueryRowContext(ctx, "SELECT COALESCE(SUM(calls),0) FROM budget WHERE day=?", page.ModelBudget.Day).Scan(&page.ModelBudget.CallsToday); err != nil {
				return err
			}
			// review_usage is an optional lazy management table in existing stores.
			var reviewUsageExists bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='review_usage')`).Scan(&reviewUsageExists); err != nil {
				return err
			}
			if reviewUsageExists {
				if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT calls FROM review_usage WHERE id=1 AND day=?),0)`, page.ModelBudget.Day).Scan(&page.ModelBudget.ReviewCallsToday); err != nil {
					return err
				}
			}
			if valid {
				page.ModelCalls, err = reconcileModelCalls(ctx, tx, page.ModelBudget.Day)
				if err != nil {
					return err
				}
				page.ModelBudget.ReviewBudgetConsistent = page.ModelCalls.Valid && page.ModelBudget.ReviewCallsToday >= page.ModelCalls.ReviewReservationsToday
				if err := reviewRuleBudgetSnapshot(ctx, tx, page.ModelBudget, page.ModelCalls); err != nil {
					return err
				}
			}
		}
		err = tx.QueryRowContext(ctx, "SELECT id, hash FROM audit ORDER BY id DESC LIMIT 1").Scan(&page.HeadID, &page.HeadHash)
		if errors.Is(err, sql.ErrNoRows) {
			if q.Review != nil && q.Review.Snapshot != "" {
				return ErrAuditSnapshot
			}
			return nil
		}
		if err != nil {
			return err
		}
		ceiling := page.HeadID
		if q.Review != nil {
			ceiling, err = page.anchor(ctx, tx, q.Review.Snapshot)
			if err != nil {
				return err
			}
		}
		return page.list(ctx, tx, q, ceiling)
	})
	return page, err
}

func (page *AuditPage) list(ctx context.Context, tx *sql.Tx, q AuditQuery, ceiling int64) error {
	query := "SELECT id,created,action,detail,previous,hash"
	if q.Review != nil {
		query += "," + reviewResultSQL + "," + reviewCallSQL + "," + reviewSceneSQL
	}
	query += " FROM audit WHERE id<=?"
	args := []any{ceiling}
	if q.Review != nil {
		query, args = q.Review.where(query, args)
	}
	if q.Before != 0 {
		query += " AND id<?"
		args = append(args, q.Before)
	}
	if q.Actor != "" {
		query += ` AND CASE WHEN json_valid(detail) THEN json_extract(detail,'$.actor') END=?`
		args = append(args, q.Actor)
	}
	if q.Node != "" {
		query += ` AND CASE WHEN json_valid(detail) THEN json_extract(detail,'$.node_id') END=?`
		args = append(args, q.Node)
	}
	if q.Action != "" {
		query += " AND action=?"
		args = append(args, q.Action)
	}
	if q.From != 0 {
		query += " AND created>=?"
		args = append(args, q.From)
	}
	if q.Until != 0 {
		query += " AND created<?"
		args = append(args, q.Until)
	}
	rows, err := tx.QueryContext(ctx, query+" ORDER BY id DESC LIMIT ?", append(args, q.Limit+1)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var last int64
	for rows.Next() {
		if len(page.Items) >= q.Limit {
			page.NextBefore = last
			break
		}
		var created float64
		var action, detail, previous, hash string
		fields := []any{&last, &created, &action, &detail, &previous, &hash}
		var result string
		var call sql.NullString
		var scene sql.NullInt64
		if q.Review != nil {
			fields = append(fields, &result, &call, &scene)
		}
		if err := rows.Scan(fields...); err != nil {
			return err
		}
		if q.Review != nil {
			page.Items = append(page.Items, reviewItem(last, created, action, detail, previous, hash, result, call, scene))
		} else {
			page.Items = append(page.Items, map[string]any{"id": last, "created": created, "action": action, "detail": detail, "previous": previous, "hash": hash})
		}
	}
	return rows.Err()
}

type auditSource interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}
