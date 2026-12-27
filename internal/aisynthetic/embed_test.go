package aisynthetic

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestEmbeddingEncodingAndTextBoundaries(t *testing.T) {
	first := strings.Repeat("a", MaxEmbeddingBytes)
	result, ok := DecodeEmbeddings(map[string]any{"model": "demo", "input": []any{first, first}, "encoding_format": "base64", "dimensions": float64(32)}, false)
	if !ok || result.Count != 2 || result.PromptTokens < MaxBatchBytes/4 {
		t.Fatal(result)
	}
	var out struct {
		Data []struct {
			Embedding string
			Index     int
		}
		Model string
	}
	b, _ := json.Marshal(result.Output("demo", false))
	if json.Unmarshal(b, &out) != nil || out.Model != "demo" || len(out.Data) != 2 || out.Data[1].Index != 1 {
		t.Fatal("batch order")
	}
	raw, err := base64.StdEncoding.DecodeString(out.Data[0].Embedding)
	if err != nil || len(raw) != 128 || raw[0] != 0 || raw[1] != 0 || raw[2] != 128 || raw[3] != 63 || strings.Trim(string(raw[4:]), "\x00") != "" {
		t.Fatal("expected a little-endian unit vector")
	}
	for _, input := range []any{"", " ", []any{}, []any{1}, []any{nil}, []any{"a", ""}, first + "a", []any{first, first, "a"}, make([]any, MaxEmbeddingBatch+1), false} {
		if _, ok := DecodeEmbeddings(map[string]any{"model": "demo", "input": input}, false); ok {
			t.Fatal("invalid input accepted")
		}
	}
	for _, tc := range []struct {
		k      string
		v      any
		ollama bool
	}{
		{"model", "", false}, {"model", " demo", true}, {"dimensions", float64(31), false}, {"dimensions", "32", true},
		{"stream", false, false}, {"encoding_format", "text", false}, {"encoding_format", "float", true}, {"options", map[string]any{"x": 1}, true},
		{"truncate", true, false}, {"keep_alive", "0", true}, {"tools", []any{}, false}, {"user", "ignored", false}, {"base_url", "https://fixture.invalid", false},
	} {
		f := map[string]any{"model": "demo", "input": "sample"}
		f[tc.k] = tc.v
		if _, valid := DecodeEmbeddings(f, tc.ollama); valid {
			t.Fatal("unsupported field accepted", tc.k)
		}
	}
}
