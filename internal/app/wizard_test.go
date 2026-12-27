package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

func wizardTestRoot(t *testing.T) string {
	t.Helper()
	for _, key := range []string{"TRAP_AIDECOY_DATABASE", "TRAP_AIDECOY_GATEWAY", "TRAP_AIDECOY_EVIDENCE_KEY"} {
		t.Setenv(key, "")
	}
	return filepath.Join(t.TempDir(), "新站点 #1")
}

func wizardFixture(t *testing.T) *setupWizard {
	t.Helper()
	root := wizardTestRoot(t)
	parent, err := os.Stat(filepath.Dir(root))
	if err != nil {
		t.Fatal(err)
	}
	return newSetupWizard(root, parent, "127.0.0.1:14123")
}

func wizardPort(t *testing.T) net.Listener {
	t.Helper()
	// A test site closes these reservations before slow archive operations
	// and then binds the same ports again to prove it is offline. Avoid the
	// usual OS ephemeral range used by unrelated HTTP and TLS test clients.
	for range 32 {
		var b [2]byte
		if _, err := rand.Read(b[:]); err != nil {
			t.Fatal(err)
		}
		port := 16384 + (int(b[0])<<8|int(b[1]))%14000
		if l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			return l
		}
	}
	t.Fatal("no loopback test port could be reserved")
	return nil
}

func wizardSite(t *testing.T) localSite {
	t.Helper()
	site := localSite{Format: localSiteFormat, NodeID: "guest-01"}
	for _, p := range []*int{&site.Control, &site.HTTP, &site.SSH} {
		listener := wizardPort(t)
		defer listener.Close()
		*p = listener.Addr().(*net.TCPAddr).Port
	}
	return site
}

func wizardBody(t *testing.T, action string, site localSite) []byte {
	t.Helper()
	var nonce [16]byte
	_, _ = rand.Read(nonce[:])
	b, err := json.Marshal(wizardRequest{Action: action, Nonce: hex.EncodeToString(nonce[:]), Node: site.NodeID, Control: site.Control, HTTP: site.HTTP, SSH: site.SSH})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func wizardPOST(w *setupWizard, body []byte) *http.Request {
	r := httptest.NewRequest("POST", "/api/site", bytes.NewReader(body))
	r.Host = w.host
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "http://"+w.host)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	mac := hmac.New(sha256.New, w.key[:])
	_, _ = mac.Write(body)
	r.Header.Set("X-Sahara-Proof", hex.EncodeToString(mac.Sum(nil)))
	return r
}

func wizardResponse(t *testing.T, w *setupWizard, r *http.Request, status int) string {
	t.Helper()
	rec := httptest.NewRecorder()
	w.ServeHTTP(rec, r)
	if rec.Code != status {
		t.Fatalf("expected HTTP %d, got %d", status, rec.Code)
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Referrer-Policy") != "no-referrer" ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") || rec.Header().Get("Set-Cookie") != "" {
		t.Fatal("missing private response headers")
	}
	body := rec.Body.String()
	for _, private := range []string{w.root, hex.EncodeToString(w.key[:]), "TRAP_", ".env"} {
		if strings.Contains(body, private) {
			t.Fatal("private detail in browser response")
		}
	}
	return body
}

func TestWizardOriginAndOneUse(t *testing.T) {
	w := wizardFixture(t)
	for _, path := range []string{"/", "/site.css", "/wizard.js"} {
		r := httptest.NewRequest("GET", path, nil)
		r.Host = w.host
		if wizardResponse(t, w, r, 200) == "" {
			t.Fatal("empty asset")
		}
	}
	site := wizardSite(t)
	body := wizardBody(t, "check", site)
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Host = "localhost:14123" },
		func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:14124") },
		func(r *http.Request) { r.Header.Del("Origin") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		func(r *http.Request) { r.Header.Del("X-Sahara-Proof") },
		func(r *http.Request) { r.Header.Set("X-Sahara-Proof", "01") },
		func(r *http.Request) {
			r.Body = io.NopCloser(bytes.NewReader(bytes.ReplaceAll(body, []byte("check"), []byte("create"))))
		},
	} {
		r := wizardPOST(w, body)
		change(r)
		wizardResponse(t, w, r, 403)
	}
	wizardResponse(t, w, wizardPOST(w, bytes.Repeat([]byte("a"), 1025)), 413)
	unknown := append(bytes.Clone(body[:len(body)-1]), ",\"site\":\"other\"}"...)
	wizardResponse(t, w, wizardPOST(w, unknown), 400)
	wizardResponse(t, w, wizardPOST(w, body), 200)
	wizardResponse(t, w, wizardPOST(w, body), 409)
	w.expires = time.Now().Add(-time.Second)
	wizardResponse(t, w, wizardPOST(w, wizardBody(t, "create", site)), 410)
	if _, err := os.Lstat(w.root); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("validation unexpectedly wrote a site")
	}
}

