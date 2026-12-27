package publicai

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const localOllamaPeer = "127.0.0.1:3892"
const ollamaTestKey = "sk-sahara-synthetic-ollama-fixture"

func ollamaConfig() Config {
	c := DefaultConfig()
	c.EnableOllama = true
	return c
}

func ollamaRequest(s *Server, method, path, body, key string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = localOllamaPeer
	req.Host = "127.0.0.1:9084"
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for _, h := range headers {
		req.Header.Set(h, "127.0.0.1")
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	return w
}

func TestOllamaRequiresOptInAndLoopback(t *testing.T) {
	disabled, _, _ := fixture(t, DefaultConfig(), ollamaTestKey)
	enabled, _, _ := fixture(t, ollamaConfig(), ollamaTestKey)
	for _, path := range []string{"/api/version", "/api/tags", "/api/ps", "/api/show", "/api/generate", "/api/chat", "/api/embed", "/_publicai/ollama"} {
		for _, w := range []*httptest.ResponseRecorder{
			ollamaRequest(disabled, "GET", path, "", ollamaTestKey),
			ollamaRequest(enabled, "GET", path, "", ollamaTestKey, "X-Forwarded-For"),
			ollamaRequest(enabled, "GET", path, "", ollamaTestKey, "Origin"),
			ollamaRequest(enabled, "GET", path, "", ollamaTestKey, "Via"),
			ollamaRequest(enabled, "GET", path+"?extra=1", "", ollamaTestKey),
			post(t, enabled, "http://127.0.0.1"+path, ollamaTestKey, map[string]string{}, "192.0.2.2:1234"),
		} {
			if w.Code != 404 || strings.Contains(w.Body.String(), defaultModel) {
				t.Fatalf("%s exposed %d", path, w.Code)
			}
		}
	}
	for _, tc := range []struct {
		host, address, peer string
		code                int
	}{
		{"127.0.0.1", "127.0.0.1", localOllamaPeer, 200},
		{"[::1]:9084", "::1", "[::1]:4321", 200},
		{"localhost:9084", "127.0.0.1", localOllamaPeer, 200},
		{"proxy.invalid:9084", "127.0.0.1", localOllamaPeer, 404},
		{"127.0.0.1", "192.0.2.10", localOllamaPeer, 404},
		{"127.0.0.1", "127.0.0.1", "192.0.2.10:4567", 404},
	} {
		ctx := context.WithValue(t.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP(tc.address)})
		req := httptest.NewRequestWithContext(ctx, "GET", "/_publicai/ollama", nil)
		req.Host, req.RemoteAddr = tc.host, tc.peer
		w := httptest.NewRecorder()
		enabled.Handler().ServeHTTP(w, req)
		if w.Code != tc.code {
			t.Fatal(tc, w.Code)
		}
	}
	for _, path := range []string{"/api/pull", "/api/push", "/api/copy", "/api/delete", "/api/create", "/api/blobs/a", "/api/embeddings", "/api/unknown"} {
		if w := ollamaRequest(enabled, "POST", path, "{}", ollamaTestKey); w.Code != 404 {
			t.Fatal(path, w.Code)
		}
	}
	if w := ollamaRequest(enabled, "GET", "/api/version", "", ""); w.Code != 401 || !strings.Contains(w.Body.String(), `"error":"invalid_api_key"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := ollamaRequest(enabled, "GET", "/api/chat", "", ollamaTestKey); w.Code != 405 || w.Header().Get("Allow") != "POST" {
		t.Fatal(w.Code)
	}
}

func TestOllamaTextAndEvidence(t *testing.T) {
	s, sink, rt := fixture(t, ollamaConfig(), ollamaTestKey)
	const marker = "private-synthetic-input"
	type reply struct {
		Response   string
		Message    struct{ Role, Content string }
		Model      string
		Done       bool
		Prompt     int    `json:"prompt_eval_count"`
		Completion int    `json:"eval_count"`
		Reason     string `json:"done_reason"`
	}
	for _, path := range []string{"/api/chat", "/api/generate"} {
		body := map[string]any{"model": defaultModel + ":latest"}
		if path == "/api/chat" {
			body["messages"] = []map[string]string{{"role": "user", "content": marker}}
		} else {
			body["prompt"] = marker
		}
		w := post(t, s, "http://127.0.0.1"+path, ollamaTestKey, body, localOllamaPeer)
		if w.Code != 200 || w.Header().Get("Content-Type") != "application/x-ndjson" || !w.Flushed || !strings.HasSuffix(w.Body.String(), "\n") {
			t.Fatal(w.Code, w.Body.String())
		}
		lines := strings.Split(strings.TrimSuffix(w.Body.String(), "\n"), "\n")
		if len(lines) < 2 || strings.Contains(w.Body.String(), marker) {
			t.Fatal("invalid streaming response")
		}
		var output string
		var stream reply
		for i, line := range lines {
			stream = reply{}
			if json.Unmarshal([]byte(line), &stream) != nil || stream.Model != defaultModel || stream.Done != (i == len(lines)-1) {
				t.Fatal("invalid NDJSON frame")
			}
			if path == "/api/chat" && stream.Message.Role != "assistant" {
				t.Fatal("wrong role")
			}
			output += stream.Message.Content + stream.Response
		}
		body["stream"] = false
		plain := post(t, s, "http://127.0.0.1"+path, ollamaTestKey, body, localOllamaPeer)
		var data reply
		if json.Unmarshal(plain.Body.Bytes(), &data) != nil || !data.Done || data.Reason != "stop" || data.Prompt == 0 || data.Completion == 0 ||
			data.Prompt != stream.Prompt || data.Completion != stream.Completion || output == "" || data.Message.Content+data.Response != output {
			t.Fatal("JSON and NDJSON disagree")
		}
	}
	if w := ollamaRequest(s, "POST", "/api/show", `{"model":"private-synthetic-input"}`, ollamaTestKey); w.Code != 404 || strings.Contains(w.Body.String(), marker) {
		t.Fatal(w.Code)
	}
	if w := ollamaRequest(s, "GET", "/api/tags", "", ollamaTestKey); w.Code != 200 {
		t.Fatal(w.Code)
	}
	var counters map[string]any
	w := ollamaRequest(s, "GET", "/_publicai/ollama", "", "")
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &counters) != nil || counters["catalog_requests"] != float64(2) || counters["inference_requests"] != float64(4) ||
		counters["streams_completed"] != float64(2) || counters["errors"] != float64(1) || len(counters) != 8 || counters["policy_paused"] != false || counters["control_fresh"] != true {
		t.Fatal(w.Body.String())
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.observations) != 6 {
		t.Fatal(len(sink.observations))
	}
	for i, o := range sink.observations {
		content, err := decodeEvidence(rt, o.Evidence)
		if err != nil || o.Target != "ai_api" || strings.Contains(content, marker) || strings.Contains(content, ollamaTestKey) ||
			!strings.Contains(content, "/api/") || (o.Method == "GET") != (i == 5) {
			t.Fatal("unexpected retained evidence", i, err)
		}
	}
}

func TestOllamaSharesQuotaAndFailsBeforeStreaming(t *testing.T) {
	cfg := ollamaConfig()
	cfg.ModelListPerMin, cfg.KeyDailyCalls = 2, 1
	s, _, rt := fixture(t, cfg, ollamaTestKey)
	if w := ollamaRequest(s, "GET", "/api/tags", "", ollamaTestKey); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := ollamaRequest(s, "POST", "/api/show", `{"name":"northstar-assistant-v1"}`, ollamaTestKey); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := ollamaRequest(s, "GET", "/v1/models", "", ollamaTestKey); w.Code != 429 {
		t.Fatal("catalog limit bypass", w.Code)
	}
	input := map[string]any{"prompt": "fixture", "model": defaultModel}
	orig := rt.Config.EvidenceKey
	rt.Config.EvidenceKey = "invalid"
	if w := post(t, s, "http://127.0.0.1/api/generate", ollamaTestKey, input, localOllamaPeer); w.Code != 503 || !strings.Contains(w.Body.String(), "recording_unavailable") || strings.Contains(w.Body.String(), "done") {
		t.Fatal(w.Code, w.Body.String())
	}
	rt.Config.EvidenceKey = orig
	if _, err := s.budget.db.Exec("PRAGMA query_only=ON"); err != nil {
		t.Fatal(err)
	}
	if w := post(t, s, "http://127.0.0.1/api/generate", ollamaTestKey, input, localOllamaPeer); w.Code != 503 || !strings.Contains(w.Body.String(), "budget_unavailable") {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err := s.budget.db.Exec("PRAGMA query_only=OFF"); err != nil {
		t.Fatal(err)
	}
	if w := post(t, s, "http://127.0.0.1/api/generate", ollamaTestKey, input, localOllamaPeer); w.Code != 200 {
		t.Fatal("lost refund", w.Code)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := New(rt, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if w := post(t, next, "/v1/responses", ollamaTestKey, map[string]any{"input": "fixture"}, localOllamaPeer); w.Code != 429 {
		t.Fatal("shared daily budget bypass", w.Code)
	}
}

func TestOllamaRejectsUnimplementedInput(t *testing.T) {
	s, _, _ := fixture(t, ollamaConfig(), ollamaTestKey)
	for _, tc := range []struct{ path, raw string }{
		{"show", `{"model":"one","name":"two"}`},
		{"show", `{"model":"one","another":1}`},
		{"generate", `{"prompt":"test"}`},
		{"generate", `{"model":"a","model":"b","prompt":"test"}`},
		{"generate", `{"model":"a","stream":"true","prompt":"test"}`},
		{"generate", `{"model":"a","keep_alive":0}`},
		{"generate", `{"model":"a","prompt":"test","images":["unsupported"]}`},
		{"chat", `{"model":"a","messages":[]}`},
		{"chat", `{"model":"a","messages":[{"role":"user","content":"test"}],"tools":[{}]}`},
		{"chat", `{"model":"a","messages":[{"role":"tool","content":"test"}]}`},
	} {
		if w := ollamaRequest(s, "POST", "/api/"+tc.path, tc.raw, ollamaTestKey); w.Code != 400 || strings.Contains(w.Body.String(), "done") {
			t.Fatal(tc.path, w.Code, w.Body.String())
		}
	}
}

func TestOllamaCatalogRecordingRequired(t *testing.T) {
	s, _, rt := fixture(t, ollamaConfig(), ollamaTestKey)
	rt.Config.EvidenceKey = "invalid"
	for _, path := range []string{"/api/version", "/api/tags", "/api/ps", "/api/show"} {
		method, body := "GET", ""
		if path == "/api/show" {
			method, body = "POST", `{"model":"northstar-assistant-v1","verbose":true}`
		}
		w := ollamaRequest(s, method, path, body, ollamaTestKey)
		if w.Code != 503 || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), "recording_unavailable") ||
			strings.Contains(w.Body.String(), defaultModel) {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	if w := ollamaRequest(s, "GET", "/api/tags", "", ""); w.Code != 401 {
		t.Fatal("disclosed recording state", w.Code)
	}
	if s.ollama.errors.Load() != 5 || s.failedStorage.Load() != 5 {
		t.Fatal("missing failures")
	}
}

func TestOllamaInferenceWindow(t *testing.T) {
	cfg := ollamaConfig()
	cfg.RequestsPerMinute = 1
	s, _, _ := fixture(t, cfg, ollamaTestKey)
	if w := post(t, s, "/v1/responses", ollamaTestKey, map[string]any{"input": "synthetic"}, localOllamaPeer); w.Code != 200 {
		t.Fatal(w.Code)
	}
	w := ollamaRequest(s, "POST", "/api/generate", `{"model":"northstar-assistant-v1","prompt":"synthetic"}`, ollamaTestKey)
	if w.Code != 429 || w.Header().Get("Retry-After") != "60" || !strings.Contains(w.Body.String(), "rate_limit_exceeded") || s.ollama.started.Load() != 0 {
		t.Fatal("bypassed OpenAI window", w.Code)
	}
}

func TestOllamaPausedPolicyAndInvalidIdentity(t *testing.T) {
	s, sink, rt := fixture(t, ollamaConfig(), ollamaTestKey)
	cred := &rt.Credentials[0]
	before := time.Now().Add(-time.Second)
	cred.ExpiresAt = before
	if w := ollamaRequest(s, "GET", "/api/tags", "", ollamaTestKey); w.Code != 401 {
		t.Fatal("expired", w.Code)
	}
	cred.ExpiresAt, cred.RevokedAt = time.Now().Add(time.Hour), &before
	if w := ollamaRequest(s, "GET", "/api/tags", "", ollamaTestKey); w.Code != 401 {
		t.Fatal("revoked", w.Code)
	}
	cred.RevokedAt = nil
	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/v1/policy" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version":2,"mode":"paused"}`))
			return
		}
		sink.ServeHTTP(w, r)
	}))
	defer center.Close()
	rt.Config.ControlURL = center.URL
	if err := rt.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, w := range []*httptest.ResponseRecorder{
		ollamaRequest(s, "GET", "/api/tags", "", ollamaTestKey),
		ollamaRequest(s, "POST", "/api/generate", `{"model":"northstar-assistant-v1","prompt":"fixture"}`, ollamaTestKey),
	} {
		if w.Code != 503 || !strings.Contains(w.Body.String(), "policy_paused") || s.ollama.started.Load() != 0 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if w := ollamaRequest(s, "GET", "/_publicai/ollama", "", ""); !strings.Contains(w.Body.String(), `"policy_paused":true`) {
		t.Fatal("pause missing from status", w.Body.String())
	}
}

