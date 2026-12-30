package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/google/uuid"
)

const (
	ModelPromptTokenLimit     = 8192
	ModelCompletionTokenLimit = 256
)

type modelCallReservation struct {
	ID, Model string
}

type reviewModelReservation struct {
	ID, Model, Function string
}

type swarmPlanRequestKey struct{}

type sceneRequestKey struct{}

// WithSceneRequest binds retries to a site-local authenticated principal.
func WithSceneRequest(ctx context.Context, owner, id string) context.Context {
	key := uuid.NewSHA1(uuid.NameSpaceOID, []byte("scene_generate\x00"+owner+"\x00"+id))
	return context.WithValue(ctx, sceneRequestKey{}, key.String())
}

var ErrSwarmPlanDuplicate = errors.New("swarm planning request already reserved")

// The management store scopes reservations to this site. Bind retries to
// the authenticated owner without retaining their ID in provider evidence.
func WithSwarmPlanRequest(ctx context.Context, owner, id string) context.Context {
	key := uuid.NewSHA1(uuid.NameSpaceOID, []byte("swarm_plan\x00"+owner+"\x00"+id))
	return context.WithValue(ctx, swarmPlanRequestKey{}, key.String())
}

var modelAlias = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,95}$`)
var reviewExchangeDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)
var reviewExchangePrice = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})(\.[0-9]{1,12})? [A-Z]{3}$`)

type reviewProviderEvidence struct {
	Version        *int            `json:"provider_evidence_version"`
	Reason         string          `json:"reason"`
	InputSHA256    string          `json:"input_sha256"`
	OutputSHA256   string          `json:"output_sha256"`
	ProviderStatus int             `json:"provider_status"`
	ElapsedMS      *int64          `json:"elapsed_ms"`
	UsageState     string          `json:"usage_state"`
	Usage          json.RawMessage `json:"usage"`
	Price          json.RawMessage `json:"price"`
	PriceSource    string          `json:"price_source"`
}

func (e reviewProviderEvidence) validSuccess() bool {
	if e.Reason != "accepted" || e.ProviderStatus != 200 || e.ElapsedMS == nil || *e.ElapsedMS < 0 ||
		!reviewExchangeDigest.MatchString(e.InputSHA256) || !reviewExchangeDigest.MatchString(e.OutputSHA256) ||
		e.InputSHA256 == strings.Repeat("0", 64) || e.OutputSHA256 == strings.Repeat("0", 64) ||
		!validReviewUsage(e.UsageState, e.Usage) {
		return false
	}
	var price *string
	if json.Unmarshal(e.Price, &price) != nil {
		return false
	}
	if price == nil {
		return e.PriceSource == ""
	}
	return e.PriceSource == "provider_usage" && reviewExchangePrice.MatchString(*price)
}

func decodeReviewProviderEvidence(raw []byte) (reviewProviderEvidence, error) {
	var provider reviewProviderEvidence
	var fields map[string]json.RawMessage
	if err := canonical.ValidateUniqueJSONKeys(raw); err != nil {
		return provider, err
	}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return provider, err
	}
	if version, present := fields["provider_evidence_version"]; present && bytes.Equal(bytes.TrimSpace(version), []byte("null")) {
		return provider, errors.New("missing review provider evidence version")
	}
	for key := range fields {
		lower := strings.ToLower(key)
		switch lower {
		case "provider_evidence_version", "reason", "input_sha256", "output_sha256", "provider_status", "elapsed_ms", "usage_state", "usage", "price", "price_source",
			"call_id", "function", "model", "version", "budget_reserved", "result", "review_slot", "daily_call_budget", "rule_call_budget", "manual_review_request_id":
			if key != lower {
				return provider, errors.New("noncanonical review provider evidence field")
			}
		}
	}
	err := json.Unmarshal(raw, &provider)
	return provider, err
}

