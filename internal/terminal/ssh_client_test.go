package terminal

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sensor"
)

// TestSSHParamikoLoopback uses one generated node, one pinned host key and
// one synthetic login on ephemeral IPv4 loopback listeners. The opt-in flag
// never selects an endpoint, account, SSH configuration or command.
func TestSSHParamikoLoopback(t *testing.T) {
	if pin := os.Getenv("SAHARA_CLIENTCHECK_SHA256"); pin != "" {
		t.Logf("sahara-client-v1 pin-check=%x target=%s/%s go=%s", sha256.Sum256([]byte(pin)), runtime.GOOS, runtime.GOARCH, runtime.Version())
	}
	if os.Getenv("SAHARA_TEST_SSH_CLIENTS") != "1" {
		t.Skip("set SAHARA_TEST_SSH_CLIENTS=1 to run the isolated Paramiko interoperability check")
	}
	ctx, stop := context.WithTimeout(t.Context(), 45*time.Second)
	defer stop()
	secret := func() string { return rand.Text() + rand.Text() }
	hubConfig := config.Defaults()
	hubConfig.StateDir = t.TempDir()
	hubConfig.AllowLegacy = false
	hubConfig.AdminToken, hubConfig.SensorToken = secret(), secret()
	hubConfig.PrivacyKey, hubConfig.AuditKey = secret(), secret()
	center, err := control.New(ctx, hubConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer center.Close()
	hub := httptest.NewServer(center.Handler)
	defer hub.Close()
	if !strings.HasPrefix(hub.URL, "http://127.0.0.1:") {
		t.Fatal("expected local control")
	}
	created, err := center.Registry.Create(ctx, nodes.CreateInput{ID: "interop-fixture", Label: "Virtual read-only review", ControlURL: hub.URL})
	if err != nil {
		t.Fatal(err)
	}
	var token string
	deployment, _ := created["deployment_env"].(string)
	for line := range strings.SplitSeq(deployment, "\n") {
		if v, ok := strings.CutPrefix(line, "TRAP_SENSOR_TOKEN="); ok {
			token = v
			break
		}
	}
	identity, ok, err := center.Registry.Authenticate(ctx, token)
	if err != nil || !ok || token == "" {
		t.Fatal("fixture registration failed")
	}
	if _, changed, err := center.Store.ChangePolicy(ctx, model.PolicyChange{ExpectedVersion: 1, Mode: "adaptive", ChallengeEnabled: true, SamplePercent: 100, TTLSeconds: 900}, identity.ID); err != nil || !changed {
		t.Fatal("synthetic review policy failed")
	}
	cfg := config.Defaults()
	cfg.StateDir = t.TempDir()
	cfg.ControlURL = hub.URL
	cfg.SensorID, cfg.NodeID, cfg.SensorToken = identity.ID+"-ssh", identity.ID, token
	cfg.PersonaSeed, cfg.EvidenceKey, cfg.PrivacyKey = identity.PersonaSeed, identity.EvidenceKey, secret()
	cfg.SSHJobEnabled, cfg.SSHRecording = true, true
	cfg.SSHConnections = 1
	cfg.SSHIdleSeconds, cfg.SSHSessionSeconds = 15, 30
	rt, err := sensor.NewTerminal(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err := rt.Synchronize(ctx); err != nil || !rt.JobsActive() {
		t.Fatal("fixture policy not active")
	}
	server, err := NewServer(rt)
	if err != nil {
		t.Fatal(err)
	}
	if len(server.signers) != 1 || server.signers[0].PublicKey().Type() != "ssh-ed25519" {
		t.Fatal("expected a fresh fixture host key")
	}
	pin := base64.StdEncoding.EncodeToString(server.signers[0].PublicKey().Marshal())
	address, err := server.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcp, ok := address.(*net.TCPAddr)
	if !ok || tcp.IP.String() != "127.0.0.1" || tcp.Port <= 0 {
		t.Fatal("expected IPv4 loopback")
	}
	serving, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- server.Serve(serving, address.String()) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("SSH listener did not stop")
		}
	}()
	runParamikoFixture(t, ctx, tcp.Port, pin)
	shutdownCtx, finish := context.WithTimeout(ctx, 5*time.Second)
	defer finish()
	if err := server.Shutdown(shutdownCtx); err != nil {
		t.Fatal(err)
	}
	if err := rt.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	if pending, err := rt.Outbox.Pending(ctx); err != nil || pending != 0 {
		t.Fatal("undelivered fixture data", pending)
	}
	checkParamikoEvidence(t, ctx, center, cfg)
}