func TestOllamaInterruptions(t *testing.T) {
	for _, mode := range []string{"write-error", "cancel", "expiry"} {
		s, _, rt := fixture(t, ollamaConfig(), ollamaTestKey)
		ctx, cancel := context.WithCancel(t.Context())
		req := httptest.NewRequest("POST", "/api/chat", strings.NewReader(`{"model":"northstar-assistant-v1","messages":[{"role":"user","content":"fixture"}]}`)).WithContext(ctx)
		req.RemoteAddr = localOllamaPeer
		req.Host = "127.0.0.1:9084"
		req.Header.Set("Authorization", "Bearer "+ollamaTestKey)
		w := &interruptedStream{ResponseRecorder: httptest.NewRecorder()}
		switch mode {
		case "cancel":
			w.cancel = cancel
		case "expiry":
			w.cancel = func() { s.now = func() time.Time { return rt.Credentials[0].ExpiresAt } }
		}
		s.Handler().ServeHTTP(w, req)
		cancel()
		if w.writes != 1 || strings.Contains(w.Body.String(), `"done":true`) || s.ollama.interrupted.Load() != 1 || s.ollama.completed.Load() != 0 || s.acceptedCenter.Load() != 1 {
			t.Fatal("false completion after interruption", mode)
		}
	}
}

