package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func runtimeStatusTest(t *testing.T, root string, ready bool) siteRuntimeStatus {
	t.Helper()
	var out bytes.Buffer
	err := runSiteStatus(t.Context(), []string{"--site", root, "--json"}, &out, io.Discard)
	var status siteRuntimeStatus
	if (err == nil) != ready || json.Unmarshal(out.Bytes(), &status) != nil || status.Ready != ready || len(status.Roles) != 3 {
		t.Fatal("unexpected runtime status", out.String(), err)
	}
	for _, s := range []string{"offline-1", "synthetic-hidden", t.Name(), root} {
		if strings.Contains(out.String(), s) {
			t.Fatal("status exposed private details")
		}
	}
	return status
}

func TestSiteRuntimeStatusDoesNotTrustOtherListeners(t *testing.T) {
	root, site := testLocalSite(t)
	var requests atomic.Int64
	l, err := net.Listen("tcp4", site.address("control"))
	if err != nil {
		t.Fatal(err)
	}
	fake := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, `{"status":"ready"}`)
	})}
	go func() { _ = fake.Serve(l) }()
	defer fake.Close()
	before := storageFiles(t, root)
	status := runtimeStatusTest(t, root, false)
	if status.Roles[0].Owned || status.Roles[0].State != "unmanaged_or_stopped" {
		t.Fatal(status)
	}
	if err := runStartSite(t.Context(), []string{"--site", root}, io.Discard, io.Discard); err == nil {
		t.Fatal("unrelated port accepted")
	}
	if requests.Load() != 0 || !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("unowned listener contacted or site modified")
	}
	if err := runSiteChild(t.Context(), nil, strings.NewReader(""), io.Discard); !errors.Is(err, errChildProtocol) {
		t.Fatal("unmanaged child accepted")
	}
}