func validReviewUsage(state string, raw json.RawMessage) bool {
	if state == "missing" {
		return len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
	}
	if state != "partial" && state != "complete" || canonical.ValidateUniqueJSONKeys(raw) != nil {
		return false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return false
	}
	for key := range fields {
		if key != "prompt_tokens" && key != "completion_tokens" && key != "total_tokens" {
			return false
		}
	}
	var usage struct {
		Prompt     *int64 `json:"prompt_tokens"`
		Completion *int64 `json:"completion_tokens"`
		Total      *int64 `json:"total_tokens"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&usage); err != nil || usage.Prompt == nil && usage.Completion == nil && usage.Total == nil {
		return false
	}
	if (state == "complete") != (usage.Prompt != nil && usage.Completion != nil) {
		return false
	}
	counts := [3]*int64{usage.Prompt, usage.Completion, usage.Total}
	limits := [3]int64{ModelPromptTokenLimit, ModelCompletionTokenLimit, ModelPromptTokenLimit + ModelCompletionTokenLimit}
	for i, count := range counts {
		if count != nil && (*count < 0 || *count > limits[i]) {
			return false
		}
	}
	if usage.Total == nil {
		return true
	}
	return (usage.Prompt == nil || *usage.Prompt <= *usage.Total) &&
		(usage.Completion == nil || *usage.Completion <= *usage.Total) &&
		(usage.Prompt == nil || usage.Completion == nil || *usage.Prompt+*usage.Completion == *usage.Total)
}

func reviewModelFunction(function string) bool {
	switch function {
	case "review_rank", "indicator_screen", "pattern_screen", "publisher_screen", "assistant_plan", "assistant_synthesize", "swarm_plan", "scene_generate":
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
	if _, supplied := detail["manual_review_request_id"]; supplied {
		return errors.New("manual review model outcome requires authenticated request context")
	}
	if !validModelCallID(id) || !modelAlias.MatchString(model) || !reviewModelFunction(function) || detail["version"] != 1 || !hasReservation ||
		!hasSlot || !hasCap || !hasLimit || !(reviewModelBudget{slot, cap, limit}).valid() ||
		reserved && result != "success" && result != "failure" || !reserved && result != "skipped" && result != "failure" {
		return errors.New("invalid review model outcome")
	}
	raw, err := canonical.Marshal(detail)
	provider, decodeErr := decodeReviewProviderEvidence(raw)
	if err != nil || decodeErr != nil || provider.Version != nil && *provider.Version != 1 {
		return errors.New("invalid review provider evidence")
	}
	if result == "success" && !provider.validSuccess() {
		return errors.New("successful review model outcome requires provider exchange evidence")
	}
	detail = maps.Clone(detail)
	detail["provider_evidence_version"] = 1
	manualRequestID := ""
	execution, manual := ctx.Value(manualReviewExecutionKey{}).(manualReviewExecution)
	var owner string
	if manual {
		if slot != 0 || function != "review_rank" {
			return ErrManualReviewRequestConflict
		}
		owner, err = s.manualReviewRequestOwner(ctx, execution.Request)
		if err != nil {
			return err
		}
		manualRequestID = execution.Request.ID
		detail["manual_review_request_id"] = manualRequestID
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		if manual {
			if _, found, err := readManualReviewRequest(ctx, tx, execution.Request, owner); err != nil || !found {
				if err != nil {
					return err
				}
				return ErrManualReviewRequestConflict
			}
		}
		var reservations, records int
		if err := tx.QueryRowContext(ctx, `SELECT
COALESCE(SUM(action='model_call_reserved' AND json_extract(detail,'$.model')=? AND json_extract(detail,'$.function')=? AND json_extract(detail,'$.version')=1
 AND json_extract(detail,'$.review_slot')=? AND json_extract(detail,'$.rule_call_budget')=? AND json_extract(detail,'$.daily_call_budget')=? AND COALESCE(json_extract(detail,'$.manual_review_request_id'),'')=?),0),
 COUNT(*) FROM audit WHERE action IN ('model_call_reserved','model_call') AND CASE WHEN json_valid(detail) THEN json_extract(detail,'$.call_id') END=?`, model, function, slot, cap, limit, manualRequestID, id).Scan(&reservations, &records); err != nil {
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
	ReviewSuccessWithExchange   int64 `json:"review_success_with_exchange_receipt"`
	ReviewSuccessUnproven       int64 `json:"review_success_unproven_exchange"`
	reviewRuleReservationsToday [8]int64
}

type modelCallCounts struct {
	reservations, outcomes, unreserved   int
	reservationID, outcomeID             int64
	reservationModel, outcomeModel       string
	reservationFunction, outcomeFunction string
	reservationBudget, outcomeBudget     reviewModelBudget
	reviewSuccess, exchangeRecorded      bool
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
		var reviewSuccess, exchangeRecorded bool
		if action == "model_call" && reviewModelFunction(record.Function) {
			provider, err := decodeReviewProviderEvidence([]byte(detail))
			if err != nil || provider.Version != nil && *provider.Version != 1 {
				result.InvalidRecords++
				continue
			}
			reviewSuccess = record.Result == "success"
			exchangeRecorded = reviewSuccess && provider.validSuccess()
			if reviewSuccess && provider.Version != nil && !exchangeRecorded {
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
			counts.reviewSuccess, counts.exchangeRecorded = reviewSuccess, exchangeRecorded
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
			if counts.reviewSuccess {
				if counts.exchangeRecorded {
					result.ReviewSuccessWithExchange++
				} else {
					result.ReviewSuccessUnproven++
				}
			}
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
