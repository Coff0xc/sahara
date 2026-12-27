package aisynthetic

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"strings"
)

const (
	EmbeddingDimensions = 32
	MaxEmbeddingBatch   = 16
	MaxEmbeddingBytes   = 8192
	MaxBatchBytes       = 16384
)

// Embeddings holds only shape, encoding and a request-cost estimate. The
// vector never depends on text, identity, environment, a key, or a model.
type Embeddings struct {
	Count        int
	PromptTokens int
	encoded      bool
}

// DecodeEmbeddings accepts the text-only subset of the two wire formats.
// Callers check raw request size, valid UTF-8 and duplicate JSON members.
func DecodeEmbeddings(fields map[string]any, ollama bool) (Embeddings, bool) {
	var result Embeddings
	model, ok := fields["model"].(string)
	if !ok || model == "" || len(model) > 96 || strings.TrimSpace(model) != model {
		return Embeddings{}, false
	}
	for name, value := range fields {
		switch name {
		case "input", "model":
		case "dimensions":
			if value != float64(EmbeddingDimensions) {
				return Embeddings{}, false
			}
		case "encoding_format":
			if ollama || (value != "float" && value != "base64") {
				return Embeddings{}, false
			}
			result.encoded = value == "base64"
		case "truncate":
			if _, ok := value.(bool); !ok || !ollama {
				return Embeddings{}, false
			}
		case "options":
			if options, ok := value.(map[string]any); !ollama || !ok || len(options) != 0 {
				return Embeddings{}, false
			}
		default:
			return Embeddings{}, false
		}
	}
	var input []any
	switch value := fields["input"].(type) {
	case string:
		input = []any{value}
	case []any:
		input = value
	}
	if len(input) == 0 || len(input) > MaxEmbeddingBatch {
		return Embeddings{}, false
	}
	result.Count = len(input)
	result.PromptTokens = 8
	total := 0
	for _, item := range input {
		text, ok := item.(string)
		total += len(text)
		if !ok || len(text) > MaxEmbeddingBytes || total > MaxBatchBytes || strings.TrimSpace(text) == "" {
			return Embeddings{}, false
		}
		encoded, _ := json.Marshal(text)
		result.PromptTokens += len(encoded)/4 + 4
	}
	return result, true
}

// Output is a wire-compatibility fixture. A fixed unit vector avoids both
// retaining semantic information and division by zero in normal SDK clients.
func (request Embeddings) Output(model string, ollama bool) map[string]any {
	floats := [EmbeddingDimensions]float32{1}
	if ollama {
		values := make([][EmbeddingDimensions]float32, request.Count)
		for i := range values {
			values[i] = floats
		}
		return map[string]any{"model": model, "embeddings": values, "total_duration": 0, "load_duration": 0, "prompt_eval_count": request.PromptTokens}
	}
	var vector any = floats
	if request.encoded {
		var raw [EmbeddingDimensions * 4]byte
		binary.LittleEndian.PutUint32(raw[:4], math.Float32bits(floats[0]))
		vector = base64.StdEncoding.EncodeToString(raw[:])
	}
	data := make([]map[string]any, request.Count)
	for i := range data {
		data[i] = map[string]any{"index": i, "object": "embedding", "embedding": vector}
	}
	return map[string]any{"object": "list", "model": model, "data": data, "usage": map[string]int{"prompt_tokens": request.PromptTokens, "total_tokens": request.PromptTokens}}
}