func runParamikoFixture(t *testing.T, ctx context.Context, port int, pin string) {
	t.Helper()
	binary := "python3"
	if runtime.GOOS == "windows" {
		binary = "python"
	}
	python, err := exec.LookPath(binary)
	if err != nil || !filepath.IsAbs(python) {
		t.Fatal("an installed Python interpreter on an absolute PATH entry is required")
	}
	home, err := privatefile.MkdirTemp(t.TempDir(), "client")
	if err != nil {
		t.Fatal(err)
	}
	child, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	// Ignore user packages, startup files, Python environment customization
	// and site .pth hooks. Pass only temporary directories and the Windows
	// system root. No user SSH configuration, agent or proxy is inherited.
	cmd := exec.CommandContext(child, python, "-I", "-S", "-B", "-X", "utf8", "-", strconv.Itoa(port), pin)
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "USERPROFILE=" + home, "TMPDIR=" + home, "TEMP=" + home, "TMP=" + home, "APPDATA=" + home, "LOCALAPPDATA=" + home}
	if runtime.GOOS == "windows" {
		cmd.Env = append(cmd.Env, "SystemRoot="+os.Getenv("SystemRoot"), "WINDIR="+os.Getenv("SystemRoot"))
	}
	cmd.Stdin = strings.NewReader(paramikoFixture)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	err = cmd.Run()
	var result struct {
		Step    int    `json:"step"`
		Version string `json:"version"`
		Done    bool   `json:"done"`
	}
	if json.Unmarshal(out.Bytes(), &result) != nil || err != nil || !result.Done || result.Step != 9 {
		t.Fatalf("isolated SSH check failed at step %d (0–1 Python installation, 2–4 handshake, 5–7 exec, 8–9 PTY, 10 isolation)", result.Step)
	}
	if result.Version == "" || len(result.Version) > 32 || strings.Trim(result.Version, "0123456789.") != "" {
		t.Fatal("expected a stable Paramiko version")
	}
	t.Logf("Paramiko %s on %s passed the pinned exec and PTY checks", result.Version, runtime.GOOS)
}

// Only step numbers and a package version can return from the independent
// client. In particular, a preview ticket never crosses its output pipe.
const paramikoFixture = `
import sys, json
target = ("127.0.0.1", int(sys.argv[1]))
connected = False
def limit(event, args):
    global connected, step
    if event == "socket.connect":
        if connected or args[1] != target or args[0].family != 2:
            step = 10
            raise RuntimeError()
        connected = True
    elif (event.startswith("socket.") and event != "socket.__new__") or event in ("subprocess.Popen", "os.system"):
        step = 10
        raise RuntimeError()
sys.addaudithook(limit)
step = 1
try:
    if not __debug__:
        raise RuntimeError()
    import sysconfig, logging, socket, re, secrets
    logging.disable(logging.CRITICAL)
    sys.path.extend([sysconfig.get_path("purelib"), sysconfig.get_path("platlib")])
    import paramiko
    step = 2
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.settimeout(5)
        sock.connect(target)
        if sock.getpeername() != target:
            raise RuntimeError()
        with paramiko.Transport(sock) as t:
            t.auth_timeout = 5
            t.start_client(timeout=5)
            step = 3
            key = t.get_remote_server_key()
            if key.get_name() != "ssh-ed25519" or key.get_base64() != sys.argv[2]:
                raise RuntimeError()
            step = 4
            t.auth_password("deploy", secrets.token_hex(16), fallback=False)
            assert t.is_authenticated()
            def read(channel, stderr=False):
                block = bytearray()
                receive = channel.recv_stderr if stderr else channel.recv
                while len(block) <= 8192:
                    part = receive(1024)
                    if not part:
                        return bytes(block)
                    block.extend(part)
                raise RuntimeError()
            def execute(text, code=0):
                with t.open_session(timeout=5) as channel:
                    channel.settimeout(5)
                    channel.exec_command(text)
                    output = read(channel)
                    error = read(channel, True)
                    assert channel.recv_exit_status() == code
                    return output, error
            step = 5
            assert execute("printf 'alpha\\nbeta\\n' | tail -n1") == (b"beta\n", b"")
            step = 6
            assert execute("wc -l /missing-fixture", 1) == (b"", b"wc: no such file or directory\n")
            step = 7
            output, error = execute("opsctl queue")
            ticket = json.loads(output)
            assert not error and ticket["scope"] == "preview_only"
            assert re.fullmatch("[0-9a-f]{32}",ticket["ticket"])
            step = 8
            with t.open_session(timeout=5) as channel:
                channel.settimeout(5)
                channel.get_pty(term="xterm",width=96,height=32)
                channel.invoke_shell()
                channel.sendall(("opsctl list " + ticket["ticket"] + "\necho $TERM $COLUMNS $LINES\nexit 7\n").encode("ascii"))
                text = read(channel)
                assert read(channel, True) == b""
                assert channel.recv_exit_status() == 7
                step = 9
                assert b"opsctl queue" in text and b"xterm 96 32\r\n" in text
                docs = [json.loads(line) for line in text.splitlines() if line.startswith(b"{")]
                assert len(docs) == 1 and docs[0]["scope"] == "preview_only"
                board = docs[0]["board"]
                assert len(board["options"]) == 3 and re.fullmatch("[0-9a-f]{32}",board["revision"])
    print(json.dumps(dict(done=True,step=step,version=paramiko.__version__)))
except Exception:
    print(json.dumps(dict(done=False,step=step)))
    sys.exit(1)
`

