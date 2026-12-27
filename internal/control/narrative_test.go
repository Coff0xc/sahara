package control

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

func TestNarrativeConcurrencyAndDurableRetry(t *testing.T) {
	f := newControlFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var calls atomic.Int32
	broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
			io.WriteString(w, `{"choices":[{"message":{"content":"{\"message\":\"Service maintenance is in progress.\"}"}}]}`)
		case <-r.Context().Done():
		}
	}))
	defer broker.Close()
	f.server.Config.LLMURL = broker.URL
	f.server.Config.LLMTimeout = 3 * time.Second
	f.server.Broker = llm.New(f.server.Config, f.server.Store)
	policy := model.PolicyChange{ExpectedVersion: 1, Mode: "adaptive", SamplePercent: 100, TTLSeconds: 300}
	if _, ok, err := f.server.Store.ChangePolicy(ctx, policy, "edge-01"); !ok || err != nil {
		t.Fatalf("adaptive policy: %t %v", ok, err)
	}
	observation := func() model.Observation {
		id := uuid.New()
		return model.Observation{EventID: id, SensorID: "edge-01-http", SessionKey: strings.Repeat(strings.ReplaceAll(id.String(), "-", ""), 2), PeerRef: strings.Repeat("a", 24), Transport: "http", Target: "unknown", Method: "GET", Respond: true}
	}
	type outcome struct {
		response *httptest.ResponseRecorder
		reply    model.Reply
	}
	send := func(ctx context.Context, o model.Observation) <-chan outcome {
		ch := make(chan outcome, 1)
		go func() {
			raw, _ := json.Marshal(o)
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/internal/v1/interact", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+f.node)
			res := httptest.NewRecorder()
			f.server.Handler.ServeHTTP(res, req)
			var reply model.Reply
			_ = json.Unmarshal(res.Body.Bytes(), &reply)
			ch <- outcome{res, reply}
		}()
		return ch
	}
	await := func(ch <-chan outcome) outcome {
		t.Helper()
		select {
		case out := <-ch:
			return out
		case <-ctx.Done():
			t.Fatal("request did not complete")
			return outcome{}
		}
	}
	waitStart := func() {
		t.Helper()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("provider calls serialized across events")
		}
	}
	a, b, c := observation(), observation(), observation()
	first := send(ctx, a)
	waitStart()
	same := send(ctx, a)
	second := send(ctx, b)
	waitStart()
	overloaded := await(send(ctx, c))
	if overloaded.response.Code != 200 || overloaded.reply.Source == "llm" || overloaded.reply.SessionID == "" {
		t.Fatalf("overload: %d %+v", overloaded.response.Code, overloaded.reply)
	}
	if calls.Load() != 2 {
		t.Fatalf("provider admitted %d calls", calls.Load())
	}
	close(release)
	original, duplicate, independent := await(first), await(same), await(second)
	for _, result := range []outcome{original, duplicate, independent} {
		if result.response.Code != 200 || result.reply.Source != "llm" {
			t.Fatalf("narrative did not complete: %d %s", result.response.Code, result.response.Body.String())
		}
	}
	if original.response.Body.String() != duplicate.response.Body.String() {
		t.Fatal("duplicate observed a different reply")
	}
	retry := await(send(ctx, c))
	if retry.response.Body.String() != overloaded.response.Body.String() || calls.Load() != 2 {
		t.Fatal("retry did not replay the durable fallback")
	}
	checkCounters := func(expected ...string) {
		t.Helper()
		m := f.request(t, http.MethodGet, "/metrics", f.admin, nil)
		for _, line := range expected {
			if m.Code != 200 || !strings.Contains(m.Body.String(), line+"\n") {
				t.Fatal("missing counter", line, m.Code)
			}
		}
	}
	checkCounters(`sahara_narrative_results_total{outcome="accepted"} 2`,
		`sahara_narrative_results_total{outcome="skipped"} 1`, "sahara_storage_failures_total 0")
	hung := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	defer hung.Close()
	f.server.Config.LLMURL = hung.URL
	f.server.Config.LLMTimeout = 75 * time.Millisecond
	f.server.Broker = llm.New(f.server.Config, f.server.Store)
	d := observation()
	timedOut := await(send(ctx, d))
	if timedOut.response.Code != 200 || timedOut.reply.Source == "llm" {
		t.Fatalf("timeout failed to fall back: %d %+v", timedOut.response.Code, timedOut.reply)
	}
	if cached, found, err := f.server.Store.CachedReply(ctx, d.EventID.String()); err != nil || !found || cached.Body != timedOut.reply.Body {
		t.Fatal("timed out narrative did not persist fallback", err)
	}
	checkCounters(`sahara_narrative_results_total{outcome="failed"} 1`, "sahara_storage_failures_total 0")
	if _, err := f.server.Store.DB.Exec(`CREATE TRIGGER block_budget BEFORE INSERT ON budget
		BEGIN SELECT RAISE(ABORT,'fixture budget failure'); END`); err != nil {
		t.Fatal(err)
	}
	e := observation()
	prepFailed := await(send(ctx, e))
	if prepFailed.response.Code != 200 || prepFailed.reply.Source == "llm" {
		t.Fatal("preparation error must not block a durable fallback")
	}
	if retry := await(send(ctx, e)); retry.response.Body.String() != prepFailed.response.Body.String() {
		t.Fatal("retry after budget failure changed fallback")
	}
	checkCounters(`sahara_control_operation_failures_total{operation="storage"} 0`,
		`sahara_control_operation_failures_total{operation="narrative_preparation"} 1`,
		`sahara_narrative_results_total{outcome="failed"} 1`, "sahara_storage_failures_total 1")
}
