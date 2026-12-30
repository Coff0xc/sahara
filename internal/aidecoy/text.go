package aidecoy

import (
	"encoding/json"
	"strings"

	"github.com/Coff0xc/sahara/internal/aisynthetic"
	"github.com/Coff0xc/sahara/internal/scenario"
)

const (
	ResponsesAPI     = "responses"
	EmbeddingsAPI    = "embeddings"
	MaxResponseItems = 128
)

// Do not carry text, instructions, metadata, references or excerpts past
// validation. These endpoints have no conversation store and cannot execute
// tools, fetch URLs or process client files.
type textInput struct {
	api, model    string
	answer        string
	count, prompt int
	stream        bool
	embedding     aisynthetic.Embeddings
}

func decodeText(raw []byte, embed bool) (textInput, bool) {
	var fields map[string]any
	if scenario.CheckJSON(raw) != nil || json.Unmarshal(raw, &fields) != nil {
		return textInput{}, false
	}
	model, ok := fields["model"].(string)
	if !ok || !scenario.ValidModelID(model) {
		return textInput{}, false
	}
	if embed {
		batch, valid := aisynthetic.DecodeEmbeddings(fields, false)
		return textInput{api: EmbeddingsAPI, model: model, count: batch.Count, embedding: batch}, valid
	}
	request := textInput{api: ResponsesAPI, model: model, prompt: 8}
	for key, v := range fields {
		switch key {
		case "model", "input":
		case "stream":
			if request.stream, ok = v.(bool); !ok {
				return textInput{}, false
			}
		case "store", "background", "parallel_tool_calls":
			if v != false {
				return textInput{}, false
			}
		case "instructions":
			s, ok := v.(string)
			if !ok {
				return textInput{}, false
			}
			request.prompt += len(s)/4 + 4
		case "tools":
			if values, ok := v.([]any); !ok || len(values) != 0 {
				return textInput{}, false
			}
		case "tool_choice":
			if v != "none" {
				return textInput{}, false
			}
		default:
			return textInput{}, false
		}
	}
	switch input := fields["input"].(type) {
	case string:
		if strings.TrimSpace(input) == "" {
			return textInput{}, false
		}
		request.count = 1
	case []any:
		if len(input) == 0 || len(input) > MaxResponseItems {
			return textInput{}, false
		}
		for _, rawItem := range input {
			item, ok := rawItem.(map[string]any)
			if !ok || !validTextItem(item) {
				return textInput{}, false
			}
		}
		request.count = len(input)
	default:
		return textInput{}, false
	}
	encoded, _ := json.Marshal(fields["input"])
	request.prompt += len(encoded)/4 + 4*request.count
	request.answer = aisynthetic.OrderAnswer(fields["input"])
	if request.answer == "" {
		request.answer = syntheticReply
	}
	return request, true
}

func validTextItem(item map[string]any) bool {
	for name, value := range item {
		switch name {
		case "role", "content":
		case "type":
			if value != "message" {
				return false
			}
		default:
			return false
		}
	}
	switch item["role"] {
	case "user", "system", "developer", "assistant":
	default:
		return false
	}
	switch content := item["content"].(type) {
	case string:
		return strings.TrimSpace(content) != ""
	case []any:
		if len(content) == 0 || len(content) > 32 {
			return false
		}
		for _, raw := range content {
			part, ok := raw.(map[string]any)
			text, hasText := part["text"].(string)
			if !ok || len(part) != 2 || part["type"] != "input_text" || !hasText || strings.TrimSpace(text) == "" {
				return false
			}
		}
		return true
	}
	return false
}
