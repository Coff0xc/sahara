//go:build mcpsdk

package sensor

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// Exercise the SDK's own GET reader, reconnect, event cursor, callback and
// DELETE. No test transport replacement and no network outside loopback.
func TestMCPResourceFeedSDK(t *testing.T) {
	for _, language := range []string{"Python", "Node"} {
		t.Run(language, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 29*time.Second)
			defer cancel()
			rt := newSensorFixture(t, true, 100).runtime
			move := mcpTestClock(rt)
			server := httptest.NewServer(rt.Handler())
			defer server.Close()
			uri := server.URL + "/mcp"
			var cmd *exec.Cmd
			switch language {
			case "Python":
				python := "python3"
				if runtime.GOOS == "windows" {
					python = "python"
				}
				cmd = exec.CommandContext(ctx, python, "-I", "-B", "-c", pythonFeedSDK, uri)
			case "Node":
				modules := os.Getenv("MCP_NODE_MODULES")
				if modules == "" {
					t.Skip("set MCP_NODE_MODULES to the directory containing @modelcontextprotocol/sdk")
				}
				if !filepath.IsAbs(modules) {
					t.Fatal("MCP_NODE_MODULES requires an absolute path")
				}
				cmd = exec.CommandContext(ctx, "node", "-e", nodeFeedSDK, uri, filepath.Join(modules, "@modelcontextprotocol", "sdk"))
			}
			var phase atomic.Int32
			done := make(chan struct{})
			go func() {
				defer close(done)
				timer := time.NewTicker(20 * time.Millisecond)
				defer timer.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-timer.C:
						stats := rt.mcpSessions.status(rt.now().Unix())
						// Only advance the synthetic minute after the SDK has
						// resumed a real seven-second stream with its cursor.
						if phase.Load() == 0 && stats["subscriptions"] == 1 && stats["feeds_resumed"] >= 1 {
							move(time.Minute)
							phase.Store(1)
						} else if phase.Load() == 1 && stats["subscriptions"] == 0 && stats["feeds_active"] == 1 && stats["sessions"] == 1 {
							move(time.Minute)
							phase.Store(2)
							return
						}
					}
				}
			}()
			home := t.TempDir()
			cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
			out, err := cmd.CombinedOutput()
			cancel()
			<-done
			stats := rt.mcpSessions.status(rt.now().Unix())
			if err != nil || phase.Load() != 2 || stats["resource_updates_sent"] != 1 || stats["subscriptions"] != 0 || stats["feeds_active"] != 0 || stats["sessions"] != 0 || stats["feed_write_failures"] != 0 {
				t.Fatalf("SDK notification phase %d: %v, stats %v\n%s", phase.Load(), err, stats, out)
			}
			t.Logf("%s", out)
		})
	}
}

const pythonFeedSDK = `
import asyncio,json,sys,httpx2
from importlib.metadata import version
from mcp import Client,ResourceUpdatedNotification
from mcp.client.streamable_http import streamable_http_client

async def main():
    events = asyncio.Queue()
    async def handle(msg):
        if isinstance(msg,ResourceUpdatedNotification):
            events.put_nowait(str(msg.params.uri))
    async with httpx2.AsyncClient(trust_env=False) as h:
        async with Client(streamable_http_client(sys.argv[1],http_client=h),mode="legacy",message_handler=handle) as c:
            assert c.protocol_version == "2025-11-25"
            uri = str((await c.list_resources()).resources[0].uri)
            async def read():
                return json.loads((await c.read_resource(uri)).contents[0].text)
            old = await read()
            await c.subscribe_resource(uri)
            assert await asyncio.wait_for(events.get(),16)==uri
            new = await read()
            assert old["review_window_utc"]!=new["review_window_utc"] and old["build"]==new["build"]
            await c.unsubscribe_resource(uri)
            await asyncio.sleep(.75)
            assert events.empty()
            assert new["review_window_utc"]!=(await read())["review_window_utc"]
    print("Python mcp",version("mcp"),"cursor resume, update, read-back and unsubscribe")
asyncio.run(main())
`

const nodeFeedSDK = `
const path=require("node:path"),assert=require("node:assert/strict");
const pkg=process.argv[2], dir=path.join(pkg,"dist","cjs");
const {Client}=require(path.join(dir,"client","index.js"));
const {ResourceUpdatedNotificationSchema}=require(path.join(dir,"types.js"));
const {StreamableHTTPClientTransport}=require(path.join(dir,"client","streamableHttp.js"));
const url=new URL(process.argv[1]);
async function main(){
  const transport=new StreamableHTTPClientTransport(url,{fetch:(u,init)=>{
    assert.equal(new URL(u).origin,url.origin);
    return fetch(u,{...init,redirect:"error"});
  }});
  const c=new Client({name:"fixture",version:"1"},{capabilities:{}});
  let accept, timer;
  const events=[], changed=new Promise(resolve=>{accept=resolve});
  c.setNotificationHandler(ResourceUpdatedNotificationSchema, event=>{events.push(event.params.uri);accept();});
  await c.connect(transport);
  try {
    const uri=(await c.listResources()).resources[0].uri;
    const read=async()=>JSON.parse((await c.readResource({uri})).contents[0].text);
    const old=await read();
    await c.subscribeResource({uri});
    await Promise.race([changed,new Promise((_,reject)=>{timer=setTimeout(()=>reject(new Error("notification timeout")),16000)})]);
    const current=await read();
    assert.notEqual(current.review_window_utc,old.review_window_utc);
    assert.equal(current.build,old.build);
    await c.unsubscribeResource({uri});
    await new Promise(resolve=>setTimeout(resolve,750));
    assert.deepEqual(events,[uri]);
    assert.notEqual(current.review_window_utc,(await read()).review_window_utc);
  } finally {
    clearTimeout(timer);
    await transport.terminateSession();
    await c.close();
  }
}
main().then(()=>console.log("Node SDK",require(path.join(pkg,"package.json")).version,"cursor resume, update, read-back and unsubscribe")).catch(e=>{console.error(e.message);process.exitCode=1});
`
