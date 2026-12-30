package aidecoy

import (
	"errors"
	"strings"
	"testing"
)

func TestOrderConversationAdapters(t *testing.T) {
	h, _, rec, _, keys := fixture(t)
	const turns = `[{"role":"user","content":"show pending orders"},{"role":"assistant","content":"private-marker"},{"role":"user","content":[{"type":"input_text","text":"only south"}]}]`
	for _, tc := range []struct{ path, body string }{
		{"/v1/chat/completions", `{"model":"model-1","stream":true,"messages":` + turns + `}`},
		{"/v1/responses", `{"model":"model-1","input":` + turns + `}`},
	} {
		w := request(h, "POST", tc.path, keys[0], tc.body)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "¥2717.00") || strings.Contains(w.Body.String(), "private-marker") {
			t.Fatal(w.Code, w.Body.String())
		}
		if event := rec.events[len(rec.events)-1]; event.MessageCount != 3 || event.Excerpt != "" {
			t.Fatal("unexpected recorded conversation")
		}
		rec.err = errors.New("unavailable")
		w = request(h, "POST", tc.path, keys[0], tc.body)
		if w.Code != 503 || w.Flushed || strings.Contains(w.Body.String(), "PO-") {
			t.Fatal("served orders before recording")
		}
		rec.err = nil
	}
	w := request(h, "POST", "/v1/responses", keys[0], `{"model":"model-1","input":"only south"}`)
	if !strings.Contains(w.Body.String(), syntheticReply) {
		t.Fatal("unexpected shared state", w.Body.String())
	}
}
