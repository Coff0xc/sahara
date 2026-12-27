package publicai

import (
	"context"
	"crypto/sha256"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestOfficialSDKCompatibility is the judge for the "OpenAI compatible" claim.
// It runs the official Python and Node SDKs against the synthetic adapter. It
// skips when a SDK is not installed, and skips are reported, not counted green.
func TestOfficialSDKCompatibility(t *testing.T) {
	if pin := os.Getenv("SAHARA_CLIENTCHECK_SHA256"); pin != "" {
		t.Logf("sahara-client-v1 pin-check=%x target=%s/%s go=%s", sha256.Sum256([]byte(pin)), runtime.GOOS, runtime.GOARCH, runtime.Version())
	}
	key := "sk-sahara-" + strings.Repeat("9a", 32)
	cfg := DefaultConfig()
	cfg.Model = "northstar-assistant-v1"
	cfg.LatencyMedian = 0
	server, _, _ := fixture(t, cfg, key)
	http := httptest.NewServer(server.Handler())
	defer http.Close()
	base := http.URL + "/v1"

	pythonScript := `
import os
import openai
from openai import OpenAI
client = OpenAI(base_url=os.environ["BASE"], api_key=os.environ["KEY"])
models = client.models.list()
assert models.data and models.data[0].id == "northstar-assistant-v1", models
detail = client.models.retrieve(models.data[0].id)
assert detail.id == models.data[0].id and detail.created == models.data[0].created
reply = client.chat.completions.create(model="northstar-assistant-v1", messages=[{"role":"user","content":"hello"}])
assert reply.choices[0].message.content, reply
assert reply.usage.total_tokens == reply.usage.prompt_tokens + reply.usage.completion_tokens
stream = client.chat.completions.create(model="northstar-assistant-v1", messages=[{"role":"user","content":"stream"}], stream=True)
chunks = list(stream)
assert chunks, "stream returned no chunks"
last = chunks[-1]
assert last.id.startswith("chatcmpl-") and last.object == "chat.completion.chunk", last
assert last.model == "northstar-assistant-v1" and last.choices == [], last
assert last.usage is not None, last
assert last.usage.prompt_tokens > 0 and last.usage.completion_tokens > 0, last.usage
assert last.usage.total_tokens == last.usage.prompt_tokens + last.usage.completion_tokens, last.usage
responses = client.responses.create(model="northstar-assistant-v1", input="hello")
assert responses.output and responses.output[0].content[0].text, responses
with client.responses.stream(model="northstar-assistant-v1", input="hello") as stream:
    events = list(stream)
    final = stream.get_final_response()
assert events[0].type == "response.created" and events[-1].type == "response.completed"
assert final.output_text == responses.output_text and final.status == "completed"
assert final.usage.total_tokens == final.usage.input_tokens + final.usage.output_tokens
batch = client.embeddings.create(model=models.data[0].id,input=["demo one","demo two"],dimensions=32)
assert len(batch.data)==2 and batch.data[1].index==1 and batch.data[0].embedding==[1.0]+[0.0]*31
assert batch.usage.prompt_tokens==batch.usage.total_tokens>0
plain = client.embeddings.create(model=models.data[0].id,input="other demo",encoding_format="float")
assert batch.data[1].embedding==plain.data[0].embedding
print("PY_OK openai=" + openai.__version__)
`
	t.Run("Python", func(t *testing.T) {
		python := exec.Command("python", "-c", pythonSDKProbe)
		if out, err := python.CombinedOutput(); err != nil {
			t.Skipf("python openai SDK unavailable: %v %s", err, out)
		}
		run(t, "python", []string{"-c", pythonScript}, base, key, "")
	})

	t.Run("Node", func(t *testing.T) {
		nodeModules := nodeModuleDir(t)
		if nodeModules == "" {
			t.Skip("node openai SDK unavailable; install with npm install openai or set PUBLICAI_NODE_MODULES")
		}
		nodeScript := `
const path = require("node:path");
const packageDir = path.join(process.env.NODE_PATH, "openai");
const OpenAI = require(packageDir);
(async () => {
  const client = new OpenAI({ baseURL: process.env.BASE, apiKey: process.env.KEY });
  const models = await client.models.list();
  if (!models.data || models.data[0].id !== "northstar-assistant-v1") throw new Error("models");
  const detail = await client.models.retrieve(models.data[0].id);
  if (detail.id !== models.data[0].id || detail.created !== models.data[0].created) throw new Error("model detail");
  const reply = await client.chat.completions.create({ model: "northstar-assistant-v1", messages: [{ role: "user", content: "hello" }] });
  if (!reply.choices[0].message.content) throw new Error("chat");
  if (reply.usage.total_tokens !== reply.usage.prompt_tokens + reply.usage.completion_tokens) throw new Error("usage");
  const stream = await client.chat.completions.create({ model: "northstar-assistant-v1", messages: [{ role: "user", content: "stream" }], stream: true });
  let last;
  for await (const chunk of stream) last = chunk;
  if (!last) throw new Error("stream returned no chunks");
  if (!last.id.startsWith("chatcmpl-") || last.object !== "chat.completion.chunk" || last.model !== "northstar-assistant-v1") throw new Error("stream final chunk metadata");
  if (!Array.isArray(last.choices) || last.choices.length !== 0) throw new Error("stream final chunk choices");
  if (!last.usage || last.usage.prompt_tokens <= 0 || last.usage.completion_tokens <= 0) throw new Error("stream final chunk usage");
  if (last.usage.total_tokens !== last.usage.prompt_tokens + last.usage.completion_tokens) throw new Error("stream final chunk token total");
  const resp = await client.responses.create({ model: "northstar-assistant-v1", input: "hello" });
  if (!resp.output || !resp.output[0].content[0].text) throw new Error("responses");
  const events = await client.responses.create({ model: "northstar-assistant-v1", input: "hello", stream: true });
  let terminal;
  for await (const event of events) terminal = event;
  if (terminal?.type !== "response.completed" || terminal.response.output[0].content[0].text !== resp.output[0].content[0].text) throw new Error("response stream");
  const vectors=await client.embeddings.create({model:"northstar-assistant-v1",input:["demo one","demo two"]});
  if(vectors.data.length!==2||vectors.data[1].index!==1||vectors.data[0].embedding.length!==32||vectors.data[0].embedding[0]!==1||vectors.usage.total_tokens!==vectors.usage.prompt_tokens)throw new Error("embedding batch");
  console.log("NODE_OK openai=" + require(path.join(packageDir, "package.json")).version);
})().catch((err) => { console.error(err); process.exit(1); });
`
		run(t, "node", []string{"-e", nodeScript}, base, key, nodeModules)
	})
}

const pythonSDKProbe = "import openai; print(openai.__version__)"

func nodeModuleDir(t *testing.T) string {
	t.Helper()
	candidates := []string{os.Getenv("PUBLICAI_NODE_MODULES"), "/tmp/sdk-node/node_modules"}
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(cwd, "node_modules"))
	}
	for _, dir := range candidates {
		if dir == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, "openai", "package.json")); err == nil {
			absolute, err := filepath.Abs(dir)
			if err != nil {
				t.Fatal(err)
			}
			return absolute
		}
	}
	t.Log("node openai SDK unavailable; Node leg skipped. Install with: npm install openai")
	return ""
}

