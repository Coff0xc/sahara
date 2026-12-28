package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/lureproto"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

func TestStatusTemplateOfflineCLI(t *testing.T) {
	testStatusTemplateOffline(t, "--sample")
}

func TestStatusTemplateV2OfflineCLI(t *testing.T) {
	testStatusTemplateOffline(t, "--sample-v2")
}

func testStatusTemplateOffline(t *testing.T, option string) {
	t.Helper()
	var sample bytes.Buffer
	if err := Run(t.Context(), []string{"status-template", option}, &sample, io.Discard); err != nil {
		t.Fatal(err)
	}
	raw := bytes.Clone(sample.Bytes())
	dir, err := privatefile.MkdirTemp(t.TempDir(), "fixtures")
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "private-name.status.json")
	if err := privatefile.WriteExclusive(name, sample.Bytes()); err != nil {
		t.Fatal(err)
	}
	var file, stdin bytes.Buffer
	if err := Run(t.Context(), []string{"status-template", "--file", name}, &file, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := runStatusTemplate(nil, &sample, &stdin, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(file.Bytes(), stdin.Bytes()) || !strings.Contains(file.String(), `"components":2`) || strings.Contains(file.String(), "private-name") || strings.Contains(file.String(), "print-queue") {
		t.Fatal("unsafe or inconsistent preflight")
	}
	if option == "--sample-v2" && (!strings.Contains(file.String(), `"phases":4`) || !strings.Contains(file.String(), `"worst_state":"degraded"`)) {
		t.Fatal("missing v2 metadata")
	}
	for _, size := range []int{lureproto.MaxStatusBytes, lureproto.MaxStatusBytes + 1} {
		body := append(bytes.Clone(raw), bytes.Repeat([]byte(" "), size-len(raw))...)
		path := filepath.Join(dir, strconv.Itoa(size)+".status.json")
		if err := privatefile.WriteExclusive(path, body); err != nil {
			t.Fatal(err)
		}
		var fromFile, fromReader, diagnostics bytes.Buffer
		errFile := runStatusTemplate([]string{"--file", path}, nil, &fromFile, &diagnostics)
		errReader := runStatusTemplate(nil, bytes.NewReader(body), &fromReader, &diagnostics)
		if size == lureproto.MaxStatusBytes {
			if errFile != nil || errReader != nil || !bytes.Equal(file.Bytes(), fromFile.Bytes()) || !bytes.Equal(file.Bytes(), fromReader.Bytes()) || diagnostics.Len() != 0 {
				t.Fatal("template at the exact byte limit did not produce the original summary")
			}
		} else if !errors.Is(errFile, lureproto.ErrStatusTemplate) || !errors.Is(errReader, lureproto.ErrStatusTemplate) || fromFile.Len() != 0 || fromReader.Len() != 0 || diagnostics.Len() != 0 {
			t.Fatal("oversized template yielded a partial summary or disclosed input")
		}
	}
	for _, input := range []io.Reader{nil, io.MultiReader(bytes.NewReader(raw), iotest.ErrReader(io.ErrUnexpectedEOF))} {
		var out, diagnostics bytes.Buffer
		if err := runStatusTemplate(nil, input, &out, &diagnostics); !errors.Is(err, lureproto.ErrStatusTemplate) || out.Len() != 0 || diagnostics.Len() != 0 {
			t.Fatal("missing or interrupted input yielded a partial summary")
		}
	}
	for _, args := range [][]string{nil, {"--sample", "--file", name}, {"--sample-v2", "--sample"}, {"--sample-v2", "--file", name}, {"--file", ""}, {"--file", "private-name.status.json"}, {"--private-name"}, {"private-name"}} {
		var out, diagnostic bytes.Buffer
		err := runStatusTemplate(args, strings.NewReader(strings.Repeat("private-name", 999)), &out, &diagnostic)
		if err == nil || out.Len() != 0 || strings.Contains(diagnostic.String()+err.Error(), "private-name") {
			t.Fatal("content or option leak")
		}
	}
}

func TestStatusTemplateManagedSiteRejects(t *testing.T) {
	root, site := testLocalSite(t)
	env, err := os.OpenFile(filepath.Join(root, "sensor", ".env"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = env.WriteString("\nTRAP_TELNET_PORT=10023\n")
	if env.Close() != nil || err != nil {
		t.Fatal(err)
	}
	if _, err = site.roleConfig(root, "sensor"); err == nil {
		t.Fatal("managed profile enabled added listener")
	}
	if _, err = createSiteSnapshot(t.Context(), root, filepath.Join(siteSnapshotFolder(t), "site.age"), "unused"); err == nil {
		t.Fatal("managed backup enabled extra listener")
	}
}

func TestStatusTemplateSensorAndHealth(t *testing.T) {
	testStatusTemplateLive(t, false)
}

func TestStatusTemplateV2SensorAndHealth(t *testing.T) {
	testStatusTemplateLive(t, true)
}

func testStatusTemplateLive(t *testing.T, timeline bool) {
	t.Helper()
	// Isolate the registered node from the setup profile. All endpoints
	// and identities are temporary local test material.
	root, site := testLocalSite(t)
	hubConfig, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	hub, err := control.New(t.Context(), hubConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	p, err := hub.Store.Policy(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, changed, err := hub.Store.ChangePolicy(t.Context(), model.PolicyChange{ExpectedVersion: p.Version, Mode: "observe", TTLSeconds: 900}, ""); err != nil || !changed {
		t.Fatal("policy", err)
	}
	controlHTTP := httptest.NewServer(hub.Handler)
	defer controlHTTP.Close()
	c, err := site.roleConfig(root, "sensor")
	if err != nil {
		t.Fatal(err)
	}
	state, err := privatefile.MkdirTemp(t.TempDir(), "standalone")
	if err != nil {
		t.Fatal(err)
	}
	c.StateDir = state
	c.ControlURL = controlHTTP.URL
	c.StatusTemplateFile = filepath.Join(state, "synthetic.status.json")
	option := "--sample"
	if timeline {
		option = "--sample-v2"
	}
	var sample, preflight bytes.Buffer
	if err = Run(t.Context(), []string{"status-template", option}, &sample, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err = privatefile.WriteExclusive(c.StatusTemplateFile, sample.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err = Run(t.Context(), []string{"status-template", "--file", c.StatusTemplateFile}, &preflight, io.Discard); err != nil {
		t.Fatal(err)
	}
	var expected lureproto.StatusSummary
	if err = json.Unmarshal(preflight.Bytes(), &expected); err != nil || len(expected.SHA256) != 64 {
		t.Fatal("missing preflight digest", err)
	}
	if timeline && expected.Phases != 4 {
		t.Fatal("expected four phases")
	}
	var held []net.Listener
	for _, target := range []*int{&c.HTTPPort, &c.TelnetPort, &c.StatusPort} {
		l := wizardPort(t)
		held = append(held, l)
		*target = l.Addr().(*net.TCPAddr).Port
	}
	for _, l := range held {
		l.Close()
	}
	addr := func(port int) string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) }
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- serveSensor(ctx, c, addr(c.HTTPPort)) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error("stop", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("shutdown timeout")
		}
	}()
	client := http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	health := func() map[string]lureproto.ProtocolStats {
		var report struct {
			Lures struct {
				Listeners map[string]lureproto.ProtocolStats `json:"listeners"`
				Template  lureproto.StatusSummary            `json:"status_template"`
			} `json:"lure_protocols"`
		}
		response, err := client.Get("http://" + addr(c.HTTPPort) + "/_sensor/healthz")
		if err != nil {
			return nil
		}
		defer response.Body.Close()
		if response.StatusCode != 200 || json.NewDecoder(response.Body).Decode(&report) != nil {
			return nil
		}
		if len(report.Lures.Listeners) == 2 && report.Lures.Template != expected {
			t.Fatal("live template does not match preflight")
		}
		return report.Lures.Listeners
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(health()) != 2 {
		if time.Now().After(deadline) {
			t.Fatal("health unavailable")
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, port := range []int{c.TelnetPort, c.StatusPort} {
		conn, err := net.DialTimeout("tcp", addr(port), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		query := "STATUS\r\nQUIT\r\n"
		if timeline {
			query = "STATUS\r\nPHASE\r\nNEXT\r\nSHOW renderer\r\nPREV\r\nQUIT\r\n"
		}
		_, _ = io.WriteString(conn, query)
		data, err := io.ReadAll(io.LimitReader(conn, 512))
		conn.Close()
		if err != nil || !bytes.Contains(data, []byte("state=ready components=2")) || !bytes.Contains(data, []byte("221 Bye.")) {
			t.Fatal("status endpoint", err)
		}
		if timeline && (!bytes.Contains(data, []byte("phase=2/4 state=degraded")) || !bytes.Contains(data, []byte("jobs=11 capacity=12"))) {
			t.Fatal("missing v2 response")
		}
	}
	stats := health()
	if stats["telnet"].Status != 1 || stats["status"].Quit != 1 {
		t.Fatal("missing live status counters")
	}
	if timeline {
		for _, protocol := range []string{"telnet", "status"} {
			p := stats[protocol]
			if p.Phase != 1 || p.Next != 1 || p.Prev != 1 || p.Show != 1 || p.Quit != 1 {
				t.Fatal("missing v2 counters", protocol)
			}
		}
	}
	var n int
	if err := hub.Store.DB.QueryRow("SELECT count(*) FROM events").Scan(&n); err != nil || n != 0 {
		t.Fatal("unexpected center observation", n, err)
	}
}
