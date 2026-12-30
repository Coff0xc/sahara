package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/world"
)

// DomainAdvice is a single local, reviewable proposal. The Preview is
// independently evaluated by the authoritative domain, never applied here.
type DomainAdvice[C, P any] struct {
	Version                int         `json:"version"`
	Source                 string      `json:"source"`
	Reason                 string      `json:"reason"`
	WorldRevision          int64       `json:"world_revision"`
	Model                  string      `json:"model"`
	ElapsedMS              int64       `json:"elapsed_ms"`
	UsageState             string      `json:"usage_state"`
	Usage                  *TokenUsage `json:"usage,omitempty"`
	InputSHA256            string      `json:"input_sha256,omitempty"`
	OutputSHA256           string      `json:"output_sha256,omitempty"`
	ProviderRequestSHA256  string      `json:"provider_request_sha256,omitempty"`
	ProviderResponseSHA256 string      `json:"provider_response_sha256,omitempty"`
	ProviderStatus         int         `json:"provider_status,omitempty"`
	ReportedPrice          string      `json:"reported_price,omitempty"`
	PromptReportLimit      int         `json:"reported_prompt_token_limit"`
	CompletionRequestLimit int         `json:"requested_completion_token_limit"`
	Proposal               *C          `json:"proposal,omitempty"`
	Preview                *P          `json:"preview,omitempty"`
}

func proposalDigest(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

var domainReference = regexp.MustCompile(`(?i)(?:world|actor|item|order|asset|ticket|room|booking|cmd)-[a-z0-9]`)
var opaqueDomainValue = regexp.MustCompile(`[A-Za-z0-9_-]{43,}`)

func validAdviceIndex(value *int, length int) bool {
	return value != nil && *value >= 0 && *value < length
}

func domainAdviceEndpoint(goal string, cfg AdviceConfig) (string, string, error) {
	goal = strings.TrimSpace(goal)
	endpoint, err := adviceEndpoint(cfg.Endpoint)
	if err != nil || cfg.Managed != nil || !adviceID.MatchString(cfg.Model) || cfg.Timeout < time.Millisecond || cfg.Timeout > 30*time.Second ||
		len(goal) == 0 || len(goal) > 512 || !utf8.ValidString(goal) || strings.ContainsFunc(goal, unicode.IsControl) ||
		strings.Contains(goal, "://") || strings.ContainsAny(goal, "@\\") {
		return "", "", errors.New("invalid synthetic domain advice request")
	}
	return goal, endpoint, nil
}

// Reject ledger identifiers and opaque values with the credential token's
// wire shape even when the current role's view hides those identifiers. A
// user must describe synthetic goals through ordinary words and array indexes.
func containsDomainReference(value, site string, cred world.LedgerCredential, ids []string) bool {
	if domainReference.MatchString(value) || opaqueDomainValue.MatchString(value) || cred.Token != "" && strings.Contains(value, cred.Token) {
		return true
	}
	text := strings.ToLower(value)
	if slices.ContainsFunc(ids, func(id string) bool { return id != "" && strings.Contains(text, strings.ToLower(id)) }) {
		return true
	}
	if site == "" {
		return false
	}
	words := strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' })
	return slices.Contains(words, strings.ToLower(site))
}

func validateDomainAdviceReferences(goal, endpoint, site string, cfg AdviceConfig, cred world.LedgerCredential, ids []string) error {
	address, err := url.Parse(endpoint)
	if err != nil || containsDomainReference(goal, site, cred, ids) || containsDomainReference(cfg.Model, "", cred, ids) ||
		containsDomainReference(address.Path, "", cred, ids) {
		return errors.New("synthetic advice must use array indexes and must not contain local ledger identifiers or credentials in the objective or provider configuration")
	}
	return nil
}

// executeDomainAdvice applies the same bounded text-only model request,
// usage accounting, precise candidate decoder and read-only preview contract
// across business domains. No tool or direct command execution is available.
func executeDomainAdvice[C, P any](ctx context.Context, cfg AdviceConfig, endpoint string, revision int64, available bool, input any, instruction string,
	decode func([]byte) (*C, string, error), preview func(context.Context, C) (P, error)) (DomainAdvice[C, P], error) {
	result := DomainAdvice[C, P]{Version: 1, Source: "none", WorldRevision: revision, Model: cfg.Model, UsageState: "not_requested",
		PromptReportLimit: providerPromptTokens, CompletionRequestLimit: providerOutputTokens}
	if !available {
		result.Reason = "no_supported_business_action"
		return result, nil
	}
	facts, err := json.Marshal(input)
	if err != nil {
		return DomainAdvice[C, P]{}, err
	}
	if len(facts) > MaxAdviceInput {
		result.Reason = "scope_too_large"
		return result, nil
	}
	result.InputSHA256 = proposalDigest(facts)
	if ctx.Err() != nil {
		result.Reason = callFailureReason(ctx.Err(), "canceled")
		return result, nil
	}
	var exchange structuredExchange
	started := time.Now()
	content, usage, reason := structuredChoiceRequest(ctx, endpoint, cfg, instruction, facts, &exchange)
	result.ElapsedMS = time.Since(started).Milliseconds()
	result.UsageState, result.Usage = usage.state, usage.tokens
	result.ProviderRequestSHA256, result.ProviderResponseSHA256, result.ProviderStatus, result.ReportedPrice = exchange.inputSHA, exchange.outputSHA, exchange.status, exchange.price
	if reason != "" {
		result.Reason = reason
		return result, nil
	}
	result.OutputSHA256 = proposalDigest(content)
	command, reason, err := decode(content)
	if err != nil {
		return DomainAdvice[C, P]{}, err
	}
	if reason != "" {
		result.Reason = reason
		return result, nil
	}
	if command == nil {
		result.Reason = "invalid_response"
		return result, nil
	}
	projected, err := preview(ctx, *command)
	switch {
	case errors.Is(err, world.ErrLedgerConflict):
		result.Reason = "stale_state"
	case errors.Is(err, world.ErrLedgerPermission):
		result.Reason = "permission_denied"
	case errors.Is(err, world.ErrLedgerRule):
		result.Reason = "domain_rule_rejected"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		result.Reason = callFailureReason(err, "canceled")
	case err != nil:
		return DomainAdvice[C, P]{}, err
	default:
		if ctx.Err() != nil {
			result.Reason = callFailureReason(ctx.Err(), "canceled")
			break
		}
		result.Source, result.Reason = "model", "ready_for_review"
		result.Proposal, result.Preview = command, &projected
	}
	return result, nil
}
