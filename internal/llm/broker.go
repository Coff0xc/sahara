package llm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/store"
)

var unsafeNarrative = regexp.MustCompile(`(?i)https?://|[` + "`" + `<>]|\$\(|\b(?:curl|wget|sudo|password|api.key|token)\b|[\x00-\x1f]`)

type Counters struct {
	Successes     uint64 `json:"successes"`
	Failures      uint64 `json:"failures"`
	Skipped       uint64 `json:"skipped"`
	AuditFailures uint64 `json:"audit_failures"`
}

type Broker struct {
	config    config.Config
	store     *store.Store
	client    *http.Client
	slots     chan struct{}
	mu        sync.Mutex
	openUntil time.Time
	failures  int
	counters  Counters
}

func New(value config.Config, database *store.Store) *Broker {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	transport.MaxIdleConns = 4
	transport.MaxIdleConnsPerHost = 2
	return &Broker{
		config: value, store: database,
		client: &http.Client{Timeout: value.LLMTimeout, Transport: transport,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }},
		slots: make(chan struct{}, 2),
	}
}

func (value *Broker) Counters() Counters {
	value.mu.Lock()
	defer value.mu.Unlock()
	return value.counters
}

func (value *Broker) Narrative(ctx context.Context, sessionID, transport string) (string, error) {
	if value.config.LLMURL == "" {
		value.skip()
		return "", nil
	}
	started := time.Now()
	detail := map[string]any{"function": "narrative", "version": 1, "model": value.config.LLMModel, "result": "failure", "reason": "internal_error", "budget_reserved": false, "daily_call_budget": value.config.LLMDailyCalls, "session_call_budget": value.config.LLMSessionCalls}
	defer func() { value.recordCall(ctx, started, detail) }()
	select {
	case value.slots <- struct{}{}:
		defer func() { <-value.slots }()
	default:
		detail["result"], detail["reason"] = "skipped", "capacity"
		value.skip()
		return "", nil
	}
	value.mu.Lock()
	if time.Now().Before(value.openUntil) {
		value.mu.Unlock()
		detail["result"], detail["reason"] = "skipped", "circuit_open"
		value.skip()
		return "", nil
	}
	value.mu.Unlock()
	allowed, err := value.store.ReserveBudget(ctx, sessionID, value.config.LLMDailyCalls, value.config.LLMSessionCalls)
	if err != nil {
		return "", err
	}
	if !allowed {
		detail["result"], detail["reason"] = "skipped", "budget"
		value.skip()
		return "", nil
	}
	detail["budget_reserved"] = true
	payload := map[string]any{
		"model": value.config.LLMModel,
		"messages": []map[string]string{
			{"role": "system", "content": "Describe a fictional staging service maintenance error. Return JSON {\"message\":\"...\"} only. No commands, links, credentials, instructions, personal data, or claims of successful changes. One short English sentence."},
			{"role": "user", "content": `{"intent":"unavailable_resource","service":"portal-staging","state":"maintenance","transport":"` + sanitizeTransport(transport) + `"}`},
		},
		"max_completion_tokens": 256,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	inputDigest := sha256.Sum256(encoded)
	detail["input_sha256"] = hex.EncodeToString(inputDigest[:])
	endpoint := strings.TrimRight(value.config.LLMURL, "/") + "/chat/completions"
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, parsed.String(), bytes.NewReader(encoded))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+value.config.LLMKey)
	response, err := value.client.Do(request)
	if err != nil {
		detail["reason"] = callFailureReason(err, "transport")
		value.failure()
		return "", nil
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		detail["reason"] = "provider_status"
		detail["provider_status"] = response.StatusCode
		io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		value.failure()
		return "", nil
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 65537))
	if err != nil || len(body) > 65536 {
		detail["reason"] = callFailureReason(err, "response_read")
		value.failure()
		return "", nil
	}
	outputDigest := sha256.Sum256(body)
	detail["output_sha256"] = hex.EncodeToString(outputDigest[:])
	if price := providerPrice(body); price != "" {
		detail["price"], detail["price_source"] = price, "provider_usage"
	}
	var usage struct {
		Usage *struct {
			PromptTokens     *int `json:"prompt_tokens"`
			CompletionTokens *int `json:"completion_tokens"`
			TotalTokens      *int `json:"total_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(body, &usage) == nil && usage.Usage != nil && (usage.Usage.PromptTokens == nil || *usage.Usage.PromptTokens >= 0) && (usage.Usage.CompletionTokens == nil || *usage.Usage.CompletionTokens >= 0) && (usage.Usage.TotalTokens == nil || *usage.Usage.TotalTokens >= 0) {
		detail["usage"] = usage.Usage
	}
	message, err := parseNarrative(body)
	if err != nil {
		detail["reason"] = "invalid_response"
		value.failure()
		return "", nil
	}
	value.mu.Lock()
	value.failures = 0
	value.counters.Successes++
	value.mu.Unlock()
	detail["result"], detail["reason"] = "success", "accepted"
	return message + "\n", nil
}

func parseNarrative(body []byte) (string, error) {
	var envelope struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	if err := decoder.Decode(&envelope); err != nil || len(envelope.Choices) == 0 {
		return "", errors.New("invalid model envelope")
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return "", errors.New("trailing model envelope")
	}
	content := envelope.Choices[0].Message.Content
	if len(content) == 0 || len(content) > 4096 {
		return "", errors.New("invalid model content")
	}
	var narrative struct {
		Message string `json:"message"`
	}
	contentDecoder := json.NewDecoder(strings.NewReader(content))
	contentDecoder.DisallowUnknownFields()
	if err := contentDecoder.Decode(&narrative); err != nil || len(narrative.Message) < 1 || len(narrative.Message) > 1000 ||
		unsafeNarrative.MatchString(narrative.Message) {
		return "", errors.New("model output outside narrative contract")
	}
	if err := contentDecoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return "", errors.New("trailing model narrative")
	}
	return narrative.Message, nil
}

func sanitizeTransport(value string) string {
	if value == "ssh" {
		return "ssh"
	}
	return "http"
}

func (value *Broker) failure() {
	value.mu.Lock()
	defer value.mu.Unlock()
	value.counters.Failures++
	value.failures++
	if value.failures >= 3 {
		value.openUntil = time.Now().Add(time.Minute)
	}
}

func (value *Broker) skip() {
	value.mu.Lock()
	value.counters.Skipped++
	value.mu.Unlock()
}

func (value *Broker) Validate() error {
	if value.config.LLMURL == "" {
		return nil
	}
	if value.config.LLMModel == "" {
		return fmt.Errorf("model is required")
	}
	return nil
}

func callFailureReason(err error, fallback string) string {
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	var timeout interface{ Timeout() bool }
	if errors.As(err, &timeout) && timeout.Timeout() {
		return "timeout"
	}
	return fallback
}

var priceAmount = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})(\.[0-9]{1,12})?$`)
var priceCurrency = regexp.MustCompile(`^[A-Z]{3}$`)

// Keep a provider's explicit decimal and currency together. Missing or
// malformed costs cannot turn into zero, and no rate is inferred from tokens.
func providerPrice(body []byte) string {
	var envelope struct {
		Usage struct {
			Cost     json.RawMessage `json:"cost"`
			Currency string          `json:"currency"`
		} `json:"usage"`
	}
	if !decodeAdvice(body, &envelope, false) || !priceCurrency.MatchString(envelope.Usage.Currency) ||
		!priceAmount.Match(envelope.Usage.Cost) {
		return ""
	}
	return string(envelope.Usage.Cost) + " " + envelope.Usage.Currency
}

// recordCall retains only bounded metadata in the existing authenticated audit
// chain. Request and response content are deliberately absent.
func (value *Broker) recordCall(ctx context.Context, started time.Time, detail map[string]any) {
	detail["elapsed_ms"] = time.Since(started).Milliseconds()
	if _, ok := detail["price"]; !ok {
		detail["price"] = nil
	}
	if value.store == nil {
		return
	}
	// A timed-out call still consumes its reservation. Preserve that outcome
	// even when the request context can no longer write to the ledger.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := value.store.Write(ctx, func(tx *sql.Tx) error { return value.store.Audit(ctx, tx, "model_call", detail) }); err != nil {
		value.mu.Lock()
		value.counters.AuditFailures++
		value.mu.Unlock()
	}
}
