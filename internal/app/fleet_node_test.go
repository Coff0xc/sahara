package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/fleet"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/testutil"
	"github.com/google/uuid"
)

type fleetNodeFixture struct {
	root, key, identity string
	install, common     []string
	bundle              fleet.Bundle
	hub                 *control.Server
	requests            atomic.Int32
}

func testFleetCLI(t *testing.T, ok bool, args ...string) []byte {
	t.Helper()
	var out, diag bytes.Buffer
	err := Run(t.Context(), append([]string{"fleet"}, args...), &out, &diag)
	if (err == nil) != ok || !ok && out.Len() != 0 || diag.Len() != 0 || bytes.Contains(out.Bytes(), []byte("AGE-SECRET-KEY")) {
		t.Fatalf("fleet %s failed expectations: %v", args[0], err)
	}
	return out.Bytes()
}

func newFleetNodeFixture(t *testing.T) *fleetNodeFixture {
	return newFleetNodeFixtureWithPolicy(t, nil)
}

func newFleetNodeFixtureWithPolicy(t *testing.T, release <-chan struct{}) *fleetNodeFixture {
	t.Helper()
	f := new(fleetNodeFixture)
	dir := siteSnapshotFolder(t)
	f.root = filepath.Join(dir, "测试设备 #1")
	f.key = filepath.Join(dir, "identity.key")
	raw := testFleetCLI(t, true, "keygen", "--key", f.key)
	var pub struct{ Recipient string }
	if json.Unmarshal(raw, &pub) != nil || !fleet.ValidRecipient(pub.Recipient) {
		t.Fatal("missing recipient")
	}
	secret, err := readUpdateFile(f.key, 129)
	if err != nil {
		t.Fatal(err)
	}
	f.identity = strings.TrimSpace(string(secret))
	testFleetCLI(t, false, "keygen", "--key", f.key)

	now := time.Now().UTC().Truncate(time.Second)
	ca, pair := testutil.FleetTLS(t, now)
	cfg := config.Defaults()
	cfg.StateDir = siteSnapshotFolder(t)
	cfg.AdminToken, cfg.SensorToken, cfg.PrivacyKey, cfg.AuditKey = drillSecret(), drillSecret(), drillSecret(), drillSecret()
	t.Setenv("TRAP_AIDECOY_GATEWAY", "")
	f.hub, err = control.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.hub.Close() })
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		if release != nil && r.URL.Path == "/internal/v1/policy" {
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		f.hub.Handler.ServeHTTP(w, r)
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	plan := fleet.Plan{Format: fleet.PlanFormat, Origin: srv.URL, CA: ca, Minutes: 10, Nodes: []fleet.Target{{ID: "edge-01", Label: "测试", Recipient: pub.Recipient}}}
	batch, err := f.hub.Registry.PrepareFleet(t.Context(), plan, now)
	if err != nil {
		t.Fatal(err)
	}
	item := batch.Nodes[0]
	f.bundle, err = fleet.Open(item.Bundle, f.identity, item.SHA256, item.ID, batch.Origin, now)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "node.age")
	if err := privatefile.WriteExclusive(path, item.Bundle); err != nil {
		t.Fatal(err)
	}
	if _, err := f.hub.Registry.CheckFleet(t.Context(), batch, now, true); err != nil {
		t.Fatal(err)
	}
	ports := wizardSite(t)
	f.common = []string{"--node", f.root, "--key", f.key}
	f.install = append([]string{"install", "--bundle", path, "--sha256", item.SHA256, "--id", item.ID, "--origin", srv.URL, "--http-port", strconv.Itoa(ports.HTTP), "--ssh-port", strconv.Itoa(ports.SSH)}, f.common...)
	return f
}

