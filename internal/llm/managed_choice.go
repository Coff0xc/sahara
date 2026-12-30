package llm

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

type ReviewModelLedger interface {
	ReserveReviewModelCallBudget(context.Context, int, int, int, string, string, string) (bool, error)
	RecordReviewModelCall(context.Context, map[string]any) error
}

// ManagedReviewBudget binds a control-center model invocation to its
// persistent review budget and shared local capacity. Standalone advice tools
// continue to require an explicitly supplied loopback model configuration.
type ManagedReviewBudget struct {
	Ledger               ReviewModelLedger
	Gate                 *atomic.Bool
	Service              *ReviewService
	Slot, RuleCap, Limit int
}

type structuredExchange struct {
	inputSHA, outputSHA, price string
	status                     int
}

type choiceReceipt struct {
	usage    usageObservation
	reason   string
	reserved bool
	callID   string
	price    string
}

// validate is the final typed contract checker, not merely an HTTP success.
// A managed result cannot be returned as a successful model contribution
// until its linked outcome is durably recorded.
func managedChoice(ctx context.Context, endpoint string, cfg AdviceConfig, function, instruction string, facts []byte, validate func([]byte) bool) (receipt choiceReceipt) {
	receipt.usage.state = "not_requested"
	if cfg.Managed == nil {
		data, usage, reason := structuredChoice(ctx, endpoint, cfg, instruction, facts)
		receipt.usage, receipt.reason = usage, reason
		if reason == "" && !validate(data) {
			receipt.reason = "invalid_response"
		}
		return receipt
	}
	b := cfg.Managed
	if b.Ledger == nil || b.Gate == nil || b.Limit < 1 {
		receipt.reason = "invalid_config"
		return receipt
	}
	id, err := uuid.NewRandom()
	if err != nil {
		receipt.reason = "budget_unavailable"
		return receipt
	}
	receipt.callID = id.String()
	started := time.Now()
	result := "failure"
	var exchange structuredExchange
	var generation uint64
	var admitted bool
	acquired := false
	defer func() {
		if acquired {
			defer b.Gate.Store(false)
		}
		reason := receipt.reason
		if result == "success" {
			reason = "accepted"
		}
		detail := map[string]any{
			"call_id": receipt.callID, "function": function, "model": cfg.Model, "version": 1,
			"budget_reserved": receipt.reserved, "daily_call_budget": b.Limit, "rule_call_budget": b.RuleCap,
			"review_slot": b.Slot, "result": result, "reason": reason,
			"elapsed_ms": time.Since(started).Milliseconds(), "usage_state": receipt.usage.state, "price": nil,
		}
		if receipt.usage.tokens != nil {
			detail["usage"] = receipt.usage.tokens
		}
		if exchange.inputSHA != "" {
			detail["input_sha256"] = exchange.inputSHA
		}
		if exchange.outputSHA != "" {
			detail["output_sha256"] = exchange.outputSHA
		}
		if exchange.status != 0 {
			detail["provider_status"] = exchange.status
		}
		if exchange.price != "" {
			receipt.price = exchange.price
			detail["price"], detail["price_source"] = exchange.price, "provider_usage"
		}
		settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if err := b.Ledger.RecordReviewModelCall(settle, detail); err != nil {
			receipt.reason = "audit_failed"
			reason = receipt.reason
		}
		if admitted {
			if exchange.status != 0 && exchange.status != 200 && reason != "timeout" && reason != "audit_failed" {
				reason = "provider_rejected"
			}
			b.Service.finish(generation, exchange.inputSHA != "", reason)
		}
	}()
	if ctx.Err() != nil {
		result, receipt.reason = "skipped", callFailureReason(ctx.Err(), "canceled")
		return receipt
	}
	if !b.Gate.CompareAndSwap(false, true) {
		result, receipt.reason = "skipped", "busy"
		return receipt
	}
	acquired = true
	if b.Service != nil {
		generation, admitted = b.Service.begin()
		if !admitted {
			result, receipt.reason = "skipped", "circuit_open"
			return receipt
		}
	}
	allowed, err := b.Ledger.ReserveReviewModelCallBudget(ctx, b.Slot, b.RuleCap, b.Limit, receipt.callID, cfg.Model, function)
	if errors.Is(err, store.ErrSwarmPlanDuplicate) {
		result, receipt.reason = "skipped", "duplicate_request"
		return receipt
	}
	if err != nil {
		receipt.reason = callFailureReason(err, "budget_unavailable")
		return receipt
	}
	if !allowed {
		result, receipt.reason = "skipped", "daily_limit"
		return receipt
	}
	receipt.reserved = true
	if ctx.Err() != nil {
		receipt.reason = callFailureReason(ctx.Err(), "canceled")
		return receipt
	}
	data, usage, reason := structuredChoiceRequest(ctx, endpoint, cfg, instruction, facts, &exchange)
	// Preserve existing automated review settlement codes. Interactive
	// callers can distinguish upstream refusal from a local quota.
	if exchange.status != 0 && exchange.status != 200 && reason != "timeout" &&
		(function == "assistant_plan" || function == "assistant_synthesize" || function == "swarm_plan" || function == "scene_generate") {
		reason = "provider_rejected"
	}
	receipt.usage, receipt.reason = usage, reason
	if reason == "" {
		if validate(data) {
			result = "success"
		} else {
			receipt.reason = "invalid_response"
		}
	}
	return receipt
}