func run(t *testing.T, name string, args []string, base, key, nodeModules string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, name, args...)
	command.Env = append(os.Environ(), "BASE="+base, "KEY="+key, "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
	if nodeModules != "" {
		command.Env = append(command.Env, "NODE_PATH="+nodeModules)
	}
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("%s SDK failed: %v\n%s", name, err, output)
	}
	t.Logf("%s SDK: %s", name, strings.TrimSpace(string(output)))
}

func TestLatencySynthesisIsRecorded(t *testing.T) {
	key := "sk-sahara-" + strings.Repeat("ab", 32)
	cfg := DefaultConfig()
	cfg.LatencyMedian = 40 * time.Millisecond
	cfg.LatencySigma = 0
	cfg.LatencyMax = time.Second
	server, sink, _ := fixture(t, cfg, key)
	start := time.Now()
	response := post(t, server, "/v1/chat/completions", key, map[string]any{
		"model": "northstar-assistant-v1", "messages": []any{map[string]any{"role": "user", "content": "hi"}},
	}, "203.0.113.20:1234")
	elapsed := time.Since(start)
	if response.Code != 200 {
		t.Fatalf("status %d", response.Code)
	}
	if elapsed < 30*time.Millisecond {
		t.Fatalf("configured latency not applied: %v", elapsed)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	found := false
	for _, observation := range sink.observations {
		opened, err := decodeEvidence(server.Runtime, observation.Evidence)
		if err != nil {
			continue
		}
		if strings.Contains(opened, "latency_ms=40") {
			found = true
		}
	}
	if !found {
		t.Fatalf("latency was not recorded in evidence")
	}
}