func TestOllamaOfficialClients(t *testing.T) {
	s, _, _ := fixture(t, ollamaConfig(), ollamaTestKey)
	server := httptest.NewServer(s.Handler())
	defer server.Close()
	off, _, _ := fixture(t, DefaultConfig(), ollamaTestKey)
	disabled := httptest.NewServer(off.Handler())
	defer disabled.Close()
	setup := func(t *testing.T, cmd *exec.Cmd) {
		t.Helper()
		home := t.TempDir()
		cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "OLLAMA_HOST="+server.URL,
			"OLLAMA_API_KEY=", "BASE="+server.URL, "OFF="+disabled.URL, "KEY="+ollamaTestKey, "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
		if path := os.Getenv("OLLAMA_PYTHONPATH"); path != "" {
			cmd.Env = append(cmd.Env, "PYTHONPATH="+path)
		}
	}
	runClient := func(t *testing.T, cmd *exec.Cmd) {
		t.Helper()
		setup(t, cmd)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("synthetic SDK: %v %s", err, out)
		} else {
			t.Log(strings.TrimSpace(string(out)))
		}
	}
	t.Run("Python", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		probe := exec.CommandContext(ctx, "python", "-B", "-c", "import importlib.util; assert importlib.util.find_spec('ollama')")
		setup(t, probe)
		if err := probe.Run(); err != nil {
			t.Skip("install ollama or set OLLAMA_PYTHONPATH")
		}
		runClient(t, exec.CommandContext(ctx, "python", "-B", "-c", `
import os, ollama, importlib.metadata
for host, expected in [(os.environ["OFF"], 404), (os.environ["BASE"], 401)]:
    try: ollama.Client(host=host, trust_env=False).list()
    except ollama.ResponseError as error: assert error.status_code == expected
    else: raise AssertionError("unexpected catalog access")
c = ollama.Client(host=os.environ["BASE"], headers={"Authorization":"Bearer "+os.environ["KEY"]}, trust_env=False)
models = c.list().models
assert len(models) == 1 and not c.ps().models
model = models[0].model
assert c.show(model).details.family == models[0].details.family
vectors=c.embed(model=model,input=["demo one","demo two"],dimensions=32)
assert vectors.prompt_eval_count>0 and len(vectors.embeddings)==2 and len(vectors.embeddings[0])==32 and vectors.embeddings[0]==vectors.embeddings[1]
for fn, args in [(c.generate, {"prompt":"fixture"}), (c.chat, {"messages":[{"role":"user","content":"fixture"}]})]:
    plain = fn(model=model, stream=False, **args)
    stream = list(fn(model=model, stream=True, **args))
    assert len(stream)>1 and stream[-1].done and plain.done
    assert stream[-1].eval_count == plain.eval_count and plain.prompt_eval_count>0
    def text(item): return item.message.content if "messages" in args else item.response
    assert text(plain) == "".join(text(i) for i in stream)
print("OK ollama-python", importlib.metadata.version("ollama"))
`))
	})
	t.Run("Node", func(t *testing.T) {
		dir := os.Getenv("OLLAMA_NODE_MODULES")
		if _, err := os.Stat(filepath.Join(dir, "ollama", "package.json")); dir == "" || err != nil {
			t.Skip("set OLLAMA_NODE_MODULES to official ollama package parent")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		runClient(t, exec.CommandContext(ctx, "node", "-e", `
const path=require("node:path"), assert=require("node:assert/strict");
const pkg=path.join(process.env.OLLAMA_NODE_MODULES,"ollama");
const {Ollama}=require(pkg);
(async()=>{
for (const [host, expected] of [[process.env.OFF,404],[process.env.BASE,401]]) {
 await assert.rejects(new Ollama({host}).list(), e => e.status_code===expected);
}
const client=new Ollama({host:process.env.BASE,headers:{Authorization:"Bearer "+process.env.KEY}});
assert.ok((await client.version()).version);
const list=(await client.list()).models;
assert.equal(list.length,1);
const model=list[0].model;
assert.equal((await client.show({model})).details.family,list[0].details.family);
assert.equal((await client.ps()).models.length,0);
const vectors=await client.embed({model,input:["demo one","demo two"]});
assert.equal(vectors.embeddings.length,2);
assert.equal(vectors.embeddings[0].length,32);
assert.deepEqual(vectors.embeddings[0],vectors.embeddings[1]);
for (const [method,args] of [["generate",{prompt:"fixture"}],["chat",{messages:[{role:"user",content:"fixture"}]}]]) {
 const plain=await client[method]({model,...args,stream:false});
 const stream=await client[method]({model,...args,stream:true});
 let out="",ended=0;
 for await(const item of stream) {out+=item.message?.content??item.response; if(item.done) ended++;}
 assert.equal(ended,1); assert.equal(out,plain.message?.content??plain.response);
}
console.log("OK ollama-js",require(path.join(pkg,"package.json")).version);
})().catch(e=>{console.error(e.message);process.exitCode=1});
`))
	})
}
