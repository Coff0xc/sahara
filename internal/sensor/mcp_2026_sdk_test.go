//go:build mcpsdk

package sensor

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"
)

// Verify both discovery and a version-pinned caller with a real client.
// The only clock accelerated here is the synthetic release's review window.
func TestMCPReadOnlySDK(t *testing.T) {
	rt := newSensorFixture(t, true, 100).runtime
	move := mcpTestClock(rt)
	server := httptest.NewServer(rt.Handler())
	defer server.Close()
	python := "python3"
	if runtime.GOOS == "windows" {
		python = "python"
	}
	ctx, cancel := context.WithTimeout(t.Context(), 24*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(25 * time.Millisecond)
		defer tick.Stop()
		for i := uint64(0); i < 2; {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if rt.mcpSessions.modern.acks.Load() > i {
					move(time.Minute)
					i++
				}
			}
		}
	}()
	cmd := exec.CommandContext(ctx, python, "-I", "-B", "-c", `
import asyncio,sys,json,httpx2
from importlib.metadata import version
from mcp import Client
from mcp.client.streamable_http import streamable_http_client

async def main(mode):
    async with httpx2.AsyncClient(trust_env=False) as h:
        async with Client(streamable_http_client(sys.argv[1],http_client=h),mode=mode) as c:
            assert c.protocol_version == "2026-07-28", c.protocol_version
            if mode=="auto":
                caps=c.server_capabilities
                assert caps.resources.subscribe and caps.tools is None
            uri=str((await c.list_resources()).resources[0].uri)
            async def read():
                return json.loads((await c.read_resource(uri)).contents[0].text)
            old=await read()
            assert len((await c.list_resource_templates()).resource_templates)==1
            prompt=(await c.list_prompts()).prompts[0].name
            result=await c.get_prompt(prompt,{"build":old["build"]})
            assert "verification" in result.messages[1].content.text
            async with c.listen(tools_list_changed=True,resource_subscriptions=[uri]) as sub:
                assert sub.honored.resource_subscriptions==[uri] and not sub.honored.tools_list_changed
                event=await asyncio.wait_for(anext(sub),3)
                assert event.uri==uri
                assert old["review_window_utc"]!=(await read())["review_window_utc"]
                if mode=="auto":
                    assert await asyncio.wait_for(anext(sub,None),9) is None
            assert len((await c.list_resources()).resources)==2
    print("Python mcp",version("mcp"),mode,"read-only","2026-07-28")
for mode in ["auto","2026-07-28"]:
    asyncio.run(main(mode))
`, server.URL+mcpReadOnlyPath)
	home := t.TempDir()
	cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
	out, err := cmd.CombinedOutput()
	cancel()
	<-done
	stats := rt.mcpSessions.status(rt.now().Unix())
	if err != nil || stats["sessions"] != 0 || stats["feeds_active"] != 0 || stats["reads_active"] != 0 || stats["readonly_rejected"] != 0 || stats["readonly_acknowledged"] != 2 || stats["readonly_updates"] != 2 || stats["readonly_completed"] != 1 {
		t.Fatalf("modern SDK %v, stats %v\n%s", err, stats, out)
	}
	t.Logf("%s", out)
}
