package publicai

import (
	"context"
	"net/http"
	"strings"

	"github.com/Coff0xc/sahara/internal/aisynthetic"
	"github.com/google/uuid"
)

// Keep the existing Chat usage frame by default. Responses carries usage
// only on its completed response and has its own event format.
func streamOptions(body map[string]any, path string) (stream, includeUsage, valid bool) {
	stream, isBool := body["stream"].(bool)
	if _, supplied := body["stream"]; supplied && !isBool {
		return false, false, false
	}
	includeUsage = true
	if options, supplied := body["stream_options"]; supplied {
		fields, ok := options.(map[string]any)
		if !ok || !stream || path != "/v1/chat/completions" {
			return false, false, false
		}
		if raw, present := fields["include_usage"]; present {
			includeUsage, ok = raw.(bool)
			if !ok {
				return false, false, false
			}
		}
	}
	return stream, includeUsage, true
}

func (value *Server) streamChat(ctx context.Context, w http.ResponseWriter, answer string, prompt, completion int, includeUsage bool) {
	aisynthetic.StartStream(w)
	chunk := map[string]any{
		"id":     "chatcmpl-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:24],
		"object": "chat.completion.chunk", "created": value.now().Unix(), "model": value.Config.Model,
	}
	for _, choice := range []map[string]any{
		{"index": 0, "delta": map[string]string{"role": "assistant", "content": ""}, "finish_reason": nil},
		{"index": 0, "delta": map[string]string{"content": answer}, "finish_reason": nil},
		{"index": 0, "delta": map[string]string{}, "finish_reason": "stop"},
	} {
		chunk["choices"] = []any{choice}
		if !aisynthetic.WriteFrame(ctx, w, "", chunk) {
			return
		}
	}
	if includeUsage {
		chunk["choices"] = []any{}
		chunk["usage"] = map[string]int{"prompt_tokens": prompt, "completion_tokens": completion, "total_tokens": prompt + completion}
		if !aisynthetic.WriteFrame(ctx, w, "", chunk) {
			return
		}
	}
	aisynthetic.WriteFrame(ctx, w, "", nil)
}