func TestWizardCreateAndRetry(t *testing.T) {
	w := wizardFixture(t)
	send := func(action string, site localSite, code int) string {
		t.Helper()
		return wizardResponse(t, w, wizardPOST(w, wizardBody(t, action, site)), code)
	}
	busy := wizardPort(t)
	defer busy.Close()
	site := wizardSite(t)
	bad := site
	bad.NodeID = "bad id"
	send("check", bad, 422)
	bad = site
	bad.SSH = site.HTTP
	send("create", bad, 422)
	bad.SSH = busy.Addr().(*net.TCPAddr).Port
	if !strings.Contains(send("create", bad, 409), "terminal") {
		t.Fatal("wrong conflict")
	}
	send("check", site, 200)
	if _, err := os.Lstat(w.root); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected write during checks")
	}
	if got := send("create", site, 201); !strings.Contains(got, "created") {
		t.Fatal("doctor did not pass")
	}
	select {
	case <-w.done:
	default:
		t.Fatal("handler did not signal completion")
	}
	send("create", site, 410)
	got, err := readLocalSite(w.root)
	if err != nil || site != got {
		t.Fatalf("wrong site: %+v %v", got, err)
	}
	testDoctor(t, w.root, true)
}

func TestWizardRefusesExistingAndLateDirectories(t *testing.T) {
	w := wizardFixture(t)
	if err := os.Mkdir(w.root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := runWizard(t.Context(), []string{"--site", w.root}, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted existing empty directory")
	}
	wizardResponse(t, w, wizardPOST(w, wizardBody(t, "create", wizardSite(t))), 409)
	if entries, err := os.ReadDir(w.root); err != nil || len(entries) != 0 {
		t.Fatal("late directory modified")
	}
	if err := runWizard(t.Context(), nil, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted implicit directory")
	}
}

type wizardURLWriter struct{ url chan string }

func (out wizardURLWriter) Write(data []byte) (int, error) {
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "http://127.0.0.1:") {
			out.url <- line
		}
	}
	return len(data), nil
}

func launchTestWizard(t *testing.T, ctx context.Context, root string) (string, <-chan error) {
	t.Helper()
	writer := wizardURLWriter{url: make(chan string, 1)}
	done := make(chan error, 1)
	go func() { done <- Run(ctx, []string{"wizard", "--site", root}, writer, io.Discard) }()
	select {
	case link := <-writer.url:
		return link, done
	case err := <-done:
		t.Fatal(err)
	case <-time.After(4 * time.Second):
		t.Fatal("no wizard launch link")
	}
	return "", done
}

func TestWizardLocalServerCancellation(t *testing.T) {
	root := wizardTestRoot(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	link, done := launchTestWizard(t, ctx, root)
	url, fragment, _ := strings.Cut(link, "#")
	if len(fragment) != 64 {
		t.Fatal("missing private launch fragment")
	}
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	response, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatal(response.Status)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("cancel did not stop wizard")
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created site on cancel")
	}
}

func TestWizardBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for Playwright browser tests")
	}
	root := wizardTestRoot(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	link, done := launchTestWizard(t, ctx, root)
	busy := wizardPort(t)
	defer busy.Close()
	site := wizardSite(t)
	cmd := exec.CommandContext(ctx, python, "-I", "-B", "wizardweb/browser.py")
	cmd.Stdin = strings.NewReader(fmt.Sprintf("%s\n%d %d %d %d\n", link, site.Control, site.HTTP, site.SSH, busy.Addr().(*net.TCPAddr).Port))
	if out, err := cmd.CombinedOutput(); err != nil {
		_, key, _ := strings.Cut(link, "#")
		t.Fatalf("browser: %v\n%s", err, strings.ReplaceAll(string(out), key, "[private]"))
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("wizard stayed open after setup")
	}
	if got, err := readLocalSite(root); err != nil || got != site {
		t.Fatalf("wrong site %+v: %v", got, err)
	}
	if cfg, err := site.roleConfig(root, "control"); err != nil || !cfg.RequireEvidenceApproval {
		t.Fatal("wizard failed to activate strict evidence policy", err)
	}
	if cfg, err := site.roleConfig(root, "sensor"); err != nil || !cfg.MCPEnabled || cfg.MCPRestoreEnabled {
		t.Fatal("wizard failed to activate only the selected MCP catalog", err)
	}
	testDoctor(t, root, true)
}
