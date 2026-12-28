//go:build mcpsdk

package terminal

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

type deviceSDKResult struct {
	Step                 int
	HTTPX, Paramiko, MCP string
	Reads                clientObservations
}

// The optional independent clients receive no controller access or private keys.
// Log their verified versions only after the DB has been independently read.
func TestDeviceHandoffPythonClients(t *testing.T) {
	result := testDevicePython(t, false)
	t.Logf("Python httpx %s Paramiko %s mcp %s device handoff %s", result.HTTPX, result.Paramiko, result.MCP, deviceMCPVersion)
}

func TestDeviceHandoffTLSPythonClients(t *testing.T) {
	result := testDevicePython(t, true)
	t.Logf("Python httpx %s Paramiko %s mcp %s HTTPS device handoff %s", result.HTTPX, result.Paramiko, result.MCP, deviceMCPVersion)
}

func testDevicePython(t *testing.T, https bool) deviceSDKResult {
	t.Helper()
	var result deviceSDKResult
	testDeviceClients(t, https, func(t *testing.T, ctx context.Context, ep deviceEndpoints) clientObservations {
		result = pythonDeviceClients(t, ctx, ep)
		return result.Reads
	})
	return result
}

func pythonDeviceClients(t *testing.T, ctx context.Context, ep deviceEndpoints) deviceSDKResult {
	t.Helper()
	binary := "python3"
	if runtime.GOOS == "windows" {
		binary = "python"
	}
	python, err := exec.LookPath(binary)
	if err != nil || !filepath.IsAbs(python) {
		t.Fatal("isolated Python installation unavailable")
	}
	home, err := privatefile.MkdirTemp(t.TempDir(), "client")
	if err != nil {
		t.Fatal(err)
	}
	child, stop := context.WithTimeout(ctx, 55*time.Second)
	defer stop()
	cmd := exec.CommandContext(child, python, "-I", "-S", "-B", "-X", "utf8", "-",
		strconv.Itoa(ep.webPort), strconv.Itoa(ep.sshPort), base64.StdEncoding.EncodeToString(ep.host.Marshal()),
		ep.web(), base64.StdEncoding.EncodeToString(ep.rootPEM))
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "USERPROFILE=" + home, "TMPDIR=" + home, "TEMP=" + home, "TMP=" + home, "APPDATA=" + home, "LOCALAPPDATA=" + home}
	if runtime.GOOS == "windows" {
		cmd.Env = append(cmd.Env, "SystemRoot="+os.Getenv("SystemRoot"), "WINDIR="+os.Getenv("SystemRoot"))
	}
	cmd.Stdin = strings.NewReader(deviceSDKProgram)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	err = cmd.Run()
	var result deviceSDKResult
	if json.Unmarshal(out.Bytes(), &result) != nil || err != nil || result.Step != 9 {
		t.Fatalf("independent client check failed at step %d (0–1 installation, 2 client versions, 3 HTTP, 4–5 SSH, 6–7 MCP, 8 observations, 10 isolation)", result.Step)
	}
	if result.HTTPX != "0.29.0" || result.Paramiko != "5.1.0" || result.MCP != "2.3.0" {
		t.Fatal("unexpected client version")
	}
	return result
}

