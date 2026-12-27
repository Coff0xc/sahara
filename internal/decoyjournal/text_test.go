package decoyjournal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/aidecoy"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/google/uuid"
)

// A golden pre-API record verifies canonical bytes and the original content
// digest. An apparently compatible decode alone would miss retry conflicts.
func TestJournalHistoricalCanonicalText(t *testing.T) {
	j, path, key := fixture(t, 12)
	const historical = `{"event_id":"642f0cfa-68de-4812-af8e-9c265b0d4008","scenario_id":"atlas","scenario_revision":2,"placement_id":"ops-config","credential_id":"cred-12ab","operation":"inference_requested","outcome":"accepted","request_model":"atlas-small","message_count":1,"tool_count":0,"tool_call_count":0,"stream":false,"peer_ip":"192.0.2.50","raw_request_sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","occurred_at":"2025-01-01T00:00:00Z"}`
	var old aidecoy.Event
	if err := json.Unmarshal([]byte(historical), &old); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(historical))
	_, plain, hash, err := normalize(old)
	if err != nil || !bytes.Equal(plain, []byte(historical)) || hash != hex.EncodeToString(digest[:]) {
		t.Fatal("historical digest changed", err)
	}
	ctx := t.Context()
	for range 2 {
		if err := j.Record(ctx, old); err != nil {
			t.Fatal(err)
		}
	}
	newEvent := old
	newEvent.API = aidecoy.ResponsesAPI
	if err := j.Record(ctx, newEvent); !errors.Is(err, ErrConflict) {
		t.Fatal("conflicting ID", err)
	}
	newEvent.EventID = uuid.NewString()
	if err := j.Record(ctx, newEvent); err != nil {
		t.Fatal(err)
	}
	for _, edit := range []func(*aidecoy.Event){
		func(e *aidecoy.Event) { e.API = "unrecognized" },
		func(e *aidecoy.Event) { e.Excerpt = "private text" },
		func(e *aidecoy.Event) { e.UserAgent = "private agent" },
		func(e *aidecoy.Event) { e.MessageCount = 0 },
		func(e *aidecoy.Event) { e.ToolCount = 1 },
		func(e *aidecoy.Event) { e.Operation = "credential_validated" },
		func(e *aidecoy.Event) { e.Outcome = "model_not_found" },
		func(e *aidecoy.Event) { e.API = aidecoy.EmbeddingsAPI; e.Stream = true },
		func(e *aidecoy.Event) { e.API = aidecoy.EmbeddingsAPI; e.MessageCount = 17 },
	} {
		e := newEvent
		e.EventID = uuid.NewString()
		edit(&e)
		if err := j.Record(ctx, e); !errors.Is(err, ErrInvalidEvent) {
			t.Fatal("invalid record accepted", err)
		}
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := ReadOnly(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if count, err := restored.Verify(ctx); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	got, err := restored.Get(ctx, old.EventID)
	if err != nil || got != old {
		t.Fatal("cannot read historical event", err)
	}
}

func TestAIDecoyOfficialTextSDK(t *testing.T) {
	if pin := os.Getenv("SAHARA_CLIENTCHECK_SHA256"); pin != "" {
		t.Logf("sahara-client-v1 pin-check=%x target=%s/%s go=%s", sha256.Sum256([]byte(pin)), runtime.GOOS, runtime.GOARCH, runtime.Version())
	}
	j, path, key := fixture(t, 12)
	now := time.Now().UTC()
	spec := scenario.Spec{SchemaVersion: 1, ID: "demo", Revision: 1, ProjectName: "Demo", BaseURL: "https://api.example.test/v1", ModelID: "demo-model",
		Roles:      []scenario.Role{{ID: "web", Kind: "web", ConnectsTo: []string{"api"}}, {ID: "api", Kind: "ai"}},
		Placements: []scenario.Placement{{ID: "web-config", RoleID: "web", Path: "/app/.env", ExpiresAt: now.Add(time.Hour)}}}
	b, err := scenario.Generate(spec, now)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := aidecoy.NewRegistry(spec, b.Credentials)
	if err != nil {
		t.Fatal(err)
	}
	token := ""
	for _, item := range b.Artifacts {
		for line := range strings.SplitSeq(item.Content, "\n") {
			if k, found := strings.CutPrefix(line, "OPENAI_API_KEY="); found {
				token = k
			}
		}
	}
	if !scenario.ValidSyntheticKey(token) {
		t.Fatal("missing synthetic identity")
	}
	h, err := aidecoy.NewHandler(aidecoy.Config{Scenario: spec, Credentials: reg, Recorder: j, ExcerptBytes: aidecoy.MaxExcerptBytes})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(h)
	defer server.Close()
	clients := 0
	for _, sdk := range []string{"python", "node"} {
		t.Run(sdk, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
			defer cancel()
			var command *exec.Cmd
			if sdk == "python" {
				if err := exec.CommandContext(ctx, "python", "-I", "-B", "-c", "import openai").Run(); err != nil {
					t.Skip("local Python openai not installed")
				}
				command = exec.CommandContext(ctx, "python", "-I", "-B", "-c", `
import os, openai
from openai import OpenAI
c=OpenAI(base_url=os.environ["BASE"],api_key=os.environ["KEY"],max_retries=0)
kwargs=dict(model="demo-model",input=[{"role":"user","content":[{"type":"input_text","text":"never-log-text"}]}],store=False)
resp=c.responses.create(**kwargs)
assert resp.output_text and "never-log" not in resp.output_text
with c.responses.stream(**kwargs) as s:
    events=list(s)
    final=s.get_final_response()
assert final.output_text==resp.output_text and final.status=="completed" and final.usage==resp.usage
assert events[0].type=="response.created" and events[-1].type=="response.completed"
v=c.embeddings.create(model="demo-model",input=["never-log-a","never-log-b"],dimensions=32)
f=c.embeddings.create(model="demo-model",input="never-log-c",encoding_format="float")
assert v.data[1].embedding==f.data[0].embedding==[1.0]+[0.0]*31
print("OpenAI Python",openai.__version__)
`)
			} else {
				root := os.Getenv("PUBLICAI_NODE_MODULES")
				if !filepath.IsAbs(root) {
					t.Skip("set PUBLICAI_NODE_MODULES to the installed local SDK directory")
				}
				command = exec.CommandContext(ctx, "node", "-e", `
const assert=require("node:assert/strict"), path=require("node:path");
const pkg=path.join(process.env.PUBLICAI_NODE_MODULES,"openai");
const {OpenAI}=require(pkg);
(async()=>{
 const c=new OpenAI({baseURL:process.env.BASE,apiKey:process.env.KEY,maxRetries:0});
 const args={model:"demo-model",input:"never-log-text",store:false};
 const normal=await c.responses.create(args);
 const stream=await c.responses.create({...args,stream:true});
 let last;
 for await(const event of stream)last=event;
 assert.equal(last.type,"response.completed");
 assert.equal(last.response.output[0].content[0].text,normal.output[0].content[0].text);
 const v=await c.embeddings.create({model:args.model,input:["never-log-a","never-log-b"]});
 const f=await c.embeddings.create({model:args.model,input:"never-log-c",encoding_format:"float"});
 assert.equal(v.data.length,2);
 assert.equal(v.data[1].embedding.length,32);
 assert.deepEqual(Array.from(v.data[1].embedding),f.data[0].embedding);
 console.log("OpenAI Node",require(path.join(pkg,"package.json")).version);
})().catch(e=>{console.error(e.name);process.exitCode=1});
`)
			}
			home := t.TempDir()
			command.Env = append(os.Environ(), "BASE="+server.URL+"/v1", "KEY="+token, "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost", "HOME="+home, "USERPROFILE="+home)
			out, err := command.CombinedOutput()
			if err != nil {
				t.Fatalf("%s: %v %s", sdk, err, strings.ReplaceAll(string(out), token, "[synthetic]"))
			}
			t.Log(strings.TrimSpace(string(out)))
			clients++
		})
	}
	if clients == 0 {
		t.Skip("no local official clients")
	}
	if n, err := j.Verify(t.Context()); err != nil || n != 4*clients {
		t.Fatal(n, err)
	}
	list, err := j.List(t.Context(), 12)
	if err != nil {
		t.Fatal(err)
	}
	types := map[string]int{}
	for _, e := range list {
		types[e.API]++
		buf, _ := json.Marshal(e)
		if e.Excerpt != "" || e.UserAgent != "" || e.CredentialID != b.Credentials[0].ID || strings.Contains(string(buf), "never-log") || strings.Contains(string(buf), token) {
			t.Fatal("unexpected retained data")
		}
	}
	if types[aidecoy.ResponsesAPI] != 2*clients || types[aidecoy.EmbeddingsAPI] != 2*clients {
		t.Fatal(types)
	}
	// Real durable failure must not emit any synthetic output.
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{"responses", "embeddings"} {
		r := httptest.NewRequest("POST", "/v1/"+endpoint, strings.NewReader(`{"model":"demo-model","input":"never-log-text"}`))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "recording_unavailable") {
			t.Fatal(w.Code)
		}
	}
	restored, err := ReadOnly(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if n, err := restored.Verify(t.Context()); err != nil || n != 4*clients {
		t.Fatal(n, err)
	}
}
