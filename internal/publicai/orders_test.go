package publicai

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOrderHistoryAdapters(t *testing.T) {
	server, sink, _ := fixture(t, DefaultConfig(), ollamaTestKey)
	history := []any{
		map[string]any{"role": "user", "content": "列出华东采购订单"},
		map[string]any{"role": "assistant", "content": "private-marker"},
		map[string]any{"role": "user", "content": "只看待发货的"},
		map[string]any{"role": "user", "content": "合计多少？"},
	}
	for _, tc := range []struct {
		path, field string
		stream      bool
	}{
		{"/v1/chat/completions", "messages", false},
		{"/v1/responses", "input", true},
	} {
		w := post(t, server, tc.path, ollamaTestKey, map[string]any{tc.field: history, "stream": tc.stream}, "203.0.113.10:1234")
		if w.Code != 200 || !strings.Contains(w.Body.String(), "¥4503.50") || strings.Contains(w.Body.String(), "private-marker") {
			t.Fatal(w.Code, w.Body.String())
		}
		if tc.stream {
			if !strings.Contains(w.Body.String(), "event: response.completed") {
				t.Fatal("missing completion")
			}
			continue
		}
		var result struct {
			Choices []struct{ Message struct{ Content string } }
			Usage   struct {
				Completion int `json:"completion_tokens"`
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Choices) != 1 || result.Usage.Completion != estimateTokensText(result.Choices[0].Message.Content) {
			t.Fatal("inconsistent usage", w.Body.String())
		}
	}
	preview := post(t, server, "/v1/chat/completions", ollamaTestKey, map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": "shipment-102"},
		map[string]any{"role": "assistant", "content": "PO-104"},
		map[string]any{"role": "user", "content": "what if we return it?"},
	}}, "203.0.113.10:1234")
	if preview.Code != 200 || !strings.Contains(preview.Body.String(), "returned 3") || !strings.Contains(preview.Body.String(), "What-if only") || strings.Contains(preview.Body.String(), "PO-104") {
		t.Fatal(preview.Code, preview.Body.String())
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	raw, err := json.Marshal(sink.observations)
	if err != nil || len(sink.observations) < 2 || strings.Contains(string(raw), "private-marker") || strings.Contains(string(raw), "华东") {
		t.Fatal("unexpected observation payload")
	}
}