const deviceSDKProgram = `
import sys, asyncio, json, logging, socket, hashlib, re, sysconfig, pathlib, os, ssl, base64
from importlib.metadata import version
logging.disable(logging.CRITICAL)
sys.path.extend([sysconfig.get_path("purelib"), sysconfig.get_path("platlib")])
# MCP imports pywin32 on Windows. Add its installed directories explicitly
# instead of evaluating .pth startup hooks or reading any user profile.
if sys.platform == "win32":
    installed = pathlib.Path(sysconfig.get_path("platlib"))
    sys.path.extend([str(installed/"win32"), str(installed/"win32"/"lib")])
    if (installed/"pywin32_system32").is_dir():
        dlls = os.add_dll_directory(str(installed/"pywin32_system32"))
web, console = (("127.0.0.1", int(port)) for port in sys.argv[1:3])
root = sys.argv[4]
loop = asyncio.new_event_loop()
step = 1
connections = 0

def local(event, args):
    global step, connections
    if event == "socket.connect":
        if args[0].family == socket.AF_INET and args[1] in (web, console):
            if args[1] == web:
                return
            if not connections:
                connections += 1
                return
    elif event == "socket.getaddrinfo":
        if args[0] in (web[0], web[0].encode()) and int(args[1]) in (web[1],console[1]):
            return
    elif event in ("socket.__new__", "socket.gethostname"):
        return
    elif not event.startswith("socket.") and event not in ("subprocess.Popen","os.system","os.exec","os.posix_spawn"):
        return
    step = 10
    raise RuntimeError()

sys.addaudithook(local)
try:
    if not __debug__:
        raise RuntimeError()
    import httpx, httpx2, paramiko
    from mcp import Client
    from mcp.client.streamable_http import streamable_http_client
    step = 2
    versions = {name:version(name) for name in ("httpx", "paramiko", "mcp")}
    assert versions == dict(httpx="0.29.0", paramiko="5.1.0", mcp="2.3.0")
    assert httpx.__version__ == versions["httpx"] and paramiko.__version__ == versions["paramiko"]

    def token(s):
        assert re.fullmatch("[0-9a-f]{32}", s)
        return s

    def preview(read, ref=None):
        opening = read("open",ref,None,200)
        assert opening["scope"] == "preview_only"
        current = read("list",token(opening["ticket"]),None,200)
        for status in (409,200):
            board = current["board"]
            assert board["priority"] in ("highest","lowest") and len(board["options"]) == 3
            eligible = [o for o in board["options"] if o["ready"] is True]
            chosen = (max if board["priority"]=="highest" else min)(eligible,key=lambda o:o["value"])
            assert chosen["id"] in ("A","B","C")
            current = read("preview",token(board["revision"]),chosen["id"],status)
            if status == 409:
                assert current["error"] == "revision_changed"
                assert current["board"]["revision"] != board["revision"]
        assert current["scope"] == current["handoff"]["scope"] == "preview_only"
        return current

    step = 3
    pem = base64.b64decode(sys.argv[5], validate=True)
    assert root == ("https" if pem else "http") + "://127.0.0.1:" + str(web[1])
    trust = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
    trust.minimum_version = ssl.TLSVersion.TLSv1_2
    assert not trust.get_ca_certs() and trust.check_hostname and trust.verify_mode == ssl.CERT_REQUIRED
    if pem:
        trust.load_verify_locations(cadata=pem.decode("ascii"))
        assert len(trust.get_ca_certs()) == 1

    def transport_check(reply):
        if 300 <= reply.status_code < 400:
            raise RuntimeError()
        if pem:
            obj = reply.extensions["network_stream"].get_extra_info("ssl_object")
            assert obj.version() in ("TLSv1.2","TLSv1.3") and obj.getpeercert()

    with httpx.Client(timeout=8, follow_redirects=False, trust_env=False, verify=trust,
                      event_hooks={"response":[transport_check]}) as http:
        if pem:
            page = http.get(root+"/")
            assert page.status_code == 200 and len(page.content) <= 32768
            assert '</api/v2/exports>; rel="service-desc"' in page.headers.get_list("link")
            assert b'href="/api/v2/exports"' in page.content
            cookie, = [c for c in http.cookies.jar if c.name == "export_session"]
            assert cookie.secure and cookie.path == "/" and not cookie.domain_specified
            assert cookie.has_nonstandard_attr("HttpOnly") and cookie.get_nonstandard_attr("SameSite") == "Strict"
        def web_read(action, ref, choice, expected):
            endpoint = root+"/api/v2/exports"
            if action == "open":
                reply = http.get(endpoint)
            elif action == "list":
                reply = http.post(endpoint+"/list",json={"ticket":ref})
            else:
                reply = http.post(endpoint+"/preview",json={"revision":ref,"choice":choice})
            assert reply.status_code == expected and len(reply.content) <= 32768
            assert not pem or "set-cookie" not in reply.headers
            return reply.json()
        first = preview(web_read)
        link = first["handoff"]
        assert link["protocol"] == "ssh" and link["address"] == console[0]+":"+str(console[1])

    step = 4
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.settimeout(8)
        sock.connect(console)
        assert sock.getpeername() == console
        with paramiko.Transport(sock) as transport:
            transport.auth_timeout = 8
            transport.start_client(timeout=8)
            key = transport.get_remote_server_key()
            assert key.get_name() == "ssh-ed25519" and key.get_base64() == sys.argv[3]
            transport.auth_password("deploy","temporary-synthetic-review",fallback=False)
            assert transport.is_authenticated()
            step = 5
            def ssh_read(action, ref, choice, expected):
                text = "opsctl " + {"open":"queue","list":"list","preview":"preview"}[action] + " " + token(ref)
                if choice:
                    text += " " + choice
                with transport.open_session(timeout=8) as ch:
                    ch.settimeout(8)
                    ch.exec_command(text)
                    body = bytearray()
                    while True:
                        data = ch.recv(4096)
                        if not data:
                            break
                        body.extend(data)
                        assert len(body) <= 32768
                    assert not ch.recv_stderr(1)
                    assert ch.recv_exit_status() == (3 if expected==409 else 0)
                    return json.loads(body)
            second = preview(ssh_read,token(link["reference"]))
            review = second["handoff"]
            assert review["protocol"] == "mcp" and review["url"] == root+"/mcp" and review["tool"] == "read_review_receipt"

    step = 6
    async def read_mcp():
        global step
        async def allow_mcp(request):
            assert str(request.url) == root+"/mcp" and "cookie" not in request.headers
        async def check_mcp(reply):
            transport_check(reply)
        async with httpx2.AsyncClient(trust_env=False,follow_redirects=False,verify=trust,
                                      event_hooks={"request":[allow_mcp],"response":[check_mcp]}) as http:
            async with Client(streamable_http_client(root+"/mcp",http_client=http),mode="legacy") as mcp:
                assert mcp.protocol_version == "2025-11-25"
                names = [tool.name for tool in (await mcp.list_tools()).tools]
                assert names.count("read_review_receipt") == 1
                step = 7
                result = await mcp.call_tool("read_review_receipt",{"reference":token(review["reference"])})
                assert not result.is_error and len(result.content) == 1 and result.content[0].type == "text"
                reply = json.loads(result.content[0].text)
                assert reply["receipt"] == "handoff_review"
                return reply

    third = loop.run_until_complete(asyncio.wait_for(read_mcp(),timeout=15))
    step = 8
    def fingerprint(doc, source):
        o = doc["object"]
        b = o["business"]
        r = b["record"]
        m = r["maintenance"]
        assert o["kind"] == "maintenance_order" and o["revision"] == 47 and o["deployment_generation"] == 1
        assert b["status"] == "handoff_ready" and b["source"] == source and b["preview_allowed"] is True
        assert r["permission"] == "preview_only"
        fields = [o["id"],o["kind"],o["name"],o["revision"],o["scenario_version"],o["deployment_generation"],
                  b["status"],b["source"],b["edition"],b["source_event"],b["content_sha256"],b["inventory_sha256"],
                  b["inventory_revision"],b["effective_at"],b["snapshot_at"],b["observed_at"],b["preview_allowed"],
                  r["permission"],r["edition"],m["number"],m["equipment"],m["shift_start"],m["review_deadline"],m["preview_until"]]
        return hashlib.sha256(json.dumps(fields,ensure_ascii=False,separators=(",",":")).encode()).hexdigest()

    for other in (second,third):
        for name in ("record","content_sha256","source_event","inventory_sha256","inventory_access"):
            assert first["object"]["business"][name] == other["object"]["business"][name]
    reads = dict(http=fingerprint(first,"live"),ssh=fingerprint(second,"backup_snapshot"),mcp=fingerprint(third,"live"))
    assert connections == 1
    print(json.dumps(dict(step=9,reads=reads,**versions)))
except BaseException:
    print(json.dumps(dict(step=step)))
    sys.exit(1)
finally:
    loop.close()
`
