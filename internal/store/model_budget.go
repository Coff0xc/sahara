package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"github.com/google/uuid"
)

type modelCallReservation struct {
	ID, Model string
}

type reviewModelReservation struct {
	ID, Model, Function string
}

var modelAlias = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,95}$`)

func reviewModelFunction(function string) bool {
	switch function {
	case "review_rank", "indicator_screen", "pattern_screen", "publisher_screen":
		return true
	default:
		return false
	}
}

type reviewModelBudget struct{ slot, cap, limit int }

func (b reviewModelBudget) valid() bool {
	return b.slot >= 0 && b.slot <= 8 && b.cap >= 0 && b.cap <= b.limit && b.limit >= 1 && (b.slot != 0 || b.cap == 0)
}

// ReserveReviewModelCallBudget keeps the existing review-wide and per-rule
// limits, and commits their increment with the linked model receipt.
func (s *Store) ReserveReviewModelCallBudget(ctx context.Context, slot, dailyCap, reviewLimit int, callID, model, function string) (bool, error) {
	if !validModelCallID(callID) || !modelAlias.MatchString(model) || !reviewModelFunction(function) ||
		!(reviewModelBudget{slot, dailyCap, reviewLimit}).valid() {
		return false, errors.New("invalid review model reservation")
	}
	return s.reserveReview(ctx, slot, dailyCap, reviewLimit, &reviewModelReservation{ID: callID, Model: model, Function: function})
}

// RecordReviewModelCall closes exactly one reservation, or records an
// admission refusal with no reservation. No caller can silently replace or
// double-close an earlier outcome. A failed write leaves the reservation open.
func (s *Store) RecordReviewModelCall(ctx context.Context, detail map[string]any) error {
	id, _ := detail["call_id"].(string)
	model, _ := detail["model"].(string)
	function, _ := detail["function"].(string)
	reserved, hasReservation := detail["budget_reserved"].(bool)
	result, _ := detail["result"].(string)
	slot, hasSlot := detail["review_slot"].(int)
	cap, hasCap := detail["rule_call_budget"].(int)
	limit, hasLimit := detail["daily_call_budget"].(int)
	if !validModelCallID(id) || !modelAlias.MatchString(model) || !reviewModelFunction(function) || detail["version"] != 1 || !hasReservation ||
		!hasSlot || !hasCap || !hasLimit || !(reviewModelBudget{slot, cap, limit}).valid() ||
		reserved && result != "success" && result != "failure" || !reserved && result != "skipped" && result != "failure" {
		return errors.New("invalid review model outcome")
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		var reservations, records int
		if err := tx.QueryRowContext(ctx, `SELECT
COALESCE(SUM(action='model_call_reserved' AND json_extract(detail,'$.model')=? AND json_extract(detail,'$.function')=? AND json_extract(detail,'$.version')=1
 AND json_extract(detail,'$.review_slot')=? AND json_extract(detail,'$.rule_call_budget')=? AND json_extract(detail,'$.daily_call_budget')=?),0),