func checkParamikoEvidence(t *testing.T, ctx context.Context, center *control.Server, cfg config.Config) {
	t.Helper()
	connections, err := center.Store.ListSSHConnections(ctx, cfg.NodeID, 10, 0, "all")
	if err != nil || len(connections) != 1 {
		t.Fatal("expected exactly one local connection")
	}
	c := connections[0]
	if c.PhaseMissing || !c.HandshakeComplete || !c.Authenticated || c.AuthAttempts != 1 || c.SessionID == nil || c.Commands != 6 || c.ClosedAt == nil {
		t.Fatalf("unexpected lifecycle (auth attempts %d, commands %d, phase missing %t)", c.AuthAttempts, c.Commands, c.PhaseMissing)
	}
	rows, err := center.Store.DB.QueryContext(ctx, `SELECT e.id,e.target,ee.sealed FROM events e JOIN event_evidence ee ON ee.event_id=e.id WHERE e.session_id=?`, *c.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	expected := map[string]struct {
		mode, output, errText string
		status                int
	}{
		"printf 'alpha\\nbeta\\n' | tail -n1": {"exec", "beta\n", "", 0},
		"wc -l /missing-fixture":              {"exec", "", "wc: no such file or directory\n", 1},
		"echo $TERM $COLUMNS $LINES":          {"pty", "xterm 96 32\n", "", 0},
		"exit 7":                              {"pty", "", "", 7},
	}
	actions := map[string]string{"login": "login", "banner": "pty", "queue": "exec", "list": "pty"}
	jobs := map[string]bool{job.Open: true, job.List: true}
	var ptyID string
	execIDs := make(map[string]bool)
	count := 0
	for rows.Next() {
		count++
		var id, target, sealed string
		if err := rows.Scan(&id, &target, &sealed); err != nil {
			t.Fatal(err)
		}
		opened, err := evidence.Open(cfg.EvidenceKey, sealed)
		if err != nil || opened.Validate() != nil || opened.EventID.String() != id || opened.SensorID != cfg.SensorID || opened.Protocol != "ssh" || opened.PeerIP != "127.0.0.1" || workflowReference.MatchString(opened.Summary) {
			t.Fatal("invalid local encrypted record")
		}
		capture := opened.Terminal
		if capture == nil {
			if !jobs[target] {
				t.Fatal("unexpected workflow event")
			}
			delete(jobs, target)
			continue
		}
		if capture.InputRejected || capture.OutputTruncated || !capture.EntryEligible {
			t.Fatal("incomplete synthetic capture")
		}
		switch capture.ChannelMode {
		case "pty":
			if ptyID == "" {
				ptyID = capture.ChannelID
			}
			if capture.ChannelID != ptyID || ptyID == "" {
				t.Fatal("PTY continuity lost")
			}
		case "exec":
			if capture.ChannelID == "" || execIDs[capture.ChannelID] {
				t.Fatal("exec channels conflated")
			}
			execIDs[capture.ChannelID] = true
		}
		if capture.Action != "command" {
			mode, ok := actions[capture.Action]
			if !ok || capture.ChannelMode != mode || !capture.MetadataOnly || capture.CWD != "" || capture.Stdin != "" || capture.Stdout != "" || capture.Stderr != "" || capture.ExitStatus != 0 {
				t.Fatal("unexpected workflow content or metadata")
			}
			if capture.Action == "banner" && !capture.EntryShown || capture.Continued != (capture.Action == "queue" || capture.Action == "list") {
				t.Fatal("workflow metadata disagreement")
			}
			delete(actions, capture.Action)
			continue
		}
		want, ok := expected[capture.Stdin]
		if !ok || capture.MetadataOnly || capture.ChannelMode != want.mode || capture.ExitStatus != want.status || capture.Stdout != want.output || capture.Stderr != want.errText {
			t.Fatal("client result differed from encrypted terminal evidence")
		}
		delete(expected, capture.Stdin)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if count != 10 || len(expected) != 0 || len(actions) != 0 || len(jobs) != 0 || len(execIDs) != 3 || execIDs[ptyID] {
		t.Fatalf("incomplete evidence coverage, %d records, %d exec channels", count, len(execIDs))
	}
}