func runtimeTLSFixture(t *testing.T, root string) {
	t.Helper()
	s := httptest.NewTLSServer(http.NotFoundHandler())
	pair := s.TLS.Certificates[0]
	s.Close()
	raw, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := privatefile.WriteExclusive(filepath.Join(root, "control", "tls.key"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})); err != nil {
		t.Fatal(err)
	}
	for _, role := range localRoles {
		dir := filepath.Join(root, role)
		if err := privatefile.WriteExclusive(filepath.Join(dir, "cert.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, ".env")
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.ReplaceAll(body, []byte("http://127.0.0.1:"), []byte("https://127.0.0.1:"))
		extra := "TRAP_CONTROL_CA=cert.pem\n"
		if role == "control" {
			extra = "TRAP_CONTROL_TLS_CERT=cert.pem\nTRAP_CONTROL_TLS_KEY=tls.key\n"
		}
		if err := os.WriteFile(path, append(body, extra...), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

type startedSiteWriter struct{ ready chan struct{} }

func (w *startedSiteWriter) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte("Ctrl+C")) {
		close(w.ready)
	}
	return len(b), nil
}

func waitSiteStopped(t *testing.T, root string, site localSite) {
	t.Helper()
	deadline := time.Now().Add(35 * time.Second)
	for time.Now().Before(deadline) {
		allFree := true
		for _, role := range localRoles {
			if roleOwnership(root, role) != "unmanaged_or_stopped" {
				allFree = false
			}
		}
		if allFree {
			unlock, err := lockSiteManifest(root, true)
			if err == nil {
				release, err := reserveSite(site)
				unlock()
				if err == nil {
					release()
					return
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("child process, managed lock or listener remained after supervisor exit")
}

func exerciseRuntime(t *testing.T, binary, root string, site localSite, killRole string, wantTLS bool) {
	t.Helper()
	runner := localSupervisor{root: root, executable: binary, exited: make(chan string, len(localRoles))}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	writer := &startedSiteWriter{ready: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- runner.run(ctx, writer) }()
	select {
	case <-writer.ready:
	case err := <-done:
		t.Fatal("early supervisor exit", err)
	case <-time.After(40 * time.Second):
		t.Fatal("supervisor never announced readiness")
	}
	if len(runner.children) != 3 {
		t.Fatal("expected three real child processes")
	}
	status := runtimeStatusTest(t, root, true)
	if status.TLS != wantTLS {
		t.Fatal("unexpected control TLS")
	}
	cmd := exec.CommandContext(t.Context(), binary, "status", "--site", root, "--json")
	configureSiteCommand(cmd)
	raw, err := cmd.Output()
	var external siteRuntimeStatus
	if err != nil || json.Unmarshal(raw, &external) != nil || !external.Ready || external.TLS != wantTLS || bytes.Contains(raw, []byte("synthetic-hidden")) {
		t.Fatal("external status does not confirm readiness", err)
	}
	for _, child := range runner.children {
		if len(child.cmd.Args) != 2 || child.cmd.Args[1] != "_site-role" || strings.Contains(strings.Join(child.cmd.Env, " "), "TRAP_") {
			t.Fatal("role argument or environment isolation failed")
		}
	}
	if err := runStartSite(t.Context(), []string{"--site", root}, io.Discard, io.Discard); !errors.Is(err, errSiteBusy) {
		t.Fatal("duplicate launch did not stop at the OS lock", err)
	}
	runtimeStatusTest(t, root, true)
	if killRole == "control" {
		client := http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := client.Get("http://" + site.address("sensor") + "/")
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode >= 500 {
			t.Fatal("failed to store a local sample before simulated interruption")
		}
	}
	if killRole == "" {
		cancel()
	} else {
		for _, child := range runner.children {
			if child.role == killRole {
				if err := child.cmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	select {
	case err := <-done:
		if (err == nil) != (killRole == "") {
			t.Fatal("unexpected supervisor stop result", err)
		}
	case <-time.After(45 * time.Second):
		t.Fatal("site shutdown timeout")
	}
	waitSiteStopped(t, root, site)
	runtimeStatusTest(t, root, false)
}

type cancelDuringStart struct{ cancel context.CancelFunc }

func (w cancelDuringStart) Write(b []byte) (int, error) { w.cancel(); return len(b), nil }

func testSiteExecutable(t *testing.T) string {
	t.Helper()
	binary := os.Getenv("SAHARA_TEST_SITE_EXECUTABLE")
	if binary != "" {
		// Exercise the supplied candidate in a test guest with no Go toolchain.
		// Pin its bytes, not just a version name shared by multiple previews.
		info, err := os.Lstat(binary)
		if err != nil || !filepath.IsAbs(binary) || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 128<<20 {
			t.Fatal("invalid site test program")
		}
		raw, err := os.ReadFile(binary)
		sum := sha256.Sum256(raw)
		pin := os.Getenv("SAHARA_TEST_SITE_SHA256")
		if err != nil || hex.EncodeToString(sum[:]) != pin {
			t.Fatal("site test program digest mismatch")
		}
		// A pinned executable directly in TEMP would make every synthetic
		// home a program subdirectory. Mirror only the checked bytes into a
		// private sibling of the fixtures. Normal guest installs stay in place.
		programDir, dirErr := filepath.EvalSymlinks(filepath.Dir(binary))
		tempDir, tempErr := filepath.EvalSymlinks(os.TempDir())
		if dirErr != nil || tempErr != nil {
			t.Fatal("cannot verify test installation layout")
		}
		if snapshotUnder(programDir, tempDir) {
			binary = filepath.Join(siteSnapshotFolder(t), "sahara")
			if runtime.GOOS == "windows" {
				binary += ".exe"
			}
			if err := privatefile.WriteExclusive(binary, raw); err != nil {
				t.Fatal("cannot stage private test installation")
			}
			if runtime.GOOS != "windows" {
				if err := os.Chmod(binary, 0700); err != nil {
					t.Fatal("cannot make isolated test program executable")
				}
			}
			if hash, err := retentionDigest(t.Context(), binary); err != nil || hash != pin {
				t.Fatal("installed test program digest mismatch")
			}
			t.Log("isolated installation verified")
		}
	} else {
		binary = filepath.Join(siteSnapshotFolder(t), "sahara")
		if runtime.GOOS == "windows" {
			binary += ".exe"
		}
		build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "../../cmd/sahara")
		build.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
		configureSiteCommand(build)
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build local executable: %v %s", err, out)
		}
	}
	return binary
}

func TestSiteRuntimeLocalExecutable(t *testing.T) {
	if testing.Short() {
		t.Skip("real local three-process integration")
	}
	binary := testSiteExecutable(t)
	t.Setenv("TRAP_ADMIN_TOKEN", "synthetic-hidden")
	t.Setenv("TRAP_CONTROL_URL", "invalid")
	t.Setenv("SAHARA_BIND", "invalid")
	t.Run("fleet device startup", func(t *testing.T) {
		exerciseFleetDeviceExecutable(t, binary)
	})
	t.Run("limited restart", func(t *testing.T) { exerciseLimitedRestart(t, binary) })
	t.Run("login registration", func(t *testing.T) { exerciseLoginRegistration(t, binary) })
	t.Run("self test", func(t *testing.T) { exerciseSelfTestExecutable(t, binary) })
	t.Run("retire and re-enable across processes", func(t *testing.T) {
		root, site := testLocalSite(t)
		key := filepath.Join(siteSnapshotFolder(t), "site.key")
		archive := filepath.Join(siteSnapshotFolder(t), "stopped.tar.age")
		runSnapshotTest(t, true, "keygen", "--key", key)
		runSnapshotTest(t, true, "create", "--site", root, "--key", key, "--output", archive)
		verify := func(ok bool, expected string, args ...string) {
			t.Helper()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, args...)
			configureSiteCommand(cmd)
			raw, err := cmd.CombinedOutput()
			if (err == nil) != ok || !bytes.Contains(raw, []byte(expected)) {
				t.Fatalf("retirement command %s: %v %s", args[0], err, raw)
			}
		}
		verify(true, `"disabled":true`, retirementArgs("disable", root, key, archive)...)
		verify(false, `"retirement":"disabled"`, "status", "--site", root, "--json")
		verify(false, "site disabled", "start", "--site", root)
		verify(true, `"disabled":false`, retirementArgs("enable", root, key, archive)...)
		exerciseRuntime(t, binary, root, site, "", false)
	})
	t.Run("cancel, crash and restart", func(t *testing.T) {
		root, site := testLocalSite(t)
		exerciseRuntime(t, binary, root, site, "", false)
		exerciseRuntime(t, binary, root, site, "sensor", false)
		exerciseRuntime(t, binary, root, site, "", false)
	})
	t.Run("verified local TLS", func(t *testing.T) {
		root, site := testLocalSite(t)
		runtimeTLSFixture(t, root)
		testDoctor(t, root, true)
		exerciseRuntime(t, binary, root, site, "", true)
	})
	t.Run("personal sample", func(t *testing.T) { exercisePersonalSample(t, binary) })
	t.Run("cancel during startup", func(t *testing.T) {
		root, site := testLocalSite(t)
		runner := localSupervisor{root: root, executable: binary, exited: make(chan string, len(localRoles))}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if err := runner.run(ctx, cancelDuringStart{cancel}); err != nil {
			t.Fatal(err)
		}
		if len(runner.children) != 1 {
			t.Fatal("launch continued after cancellation")
		}
		waitSiteStopped(t, root, site)
		testDoctor(t, root, true)
	})
	t.Run("control failure and original WAL recovery", func(t *testing.T) {
		root, site := testLocalSite(t)
		exerciseRuntime(t, binary, root, site, "control", false)
		var out bytes.Buffer
		if err := runRecoverSite(t.Context(), []string{"--site", root}, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), `"verified":true`) || !strings.Contains(out.String(), `"services_started":false`) {
			t.Fatal("missing recovery result")
		}
		db, err := snapshotDatabase(filepath.Join(root, "control", "control.db"))
		if err != nil {
			t.Fatal(err)
		}
		var count int
		err = db.QueryRow("SELECT COUNT(*) FROM events").Scan(&count)
		if errors.Join(err, db.Close()) != nil || count == 0 {
			t.Fatal("committed local observation lost")
		}
		testDoctor(t, root, true)
		exerciseRuntime(t, binary, root, site, "", false)
	})
	t.Run("failed third role", func(t *testing.T) {
		root, site := testLocalSite(t)
		if err := privatefile.WriteExclusive(filepath.Join(root, "terminal", "ssh_host_ed25519_key"), []byte("synthetic-hidden")); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, "start", "--site", root)
		configureSiteCommand(cmd)
		raw, err := cmd.CombinedOutput()
		if err == nil || ctx.Err() != nil || bytes.Contains(raw, []byte("synthetic-hidden")) || !bytes.Contains(raw, []byte("terminal")) {
			t.Fatalf("unexpected startup failure: %v %s", err, raw)
		}
		waitSiteStopped(t, root, site)
		testDoctor(t, root, true)
	})
	t.Run("supervisor exit closes child pipes", func(t *testing.T) {
		root, site := testLocalSite(t)
		ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, "start", "--site", root, "--restart-limit", "1", "--recover-wal")
		configureSiteCommand(cmd)
		pipe, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		scan := bufio.NewScanner(pipe)
		ready := false
		for scan.Scan() {
			if strings.Contains(scan.Text(), "Ctrl+C") {
				ready = true
				break
			}
		}
		if !ready {
			_ = cmd.Wait()
			t.Fatal("external supervisor did not start")
		}
		if err := cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		_ = cmd.Wait()
		waitSiteStopped(t, root, site)
		runtimeStatusTest(t, root, false)
		testDoctor(t, root, true)
	})
}
