package llm

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/store"
)

const (
	providerOutputTokens = store.ModelCompletionTokenLimit
	providerPromptTokens = store.ModelPromptTokenLimit
)

// TokenUsage preserves the provider's reported values, including explicit zero.
// Missing fields stay unknown, and totals are never derived from partial data.
type TokenUsage struct {
	PromptTokens     *int `json:"prompt_tokens,omitempty"`
	CompletionTokens *int `json:"completion_tokens,omitempty"`
	TotalTokens      *int `json:"total_tokens,omitempty"`
}

type usageObservation struct {
	state  string
	tokens *TokenUsage
}

type providerReply struct {
	content string
	usage   usageObservation
}

// Provider envelopes allow extension fields, but reject case aliases of the
// contract fields so encoding/json cannot silently overwrite a known value.
func providerObject(raw []byte, recognized ...string) (map[string]json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, false
	}
	for key := range fields {
		for _, exact := range recognized {
			if key != exact && strings.EqualFold(key, exact) {
				return nil, false
			}
		}
	}
	return fields, true
}

func isAbsent(raw json.RawMessage) bool {
	return len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func observeUsage(raw json.RawMessage) usageObservation {
	if isAbsent(raw) {
		return usageObservation{state: "missing"}
	}
	_, ok := providerObject(raw, "prompt_tokens", "completion_tokens", "total_tokens", "cost", "currency")
	var usage TokenUsage
	if !ok || json.Unmarshal(raw, &usage) != nil {
		return usageObservation{state: "invalid"}
	}
	prompt, completion, total := usage.PromptTokens, usage.CompletionTokens, usage.TotalTokens
	for _, value := range []*int{prompt, completion, total} {
		if value != nil && *value < 0 {
			return usageObservation{state: "invalid"}
		}
	}
	if total != nil {
		if prompt != nil && *prompt > *total || completion != nil && *completion > *total {
			return usageObservation{state: "invalid"}
		}
		// Subtraction avoids overflow, including on 32-bit clients.
		if prompt != nil && completion != nil && *total-*prompt != *completion {
			return usageObservation{state: "invalid"}
		}
	}
	if prompt == nil && completion == nil && total == nil {
		return usageObservation{state: "missing"}
	}
	if prompt == nil || completion == nil {
		return usageObservation{state: "partial", tokens: &usage}
	}
	return usageObservation{state: "complete", tokens: &usage}
}

func (u usageObservation) exceeds(promptLimit, completionLimit int) bool {
	if u.tokens == nil {
		return false
	}
	v := u.tokens
	return v.CompletionTokens != nil && *v.CompletionTokens > completionLimit ||
		promptLimit > 0 && (v.PromptTokens != nil && *v.PromptTokens > promptLimit ||
			v.TotalTokens != nil && *v.TotalTokens > promptLimit+completionLimit)
}

// decodeProviderReply validates the common text-only response contract. Only
// the older narrative adapter permits a provider that omits finish_reason.
// Explicit unfinished replies and tool requests are never accepted.
func decodeProviderReply(body []byte, legacyFinish bool) (providerReply, string) {
	result := providerReply{usage: usageObservation{state: "not_observed"}}
	if canonical.ValidateUniqueJSONKeys(body) != nil {
		return result, "invalid_response"
	}
	envelope, ok := providerObject(body, "choices", "usage")
	if !ok {
		return result, "invalid_response"
	}
	result.usage = observeUsage(envelope["usage"])
	if result.usage.state == "invalid" {
		return result, "invalid_response"
	}
	var choices []json.RawMessage
	if json.Unmarshal(envelope["choices"], &choices) != nil || len(choices) != 1 {
		return result, "invalid_response"
	}
	choice, ok := providerObject(choices[0], "message", "finish_reason")
	if !ok {
		return result, "invalid_response"
	}
	if raw := choice["finish_reason"]; len(raw) != 0 || !legacyFinish {
		var reason string
		if json.Unmarshal(raw, &reason) != nil || reason != "stop" {
			return result, "invalid_response"
		}
	}
	message, ok := providerObject(choice["message"], "content", "tool_calls", "function_call")
	if !ok || !isAbsent(message["tool_calls"]) || !isAbsent(message["function_call"]) ||
		json.Unmarshal(message["content"], &result.content) != nil || result.content == "" {
		return result, "invalid_response"
	}
	return result, ""
}
