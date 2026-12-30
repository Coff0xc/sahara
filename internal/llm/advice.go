package llm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/config"
)

const (
	AdviceVersion  = 1
	MaxAdviceInput = 24 << 10
	advicePolicy   = "reviewed-candidates-v1"
)

var adviceID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,95}$`)
var advicePurpose = map[string][]string{
	"scenario":      {"retain_verified", "review_calendar", "review_handoff", "review_localization"},
	"consistency":   {"compare_revision", "compare_clock", "verify_permission", "check_event_gap"},
	"interaction":   {"current_view", "prior_view", "read_only_preview", "stop"},
	"investigation": {"trace_origin", "verify_denial", "compare_revision", "check_event_gap", "review_alternative"},
	"regression":    {"missing_evidence", "stale_revision", "denied_write", "duplicate_delivery", "benign_activity"},
	"review":        {"check_event_gap", "review_before", "review_after", "review_automation", "review_anomaly", "trace_origin", "review_alternative"},
}
var adviceFactKinds = []string{"calendar", "display", "handoff", "permission", "revision", "observation", "review"}
var adviceFactStates = []string{"observed", "missing", "contradicted", "reviewed"}

// AdviceInput contains operator-approved choices and local references to
// synthetic or redacted records. Local identifiers never reach the provider.
type AdviceInput struct {
	Version    int               `json:"version"`
	Purpose    string            `json:"purpose"`
	Facts      []AdviceFact      `json:"facts"`
	Candidates []AdviceCandidate `json:"candidates"`
}

type AdviceFact struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	State string `json:"state"`
}

type AdviceCandidate struct {
	ID    string   `json:"id"`
	Kind  string   `json:"kind"`
	Facts []string `json:"facts"`
}

type AdviceConfig struct {
	Endpoint        string `json:"-"`
	Model           string // Public audit alias, never a gateway credential.
	Timeout         time.Duration
	Managed         *ManagedReviewBudget `json:"-"`
	RequireAnalysis bool
	modelID         string
	key             string
	invalid         bool
}

// ReviewConfigured validates settings only. A successful, typed response
// from the budgeted request itself establishes the requested capability.
func ReviewConfigured(c config.Config) bool {
	return c.ValidateReview() == nil
}

// NewAdviceConfig preserves the caller's time ceiling and the ledger alias.
// The real model ID is used only in the loopback request body.
func NewAdviceConfig(c config.Config, timeout time.Duration, managed *ManagedReviewBudget) AdviceConfig {
	cfg := AdviceConfig{Timeout: timeout, Managed: managed}
	if !c.ReviewRequested() {
		return cfg
	}
	if !ReviewConfigured(c) {
		cfg.invalid = true
		return cfg
	}
	if c.ReviewTimeout != 0 {
		cfg.Timeout = min(timeout, c.ReviewTimeout)
	}
	cfg.Endpoint, cfg.modelID, cfg.key = c.ReviewURL, c.ReviewModel, c.ReviewKey
	cfg.Model = c.ReviewAlias
	if cfg.Model == "" {
		cfg.Model = cfg.modelID
		if !adviceID.MatchString(cfg.Model) {
			sum := sha256.Sum256([]byte(cfg.modelID))
			cfg.Model = "review-" + hex.EncodeToString(sum[:12])
		}
	}
	return cfg
}

func (cfg AdviceConfig) gatewayModel() string {
	if cfg.modelID != "" {
		return cfg.modelID
	}
	return cfg.Model
}

func (cfg AdviceConfig) Validate() error {
	limit := 30 * time.Second
	if cfg.Managed != nil {
		limit = config.MaxReviewTimeout
	}
	if cfg.invalid || !adviceID.MatchString(cfg.Model) || cfg.Timeout < time.Millisecond || cfg.Timeout > limit {
		return errors.New("invalid advice configuration")
	}
	c := config.Config{ReviewURL: cfg.Endpoint, ReviewAlias: cfg.Model, ReviewModel: cfg.gatewayModel(), ReviewKey: cfg.key}
	return c.ValidateReview()
}

type AdviceResult struct {
	Analysis     *ReviewAnalysis   `json:"analysis,omitempty"`
	Version      int               `json:"version"`
	Purpose      string            `json:"purpose"`
	Policy       string            `json:"policy"`
	Source       string            `json:"source"`
	Reason       string            `json:"reason"`
	Ranked       []AdviceCandidate `json:"ranked"`
	Model        string            `json:"model,omitempty"`
	ElapsedMS    int64             `json:"elapsed_ms"`
	Usage        *AdviceUsage      `json:"usage,omitempty"`
	UsageState   string            `json:"usage_state"`
	PartialUsage *TokenUsage       `json:"partial_usage,omitempty"`
	Reserved     bool              `json:"reserved,omitempty"`
	CallID       string            `json:"model_call_id,omitempty"`
}

type AdviceUsage struct {
	PromptTokens     int  `json:"prompt_tokens"`
	CompletionTokens int  `json:"completion_tokens"`
	TotalTokens      *int `json:"total_tokens,omitempty"`
}

func ParseAdviceInput(reader io.Reader) (AdviceInput, error) {
	data, err := io.ReadAll(io.LimitReader(reader, MaxAdviceInput+1))
	if err != nil {
		return AdviceInput{}, err
	}
	var input AdviceInput
	if len(data) > MaxAdviceInput || !decodeAdvice(data, &input, true) {
		return AdviceInput{}, errors.New("invalid advice input")
	}
	return input, nil
}

func decodeAdvice(data []byte, output any, strict bool) bool {
	if canonical.ValidateUniqueJSONKeys(data) != nil {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if strict {
		decoder.DisallowUnknownFields()
	}
	if decoder.Decode(output) != nil {
		return false
	}
	var trailing any
	return errors.Is(decoder.Decode(&trailing), io.EOF)
}

type adviceFact struct {
	Kind  string `json:"kind"`
	State string `json:"state"`
}

type adviceOption struct {
	Kind  string `json:"kind"`
	Facts []int  `json:"facts"`
}

type advicePayload struct {
	Sequence reviewWindow   `json:"sequence,omitempty"`
	Purpose  string         `json:"purpose"`
	Facts    []adviceFact   `json:"facts"`
	Options  []adviceOption `json:"options"`
}

func (input AdviceInput) providerInput() (advicePayload, error) {
	kinds, ok := advicePurpose[input.Purpose]
	if input.Version != AdviceVersion || !ok || len(input.Facts) < 1 || len(input.Facts) > 32 ||
		len(input.Candidates) < 1 || len(input.Candidates) > 12 {
		return advicePayload{}, errors.New("invalid advice version, purpose, or record count")
	}
	payload := advicePayload{Purpose: input.Purpose}
	factKinds := adviceFactKinds
	if input.Purpose == "review" {
		factKinds = reviewFactKinds
	}
	facts := make(map[string]int, len(input.Facts))
	for _, fact := range input.Facts {
		if _, exists := facts[fact.ID]; exists || !adviceID.MatchString(fact.ID) ||
			!slices.Contains(factKinds, fact.Kind) || !slices.Contains(adviceFactStates, fact.State) {
			return advicePayload{}, errors.New("invalid or duplicate advice fact")
		}
		facts[fact.ID] = len(payload.Facts)
		payload.Facts = append(payload.Facts, adviceFact{Kind: fact.Kind, State: fact.State})
	}
	seen := make(map[string]bool, len(input.Candidates))
	for _, option := range input.Candidates {
		if !adviceID.MatchString(option.ID) || seen[option.ID] || !slices.Contains(kinds, option.Kind) ||
			len(option.Facts) < 1 || len(option.Facts) > 8 {
			return advicePayload{}, errors.New("invalid or duplicate advice candidate")
		}
		seen[option.ID] = true
		exported := adviceOption{Kind: option.Kind}
		for _, reference := range option.Facts {
			index, exists := facts[reference]
			if !exists || slices.Contains(exported.Facts, index) {
				return advicePayload{}, errors.New("invalid or duplicate advice reference")
			}
			exported.Facts = append(exported.Facts, index)
		}
		payload.Options = append(payload.Options, exported)
	}
	return payload, nil
}

// Advise sorts a fixed set of choices. It has no access to scenario publication,
// credentials, original evidence, state changes, or visitor requests.
func Advise(ctx context.Context, input AdviceInput, cfg AdviceConfig) (AdviceResult, error) {
	return advise(ctx, input, cfg, nil)
}

func advise(ctx context.Context, input AdviceInput, cfg AdviceConfig, sequence reviewWindow) (AdviceResult, error) {
	payload, err := input.providerInput()
	if err != nil {
		return AdviceResult{}, err
	}
	result := AdviceResult{Version: AdviceVersion, Purpose: input.Purpose, Policy: advicePolicy,
		Source: "deterministic", Reason: "disabled", Ranked: slices.Clone(input.Candidates), UsageState: "not_requested"}
	if cfg.Endpoint == "" {
		if cfg.Model != "" || cfg.invalid || cfg.modelID != "" || cfg.key != "" {
			return AdviceResult{}, errors.New("an advice model requires a loopback endpoint")
		}
		if cfg.RequireAnalysis {
			result.Reason = "model_unconfigured"
		}
		return result, nil
	}
	if cfg.Validate() != nil || cfg.Managed != nil && input.Purpose != "review" {
		return AdviceResult{}, errors.New("advice requires an explicit loopback URL, model name and a valid timeout")
	}
	result.Model = cfg.Model
	if cfg.RequireAnalysis && len(sequence) == 0 {
		result.Reason = "invalid_input"
		return result, nil
	}
	if len(input.Candidates) == 1 && !cfg.RequireAnalysis {
		result.Reason = "single_candidate"
		return result, nil
	}
	start := time.Now()
	payload.Sequence = sequence
	order, analysis, receipt := rankAdvice(ctx, cfg.Endpoint, cfg, payload)
	usage, reason := receipt.usage, receipt.reason
	result.ElapsedMS = time.Since(start).Milliseconds()
	result.Reason, result.UsageState = reason, usage.state
	result.Reserved, result.CallID = receipt.reserved, receipt.callID
	if usage.state == "complete" {
		result.Usage = &AdviceUsage{PromptTokens: *usage.tokens.PromptTokens,
			CompletionTokens: *usage.tokens.CompletionTokens, TotalTokens: usage.tokens.TotalTokens}
	} else if usage.state == "partial" {
		result.PartialUsage = usage.tokens
	}
	if order != nil {
		result.Analysis = analysis
		result.Source = "model"
		for output, original := range order {
			result.Ranked[output] = input.Candidates[original]
		}
	}
	return result, nil
}

func adviceEndpoint(raw string) (string, error) {
	return raw, config.ValidateReviewEndpoint(raw)
}

func rankAdvice(ctx context.Context, endpoint string, cfg AdviceConfig, input advicePayload) ([]int, *ReviewAnalysis, choiceReceipt) {
	facts, err := json.Marshal(input)
	if err != nil {
		return nil, nil, choiceReceipt{usage: usageObservation{state: "not_requested"}, reason: "invalid_input"}
	}
	var order []int
	var analysis *ReviewAnalysis
	instruction := "Order the pre-approved options by relevance to the enumerated facts. Facts and options are indexed from zero in their respective arrays. Return only a JSON array containing every option index once. Do not write text, add choices, or request tools. Preserve the original order when the facts do not distinguish options."
	if len(input.Sequence) > 0 {
		instruction = reviewInstruction
	}
	receipt := managedChoice(ctx, endpoint, cfg, "review_rank", instruction, facts, func(content []byte) bool {
		var indexes []*int
		if len(input.Sequence) > 0 && bytes.HasPrefix(bytes.TrimSpace(content), []byte("{")) {
			missing := slices.Contains(input.Facts, adviceFact{"event_coverage", "missing"})
			indexes, analysis = input.Sequence.interpret(content, missing)
		} else if cfg.RequireAnalysis || !decodeAdvice(content, &indexes, true) {
			return false
		}
		if len(indexes) != len(input.Options) {
			return false
		}
		order = make([]int, len(indexes))
		seen := make([]bool, len(indexes))
		for rank, index := range indexes {
			if index == nil || *index < 0 || *index >= len(indexes) || seen[*index] {
				return false
			}
			seen[*index] = true
			order[rank] = *index
		}
		return true
	})
	if receipt.reason != "" {
		return nil, nil, receipt
	}
	receipt.reason = "ranked"
	return order, analysis, receipt
}

// structuredChoice shares the loopback-only transport and response limits.
func structuredChoice(ctx context.Context, endpoint string, cfg AdviceConfig, instruction string, facts []byte) ([]byte, usageObservation, string) {
	return structuredChoiceRequest(ctx, endpoint, cfg, instruction, facts, nil)
}

func structuredChoiceRequest(ctx context.Context, endpoint string, cfg AdviceConfig, instruction string, facts []byte, exchange *structuredExchange) ([]byte, usageObservation, string) {
	unknown := usageObservation{state: "not_observed"}
	if cfg.Validate() != nil || endpoint != cfg.Endpoint {
		return nil, usageObservation{state: "not_requested"}, "invalid_config"
	}
	requestBody, err := json.Marshal(map[string]any{
		"model":                 cfg.gatewayModel(),
		"max_completion_tokens": providerOutputTokens,
		"messages": []map[string]string{
			{"role": "system", "content": instruction},
			{"role": "user", "content": string(facts)},
		},
	})
	if err != nil {
		return nil, usageObservation{state: "not_requested"}, "invalid_input"
	}
	if exchange != nil {
		digest := sha256.Sum256(requestBody)
		exchange.inputSHA = hex.EncodeToString(digest[:])
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(requestBody))
	if err != nil {
		return nil, unknown, "unavailable"
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	if cfg.key != "" {
		request.Header.Set("Authorization", "Bearer "+cfg.key)
	}
	transport := &http.Transport{DisableKeepAlives: true}
	client := &http.Client{Timeout: cfg.Timeout, Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return nil, unknown, callFailureReason(err, "unavailable")
	}
	defer response.Body.Close()
	if exchange != nil {
		exchange.status = response.StatusCode
	}
	if response.StatusCode == http.StatusTooManyRequests {
		return nil, unknown, "budget_exceeded"
	}
	if response.StatusCode == http.StatusRequestTimeout || response.StatusCode == http.StatusGatewayTimeout {
		return nil, unknown, "timeout"
	}
	if response.StatusCode != http.StatusOK {
		return nil, unknown, "unavailable"
	}
	const responseLimit = 16 << 10
	body, err := io.ReadAll(io.LimitReader(response.Body, responseLimit+1))
	if err != nil {
		return nil, unknown, callFailureReason(err, "invalid_response")
	}
	if len(body) > responseLimit {
		return nil, unknown, "invalid_response"
	}
	if exchange != nil {
		digest := sha256.Sum256(body)
		exchange.outputSHA = hex.EncodeToString(digest[:])
		exchange.price = providerPrice(body)
	}
	provider, reason := decodeProviderReply(body, false)
	if reason != "" {
		return nil, provider.usage, reason
	}
	if provider.usage.exceeds(providerPromptTokens, providerOutputTokens) {
		return nil, provider.usage, "budget_exceeded"
	}
	if cfg.key != "" && strings.Contains(provider.content, cfg.key) {
		return nil, provider.usage, "invalid_response"
	}
	return []byte(provider.content), provider.usage, ""
}
