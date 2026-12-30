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
	"github.com/Coff0xc/sahara/internal/store"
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

func TestNarrativeReceiptFailureKeepsDurableFallback(t *testing.T) {
	f := newControlFixture(t)
	ctx := t.Context()
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
		}
		io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"message\":\"Service maintenance is in progress.\"}"}}],"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10}}`)
	}))
	defer provider.Close()
	f.server.Config.LLMURL, f.server.Config.LLMTimeout = provider.URL, time.Second
	f.server.Config.LLMDailyCalls, f.server.Config.LLMSessionCalls = 2, 1
	f.server.Broker = llm.New(f.server.Config, f.server.Store)
	if _, ok, err := f.server.Store.ChangePolicy(ctx, model.PolicyChange{ExpectedVersion: 1, Mode: "adaptive",
		SamplePercent: 100, TTLSeconds: 300}, "edge-01"); !ok || err != nil {
		t.Fatalf("fixture policy: %t %v", ok, err)
	}
	observation := func() model.Observation {
		id := uuid.New()
		return model.Observation{EventID: id, SensorID: "edge-01-http", SessionKey: strings.Repeat(strings.ReplaceAll(id.String(), "-", ""), 2),
			PeerRef: strings.Repeat("a", 24), Transport: "http", Target: "unknown", Method: "GET", Respond: true}
	}
	request := func(obs model.Observation) (model.Reply, string) {
		t.Helper()
		response := f.request(t, http.MethodPost, "/internal/v1/interact", f.node, obs)
		var reply model.Reply
		if err := json.Unmarshal(response.Body.Bytes(), &reply); response.Code != 200 || err != nil {
			t.Fatalf("fixture interaction: %d %v", response.Code, err)
		}
		return reply, response.Body.String()
	}
	// Simulate a local audit storage failure only at outcome settlement.
	// The reservation and ordinary deterministic reply storage still work.
	if _, err := f.server.Store.DB.ExecContext(ctx, `CREATE TRIGGER reject_narrative_outcome BEFORE INSERT ON audit
 WHEN NEW.action='model_call' BEGIN SELECT RAISE(ABORT,'fixture outcome unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	first := observation()
	reply, raw := request(first)
	if reply.Source == "llm" || strings.Contains(reply.Body, "Service maintenance is in progress.") || calls.Load() != 1 {
		t.Fatalf("unsettled provider output was adopted: source=%s calls=%d", reply.Source, calls.Load())
	}
	if cached, present, err := f.server.Store.CachedReply(ctx, first.EventID.String()); err != nil || !present || cached != reply {
		t.Fatalf("missing durable deterministic fallback: %t %v", present, err)
	}
	counters := f.server.Broker.Counters()
	if counters.Successes != 0 || counters.AuditFailures != 1 {
		t.Fatalf("unsettled response counted as success: %+v", counters)
	}
	checkReconciliation := func(reserved, closed, outcomes int64) {
		t.Helper()
		page, err := f.server.Store.AuditPage(ctx, store.AuditQuery{Action: "model_call", Limit: 10, ReconcileModelCalls: true})
		if err != nil || !page.Valid || page.ModelCalls == nil || !page.ModelCalls.Valid ||
			page.ModelCalls.ReservedCalls != reserved || page.ModelCalls.ClosedCalls != closed ||
			page.ModelCalls.AwaitingOutcome != 1 || int64(len(page.Items)) != outcomes ||
			page.ModelBudget == nil || int64(page.ModelBudget.CallsToday) != reserved {
			t.Fatalf("reservation and settlement no longer agree: %+v %v", page, err)
		}
	}
	checkReconciliation(1, 0, 0)
	if _, err := f.server.Store.DB.ExecContext(ctx, "DROP TRIGGER reject_narrative_outcome"); err != nil {
		t.Fatal(err)
	}
	if _, retry := request(first); retry != raw || calls.Load() != 1 {
		t.Fatal("cached fallback changed or spent another model call")
	}
	second, _ := request(observation())
	if second.Source != "llm" || calls.Load() != 2 || f.server.Broker.Counters().Successes != 1 {
		t.Fatalf("valid provider response did not resume after audit recovery: source=%s calls=%d", second.Source, calls.Load())
	}
	checkReconciliation(2, 1, 1)
	t.Log("actual loopback model: two reserved calls, one independently settled, one unadopted and awaiting outcome; retry replayed deterministic reply")
}