func (f *fleetNodeFixture) report(t *testing.T, args ...string) fleetDeviceReport {
	t.Helper()
	body := testFleetCLI(t, true, args...)
	var v fleetDeviceReport
	if err := json.Unmarshal(body, &v); err != nil || v.ID != f.bundle.ID || v.Sensor != v.ID+"-http" || v.Terminal != v.ID+"-ssh" || v.Online || v.CASHA256 != fleet.SHA256(f.bundle.CA) || !strings.HasPrefix(v.Fingerprint, "SHA256:") || len(v.Pending) != 2 || !strings.HasPrefix(v.HTTP, "127.0.0.1:") || !strings.HasPrefix(v.SSH, "127.0.0.1:") {
		t.Fatal("invalid local report", err)
	}
	for _, secret := range []string{f.root, f.identity, f.bundle.SensorToken, f.bundle.CorrelationKey, f.bundle.PersonaSeed, f.bundle.PrivacyKey, f.bundle.EvidenceKey} {
		if bytes.Contains(body, []byte(secret)) {
			t.Fatal("sensitive report")
		}
	}
	return v
}

// The caller builds the repository executable once, or verifies the exact
// candidate digest in a test guest. Child processes use only ephemeral ports.
func exerciseFleetDeviceExecutable(t *testing.T, binary string) {
	f := newFleetNodeFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	command := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, binary, append([]string{"fleet"}, args...)...)
		configureSiteCommand(cmd)
		return cmd
	}
	out, err := command(f.install...).Output()
	var r fleetDeviceReport
	if err != nil || json.Unmarshal(out, &r) != nil || r.ID != f.bundle.ID || r.Online || r.Digest != fleet.SHA256(fleetDeliveryFixture(t, f)) {
		t.Fatal("binary device install failed", err)
	}
	for _, role := range fleetRoles {
		cmd := command(append([]string{"serve", role}, f.common...)...)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			// These are exclusively owned test children started just above.
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}()
	}
	for {
		seen, err := f.hub.Registry.ListHealth(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(seen) == 1 && seen[0]["online"] == true {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("binary roles did not reach the TLS control service")
		case <-time.After(50 * time.Millisecond):
		}
	}
	if err := command(append([]string{"doctor"}, f.common...)...).Run(); err == nil {
		t.Fatal("running device passed offline check")
	}
}