COUNT(*) FROM audit WHERE action IN ('model_call_reserved','model_call') AND CASE WHEN json_valid(detail) THEN json_extract(detail,'$.call_id') END=?`, model, function, slot, cap, limit, id).Scan(&reservations, &records); err != nil {
			return err
		}
		if reserved && (reservations != 1 || records != 1) || !reserved && records != 0 {
			return errors.New("conflicting review model outcome")
		}
		return s.Audit(ctx, tx, "model_call", detail)
	})
}

func validModelCallID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed != uuid.Nil && parsed.String() == id
}

// ReserveModelCallBudget commits the call budget and its authenticated
// reservation together, before a provider request can occur. No raw session
// identifier is retained in the reservation audit record.
func (s *Store) ReserveModelCallBudget(ctx context.Context, sessionID string, daily, perSession int, callID, model string) (bool, error) {
	if !validModelCallID(callID) {
		return false, errors.New("invalid model call reservation identity")
	}
	return s.reserveBudget(ctx, sessionID, daily, perSession, &modelCallReservation{ID: callID, Model: model})
}

type ModelCallReconciliation struct {
	Valid                       bool  `json:"valid"`
	ReservedCalls               int64 `json:"reserved_calls"`
	ClosedCalls                 int64 `json:"closed_calls"`
	AwaitingOutcome             int64 `json:"awaiting_outcome"`
	ConflictingIDs              int64 `json:"conflicting_ids"`
	InvalidRecords              int64 `json:"invalid_records"`
	LegacyOutcomes              int64 `json:"legacy_outcomes"`
	UnreservedOutcomes          int64 `json:"unreserved_outcomes"`
	ReviewReservationsToday     int64 `json:"review_reservations_today"`
	reviewRuleReservationsToday [8]int64
}

type modelCallCounts struct {
	reservations, outcomes, unreserved   int
	reservationID, outcomeID             int64
	reservationModel, outcomeModel       string
	reservationFunction, outcomeFunction string
	reservationBudget, outcomeBudget     reviewModelBudget
}

// Reconcile only the linked audit records. Legacy outcomes remain separately
// counted, since they have no durable reservation identity to correlate.
func reconcileModelCalls(ctx context.Context, tx *sql.Tx, day string) (*ModelCallReconciliation, error) {
	result := &ModelCallReconciliation{}
	rows, err := tx.QueryContext(ctx, `SELECT id,action,detail FROM audit WHERE action IN ('model_call_reserved','model_call') ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byCall := make(map[string]*modelCallCounts)
	for rows.Next() {
		var id int64
		var action, detail string
		if err := rows.Scan(&id, &action, &detail); err != nil {
			return nil, err
		}
		var record struct {
			CallID         string `json:"call_id"`
			BudgetReserved *bool  `json:"budget_reserved"`
			Function       string `json:"function"`
			Version        int    `json:"version"`
			Model          string `json:"model"`
			Result         string `json:"result"`
			BudgetDay      string `json:"budget_day"`
			ReviewSlot     *int   `json:"review_slot"`
			DailyBudget    *int   `json:"daily_call_budget"`
			RuleBudget     *int   `json:"rule_call_budget"`
		}
		if json.Unmarshal([]byte(detail), &record) != nil {
			result.InvalidRecords++
			continue
		}
		if action == "model_call" && record.CallID == "" {
			result.LegacyOutcomes++
			continue
		}
		if !validModelCallID(record.CallID) || record.Function != "narrative" && !reviewModelFunction(record.Function) || record.Version != 1 {
			result.InvalidRecords++
			continue
		}
		var reviewBudget reviewModelBudget
		if reviewModelFunction(record.Function) {
			if !modelAlias.MatchString(record.Model) {
				result.InvalidRecords++
				continue
			}
			if record.ReviewSlot == nil || record.DailyBudget == nil || record.RuleBudget == nil {
				result.InvalidRecords++
				continue
			}
			reviewBudget = reviewModelBudget{*record.ReviewSlot, *record.RuleBudget, *record.DailyBudget}
			if !reviewBudget.valid() {
				result.InvalidRecords++
				continue
			}
			if action == "model_call_reserved" {
				_, err := time.Parse(time.DateOnly, record.BudgetDay)
				if err != nil {
					result.InvalidRecords++
					continue
				}
			}
		}
		if action == "model_call" {
			if record.BudgetReserved == nil || record.Result != "success" && record.Result != "failure" && record.Result != "skipped" ||
				*record.BudgetReserved && record.Result == "skipped" || !*record.BudgetReserved && record.Result == "success" {
				result.InvalidRecords++
				continue
			}
		}
		counts := byCall[record.CallID]
		if counts == nil {
			counts = &modelCallCounts{}
			byCall[record.CallID] = counts
		}
		if action == "model_call_reserved" {
			result.ReservedCalls++
			if reviewModelFunction(record.Function) && record.BudgetDay == day {
				result.ReviewReservationsToday++
				if reviewBudget.cap > 0 {
					result.reviewRuleReservationsToday[reviewBudget.slot-1]++
				}
			}
			counts.reservations++
			counts.reservationID = id
			counts.reservationModel = record.Model
			counts.reservationFunction = record.Function
			counts.reservationBudget = reviewBudget
		} else if *record.BudgetReserved {
			counts.outcomes++
			counts.outcomeID = id
			counts.outcomeModel = record.Model
			counts.outcomeFunction = record.Function
			counts.outcomeBudget = reviewBudget
		} else {
			counts.unreserved++
			result.UnreservedOutcomes++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, counts := range byCall {
		switch {
		case counts.reservations == 1 && counts.outcomes == 1 && counts.unreserved == 0 && counts.outcomeID > counts.reservationID && counts.reservationModel == counts.outcomeModel && counts.reservationFunction == counts.outcomeFunction && counts.reservationBudget == counts.outcomeBudget:
			result.ClosedCalls++
		case counts.reservations == 1 && counts.outcomes == 0 && counts.unreserved == 0:
			result.AwaitingOutcome++
		case counts.reservations == 0 && counts.outcomes == 0 && counts.unreserved == 1:
			// A skipped or failed admission did not consume a reservation.
		default:
			result.ConflictingIDs++
		}
	}
	result.Valid = result.ConflictingIDs == 0 && result.InvalidRecords == 0
	return result, nil
}
