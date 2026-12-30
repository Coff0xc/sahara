//go:build mcpsdk

package sensor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// The optional SDK test uses the installed Python SDK, never downloads
// packages and talks only to a synthetic server on loopback.
func TestMCPPythonSDK(t *testing.T) {
	fixture := newSensorFixture(t, true, 100)
	handler := fixture.runtime.Handler()
	var closed atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r)
		if r.Method == http.MethodDelete {
			closed.Add(1)
		}
	}))
	defer server.Close()
	python := "python3"
	if runtime.GOOS == "windows" {
		python = "python"
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", "-B", "-c", `
import asyncio, json, sys
from importlib.metadata import version
from mcp import Client

async def main(mode):
    async with Client(sys.argv[1], mode=mode) as client:
        assert client.protocol_version == "2025-11-25"
        tools = (await client.list_tools()).tools
        assert len(tools) == 16
        assert {t.name for t in tools if t.name.startswith("fulfillment_")} == {
            "fulfillment_" + action for action in (
                "list", "create", "update", "confirm", "cancel", "history",
                "dispatch", "receive", "return", "settle", "start", "complete",
            )
        }
        listing = await client.call_tool("fulfillment_list", {})
        assert not listing.is_error and listing.structured_content["items"]
        assert not (await client.call_tool("list_projects", {})).is_error
        resources = (await client.list_resources()).resources
        assert len(resources) == 2
        release = await client.read_resource(str(resources[0].uri))
        doc = json.loads(release.contents[0].text)
        assert doc["environment"] == "staging"
        checklist = await client.read_resource(doc["checklist"])
        assert doc["build"] in checklist.contents[0].text
        templates = (await client.list_resource_templates()).resource_templates
        assert len(templates) == 1
        record = await client.read_resource(doc["record"])
        assert json.loads(record.contents[0].text)["build"] == doc["build"]
        prompts = (await client.list_prompts()).prompts
        assert len(prompts) == 1
        review = await client.get_prompt(prompts[0].name, {"build": doc["build"]})
        assert review.messages[0].content.resource.text == record.contents[0].text
        assert "verification" in review.messages[1].content.text
        print("Python mcp", version("mcp"), "mode", mode, "protocol", client.protocol_version)

for mode in ("legacy", "auto"):
    asyncio.run(main(mode))
`, server.URL+"/mcp")
	cmd.Env = append(cmd.Environ(), "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
	result, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("SDK contract: %v\n%s", err, result)
	}
	t.Logf("%s", result)
	fixture.runtime.mcpSessions.mu.Lock()
	defer fixture.runtime.mcpSessions.mu.Unlock()
	if closed.Load() != 2 || len(fixture.runtime.mcpSessions.expires) != 0 {
		t.Fatal("client did not successfully terminate the session")
	}
}

// Both SDKs keep a default JSON client and an SSE-preferring client open
// against the same loopback runtime. No package installation at test time.
func TestMCPStreamSDK(t *testing.T) {
	fixture := newSensorFixture(t, true, 100)
	rt := fixture.runtime
	server := httptest.NewServer(rt.Handler())
	defer server.Close()
	endpoint := server.URL + "/mcp"
	run := func(t *testing.T, cmd *exec.Cmd) {
		t.Helper()
		before := rt.mcpSessions.metrics.completed.Load()
		home := t.TempDir()
		cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("SDK stream: %v\n%s", err, out)
		}
		t.Logf("%s", out)
		stats := rt.mcpSessions.status(rt.now().Unix())
		if stats["sessions"] != 0 || stats["reads_active"] != 0 || stats["streams_interrupted"] != 0 || stats["streams_completed"]-before != 6 {
			t.Fatalf("SDK streams or shutdown: %v", stats)
		}
	}
	t.Run("Python", func(t *testing.T) {
		python := "python3"
		if runtime.GOOS == "windows" {
			python = "python"
		}
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
		defer cancel()
		run(t, exec.CommandContext(ctx, python, "-I", "-B", "-c", `
import asyncio,json,sys,httpx2
from importlib.metadata import version
from mcp import Client
from mcp.client.streamable_http import streamable_http_client

async def main():
    ready = asyncio.Barrier(2)
    async def one(sse):
        seen = []
        async def prefer(req):
            if sse and req.method == "POST":
                req.headers["accept"] = "application/json;q=0.4, text/event-stream"
        async def count(resp):
            if resp.request.method == "POST" and resp.headers.get("content-type", "").startswith("text/event-stream"):
                seen.append(resp.status_code)
        async with httpx2.AsyncClient(trust_env=False, event_hooks={"request":[prefer],"response":[count]}) as h:
            async with Client(streamable_http_client(sys.argv[1],http_client=h),mode="legacy") as c:
                assert c.protocol_version == "2025-11-25"
                await ready.wait()
                await c.send_ping()
                listing = await c.list_resources()
                doc = json.loads((await c.read_resource(str(listing.resources[0].uri))).contents[0].text)
                assert len((await c.list_resource_templates()).resource_templates)==1
                prompt = (await c.list_prompts()).prompts[0].name
                result = await c.get_prompt(prompt, {"build":doc["build"]})
                assert "verification" in result.messages[1].content.text
        assert seen == ([200]*6 if sse else []), seen
    await asyncio.wait_for(asyncio.gather(one(False),one(True)),timeout=15)
    print("Python mcp",version("mcp"),"concurrent JSON and SSE")
asyncio.run(main())
`, endpoint))
	})
	t.Run("Node", func(t *testing.T) {
		modules := os.Getenv("MCP_NODE_MODULES")
		if modules == "" {
			t.Skip("set MCP_NODE_MODULES to the directory containing @modelcontextprotocol/sdk")
		}
		pkg := filepath.Join(modules, "@modelcontextprotocol", "sdk")
		if !filepath.IsAbs(pkg) {
			t.Fatal("MCP_NODE_MODULES requires an absolute path")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
		defer cancel()
		run(t, exec.CommandContext(ctx, "node", "-e", `
const path=require("node:path"), assert=require("node:assert/strict");
const pkg=process.argv[2], dir=path.join(pkg,"dist","cjs","client");
const {Client}=require(path.join(dir,"index.js"));
const {StreamableHTTPClientTransport}=require(path.join(dir,"streamableHttp.js"));
const url=new URL(process.argv[1]);
let both, count=0;
const ready=new Promise(resolve=>{both=resolve});
async function one(sse) {
  let seen=0, progress=0;
  const localFetch=async (u,init)=>{
    assert.equal(new URL(u).origin,url.origin);
    const headers=new Headers(init.headers);
    if (sse && init.method==="POST") headers.set("accept","application/json;q=0.7, text/event-stream");
    const r=await fetch(u,{...init,headers,redirect:"error"});
    if(init.method==="POST" && r.headers.get("content-type")?.startsWith("text/event-stream")) seen++;
    return r;
  };
  const transport=new StreamableHTTPClientTransport(url,{fetch:localFetch});
  const c=new Client({name:"fixture",version:"1"},{capabilities:{}});
  await c.connect(transport);
  try {
    if (++count===2) both();
    await ready;
    await c.ping();
    const listing=await c.listResources();
    const release=await c.readResource({uri:listing.resources[0].uri},{onprogress:p=>{progress=p.progress}});
    const doc=JSON.parse(release.contents[0].text);
    assert.equal((await c.listResourceTemplates()).resourceTemplates.length,1);
    const prompt=(await c.listPrompts()).prompts[0].name;
    const result=await c.getPrompt({name:prompt,arguments:{build:doc.build}});
    assert.match(result.messages[1].content.text,/verification/);
    assert.equal(progress,sse?1:0);
    assert.equal(seen,sse?6:0);
  } finally {
    await transport.terminateSession();
    await c.close();
  }
}
Promise.all([one(false),one(true)]).then(()=>console.log("Node SDK",require(path.join(pkg,"package.json")).version,"concurrent JSON and SSE")).catch(e=>{console.error(e.message);process.exitCode=1});
`, endpoint, pkg))
	})
}