func fleetDeliveryFixture(t *testing.T, f *fleetNodeFixture) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.root, fleetNodeBundle))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestFleetNodeLoopbackActivation(t *testing.T) {
	policy, release := context.WithCancel(t.Context())
	defer release()
	f := newFleetNodeFixtureWithPolicy(t, policy.Done())
	for key, value := range map[string]string{"TRAP_SENSOR_ID": "other-http", "TRAP_CONTROL_URL": "http://127.0.0.1:1", "TRAP_SENSOR_TOKEN": "bogus", "TRAP_CONTROL_CA": filepath.Join(f.root, "absent"), "TRAP_MCP_ENABLED": "true", "TRAP_AGENT_ENABLED": "true", "TRAP_PUBLIC_BIND": "0.0.0.0", "TRAP_SSH_PORT": "1", "TRAP_CONTROL_ALLOW_HTTP": "true", "TRAP_HTTP_JOB_ENABLED": "true", "HTTPS_PROXY": "http://127.0.0.1:1"} {
		t.Setenv(key, value)
	}
	r := f.report(t, f.install...)
	doctor := append([]string{"doctor"}, f.common...)
	before := storageFiles(t, f.root)
	f.report(t, doctor...)
	if !maps.Equal(before, storageFiles(t, f.root)) || f.requests.Load() != 0 {
		t.Fatal("offline check contacted server or changed state")
	}
	device, err := openFleetDevice(f.root, f.identity, time.Now().Add(11*time.Minute))
	if err != nil {
		t.Fatal("enrollment TTL became device lifetime", err)
	}
	for _, role := range fleetRoles {
		cfg, err := device.config(role)
		if err != nil || cfg.NodeID != f.bundle.ID || cfg.ControlURL != f.bundle.Origin || !bytes.Equal(cfg.ControlPinnedCA, f.bundle.CA) || cfg.ControlCA != "" || cfg.AgentEnabled || cfg.MCPEnabled || cfg.HTTPJobEnabled || cfg.AllowLegacy || cfg.ControlAllowHTTP || cfg.SensorToken != f.bundle.SensorToken {
			t.Fatal("environment override", err)
		}
		if release, err := holdSiteAccess("", cfg.StateDir); err == nil {
			release()
			t.Fatal("standalone role opened managed device")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 2)
	for _, role := range fleetRoles {
		go func() {
			done <- runFleetNode(ctx, append([]string{"serve", role}, f.common...), io.Discard, io.Discard)
		}()
	}
	deadline := time.Now().Add(12 * time.Second)
	for {
		select {
		case err := <-done:
			t.Fatalf("role exited early: %v", err)
		default:
		}
		nodes, err := f.hub.Registry.ListHealth(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(nodes) == 1 && nodes[0]["online"] == true {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("missing verified heartbeats")
		}
		time.Sleep(30 * time.Millisecond)
	}
	// Both heartbeats arrive before the first validated policy. A node may
	// be online at the registry while its local sensor is still unready.
	client := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	sample := func() (int, string, bool) {
		t.Helper()
		resp, err := client.Get("http://" + r.HTTP + "/_sensor/healthz")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var state struct {
			Source string `json:"policy_source"`
			Fresh  bool   `json:"control_fresh"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&state); err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, state.Source, state.Fresh
	}
	if code, source, fresh := sample(); code != 503 || source != "cold" || fresh {
		t.Fatalf("health before first policy: %d, %s, %t", code, source, fresh)
	}
	release()
	for {
		code, source, fresh := sample()
		if code == 200 && source == "control" && fresh {
			break
		}
		if code != 503 || time.Now().After(deadline) {
			t.Fatalf("health after policy release: %d, %s, %t", code, source, fresh)
		}
		time.Sleep(20 * time.Millisecond)
	}
	testFleetCLI(t, false, doctor...)
	for _, role := range fleetRoles {
		testFleetCLI(t, false, append([]string{"serve", role}, f.common...)...)
	}
	conn, err := net.DialTimeout("tcp4", r.SSH, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	banner, err := bufio.NewReader(conn).ReadString('\n')
	_ = conn.Close()
	if err != nil || !strings.HasPrefix(banner, "SSH-2.0-") {
		t.Fatal("SSH listener unavailable", err)
	}
	cancel()
	for range fleetRoles {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("shutdown timed out")
		}
	}
	if next := f.report(t, doctor...); next.Fingerprint != r.Fingerprint {
		t.Fatal("lost host identity")
	}
}

func TestFleetNodeRejectUnsafeInputs(t *testing.T) {
	f := newFleetNodeFixture(t)
	testFleetCLI(t, false, append(append([]string(nil), f.install...), "--origin", f.bundle.Origin)...)
	testFleetCLI(t, false, append(append([]string(nil), f.install...), "--http-port", "7777")...)
	other := filepath.Join(filepath.Dir(f.root), "other.key")
	testFleetCLI(t, true, "keygen", "--key", other)
	testFleetCLI(t, false, "keygen", "--key", other+".txt")
	for flag, value := range map[string]string{"--key": other, "--id": "other", "--origin": "http://127.0.0.1", "--sha256": strings.Repeat("0", 64), "--http-port": "0", "--ssh-port": "9090"} {
		args := append([]string(nil), f.install...)
		for i, x := range args {
			if x == flag {
				args[i+1] = value
			}
		}
		testFleetCLI(t, false, args...)
		if _, err := os.Lstat(f.root); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("invalid input published", flag)
		}
	}
	r := f.report(t, f.install...)
	testFleetCLI(t, false, f.install...)
	doctor := append([]string{"doctor"}, f.common...)
	testFleetCLI(t, false, "doctor", "--node", f.root, "--key", other)
	testFleetCLI(t, false, "keygen", "--key", filepath.Join(f.root, "extra.key"))
	testFleetCLI(t, false, append([]string{"serve", "agent"}, f.common...)...)
	testFleetCLI(t, false, append([]string{"serve", "sensor", "--host", "0.0.0.0"}, f.common...)...)
	if r.Installed <= 0 || r.CAExpires <= r.Installed {
		t.Fatal("invalid installation or CA timestamps")
	}
	// Derive the boundaries from the accepted receipt rather than the wall
	// clock: the preceding CLI checks can take several seconds on slow runners.
	if _, err := openFleetDevice(f.root, f.identity, time.Unix(r.Installed-1, 0)); !errors.Is(err, errFleetAuth) {
		t.Fatal("backdated installation", err)
	}
	if _, err := openFleetDevice(f.root, f.identity, time.Unix(r.CAExpires+1, 0)); !errors.Is(err, fleet.ErrCA) {
		t.Fatal("stale CA", err)
	}
	l, err := net.Listen("tcp4", r.HTTP)
	if err != nil {
		t.Fatal(err)
	}
	testFleetCLI(t, false, doctor...)
	l.Close()
	for _, path := range []string{fleetNodeManifest, fleetNodeBundle, filepath.Join("terminal", fleetNodeHostKey), filepath.Join("sensor", "outbox.db"), filepath.Join("sensor", "role.lock")} {
		target := filepath.Join(f.root, path)
		old, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte("altered"), 0600); err != nil {
			t.Fatal(err)
		}
		testFleetCLI(t, false, doctor...)
		if err := os.WriteFile(target, old, 0600); err != nil {
			t.Fatal(err)
		}
	}
	f.report(t, doctor...)
	device, err := openFleetDevice(f.root, f.identity, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(f.root, "sensor", "role.lock")
	prior := filepath.Join(filepath.Dir(f.root), "previous-role.lock")
	if err := os.Rename(lock, prior); err != nil || privatefile.WriteExclusive(lock, []byte("sensor\n")) != nil {
		t.Fatal("cannot replace synthetic role lock")
	}
	if release, err := device.lock("sensor"); err == nil {
		release()
		t.Fatal("already opened device accepted a replaced lock")
	}
	if err := privatefile.WriteExclusive(filepath.Join(f.root, "sensor", ".env"), []byte("TRAP_NODE_ID=other\n")); err != nil {
		t.Fatal(err)
	}
	testFleetCLI(t, false, doctor...)
	if f.requests.Load() != 0 {
		t.Fatal("preflight contacted the center")
	}
}

func TestFleetNodeRecoverQueue(t *testing.T) {
	for _, mode := range []string{"clean", "committed", "corrupt", "wrong-sensor", "truncated"} {
		t.Run(mode, func(t *testing.T) {
			f := newFleetNodeFixture(t)
			report := f.report(t, f.install...)
			doctor := append([]string{"doctor"}, f.common...)
			recoverArgs := append([]string{"doctor", "--recover"}, f.common...)
			if mode != "clean" {
				path := filepath.Join(siteSnapshotFolder(t), "fixture.db")
				q, err := delivery.OpenOutbox(t.Context(), path, config.Defaults().SpoolLimit)
				if err != nil {
					t.Fatal(err)
				}
				id := report.Sensor
				if mode == "wrong-sensor" {
					id = "other-http"
				}
				input := model.Observation{EventID: uuid.New(), SensorID: id, SessionKey: strings.Repeat("a", 64), PeerRef: strings.Repeat("b", 24), Transport: "http", Target: "config", Method: "GET", Signals: []model.Signal{}}
				if err := q.Put(t.Context(), input); err != nil {
					t.Fatal(err)
				}
				body, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				wal, err := os.ReadFile(path + "-wal")
				if errors.Join(err, q.Close()) != nil || len(wal) <= 32 {
					t.Fatal("no synthetic WAL")
				}
				if mode == "truncated" {
					wal = wal[:len(wal)-1]
				}
				if mode == "corrupt" {
					wal[len(wal)-1] ^= 1
				}
				dest := filepath.Join(f.root, "sensor", "outbox.db")
				if err := os.WriteFile(dest, body, 0600); err != nil {
					t.Fatal(err)
				}
				if err := privatefile.WriteExclusive(dest+"-wal", wal); err != nil {
					t.Fatal(err)
				}
			}
			before := storageFiles(t, f.root)
			testFleetCLI(t, mode == "clean", doctor...)
			if !maps.Equal(before, storageFiles(t, f.root)) {
				t.Fatal("doctor modified original")
			}
			if mode != "committed" {
				testFleetCLI(t, false, recoverArgs...)
				if !maps.Equal(before, storageFiles(t, f.root)) {
					t.Fatal("rejected recovery changed original")
				}
				return
			}
			if r := f.report(t, recoverArgs...); r.Recovered != 1 || r.Pending["sensor"].Ordinary != 1 {
				t.Fatal("lost committed data")
			}
			if f.report(t, doctor...).Pending["sensor"].Ordinary != 1 {
				t.Fatal("lost queue after recovery")
			}
		})
	}
}
