// Package aisynthetic serializes local synthetic replies. It never handles
// identity, persistence, network clients or provider execution.
package aisynthetic

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
)

func StartStream(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
}

// Each frame is written and flushed before the next one. After an error or
// cancellation, the caller stops without a misleading completion marker.
func WriteFrame(ctx context.Context, w http.ResponseWriter, event string, payload any) bool {
	if ctx.Err() != nil {
		return false
	}
	frame := ""
	if event != "" {
		frame = "event: " + event + "\n"
	}
	if payload == nil {
		frame += "data: [DONE]\n\n"
	} else {
		data, err := json.Marshal(payload)
		if err != nil {
			return false
		}
		frame += "data: " + string(data) + "\n\n"
	}
	if n, err := w.Write([]byte(frame)); err != nil || n != len(frame) || ctx.Err() != nil {
		return false
	}
	err := http.NewResponseController(w).Flush()
	return err == nil || errors.Is(err, http.ErrNotSupported)
}

// Response emits the same single synthetic message as JSON or bounded SSE.
// The caller must have already admitted the operation. Recheck may revoke the
// ability to continue a stream, without emitting any further frame.
func Response(ctx context.Context, w http.ResponseWriter, model, answer string, created int64, prompt, completion int, stream bool, recheck func() bool) {
	if ctx.Err() != nil {
		return
	}
	id := "resp_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:24]
	itemID := "msg_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:24]
	response := map[string]any{
		"id": id, "object": "response", "created_at": created, "status": "in_progress", "model": model,
		"error": nil, "incomplete_details": nil, "output": []any{}, "usage": nil,
		"store": false, "parallel_tool_calls": false, "tool_choice": "none", "tools": []any{}, "metadata": map[string]string{},
	}
	message := map[string]any{"type": "message", "id": itemID, "role": "assistant", "status": "in_progress", "content": []any{}}
	part := map[string]any{"type": "output_text", "text": "", "annotations": []any{}, "logprobs": []any{}}
	sequence := 0
	emit := func(name string, fields map[string]any) bool {
		fields["type"], fields["sequence_number"] = name, sequence
		sequence++
		return ctx.Err() == nil && recheck() && WriteFrame(ctx, w, name, fields)
	}
	if stream {
		StartStream(w)
		if !emit("response.created", map[string]any{"response": response}) ||
			!emit("response.in_progress", map[string]any{"response": response}) ||
			!emit("response.output_item.added", map[string]any{"output_index": 0, "item": message}) ||
			!emit("response.content_part.added", map[string]any{"output_index": 0, "item_id": itemID, "content_index": 0, "part": part}) ||
			!emit("response.output_text.delta", map[string]any{"output_index": 0, "item_id": itemID, "content_index": 0, "delta": answer, "logprobs": []any{}}) {
			return
		}
	}
	part["text"] = answer
	message["status"], message["content"] = "completed", []any{part}
	response["status"], response["output"] = "completed", []any{message}
	response["usage"] = map[string]any{
		"input_tokens": prompt, "output_tokens": completion, "total_tokens": prompt + completion,
		"input_tokens_details": map[string]int{"cached_tokens": 0}, "output_tokens_details": map[string]int{"reasoning_tokens": 0},
	}
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
		return
	}
	if !emit("response.output_text.done", map[string]any{"output_index": 0, "item_id": itemID, "content_index": 0, "text": answer, "logprobs": []any{}}) ||
		!emit("response.content_part.done", map[string]any{"output_index": 0, "item_id": itemID, "content_index": 0, "part": part}) ||
		!emit("response.output_item.done", map[string]any{"output_index": 0, "item": message}) {
		return
	}
	emit("response.completed", map[string]any{"response": response})
}
