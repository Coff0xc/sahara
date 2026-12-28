package lureproto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sensor"
)

const (
	statusWelcome = "220 print-queue status. Read only. Type HELP.\r\n"
	telnetWelcome = "\xff\xfb\x03\xff\xfd\x03" + statusWelcome + "\xff\xf9"
	telnetAccept  = "\xff\xfd\x03\xff\xfb\x03"
)

func statusFile(t *testing.T, raw string) string {
	t.Helper()
	dir, err := privatefile.MkdirTemp(t.TempDir(), "template")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "fixture.status.json")
	if err := privatefile.WriteExclusive(file, []byte(raw)); err != nil {
		t.Fatal(err)
	}
	return file
}

func statusServer(t *testing.T, runtime *sensor.Runtime, bind Bind, timeout time.Duration) *Server {
	t.Helper()
	s, err := Open(runtime, bind)
	if err != nil {
		t.Fatal(err)
	}
	if timeout != 0 {
		s.timeout = timeout
	}
	runtime.LureReport = s.Report
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		_ = s.Close()
		if err := <-done; err != nil {
			t.Error("status server", err)
		}
	})
	return s
}

func TestStatusTemplateValidation(t *testing.T) {
	summary, err := CheckStatusTemplate([]byte(sampleStatus))
	if err != nil || summary.Schema != statusSchema || summary.State != "ready" || summary.Components != 2 || len(summary.SHA256) != 64 {
		t.Fatal(summary, err)
	}
	compact := new(bytes.Buffer)
	if err = json.Compact(compact, []byte(sampleStatus)); err != nil {
		t.Fatal(err)
	}
	if fromFile, err := CheckStatusFile(statusFile(t, compact.String())); err != nil || fromFile != summary {
		t.Fatal("format changed identity", err)
	}
	for _, bad := range []string{
		"{}", "", sampleStatus + sampleStatus, strings.Repeat(" ", MaxStatusBytes+1), sampleStatus[:len(sampleStatus)-1] + `,"script":"ignored"}`,
		strings.Replace(sampleStatus, `"schema":`, `"schema":"old","schema":`, 1),
		strings.Replace(sampleStatus, `"service"`, `"Service"`, 1),
		strings.Replace(sampleStatus, "print-queue", "login", 1),
		strings.Replace(sampleStatus, "print-queue", "value\\r\\n", 1),
		strings.Replace(sampleStatus, "print-queue", "https://sample.invalid", 1),
		strings.Replace(sampleStatus, "1.4.0", "1.02.3", 1),
		strings.Replace(sampleStatus, "renderer", "scheduler", 1),
		strings.Replace(sampleStatus, "renderer", "{{state}}", 1),
		strings.Replace(sampleStatus, "renderer", "local/file", 1),
		strings.Replace(sampleStatus, "ready", "unknown", 1),
		strings.Replace(sampleStatus, `"jobs":0`, `"jobs":null`, 1),
		strings.Replace(sampleStatus, `"jobs":0`, `"jobs":7`, 1),
		strings.Replace(sampleStatus, `"jobs":0`, `"jobs":-1`, 1),
		strings.Replace(sampleStatus, `"capacity":6`, `"capacity":10001`, 1),
		strings.Replace(sampleStatus, `"capacity":6`, `"capacity":6,"output":"unlisted"`, 1),
	} {
		if _, err := CheckStatusTemplate([]byte(bad)); !errors.Is(err, ErrStatusTemplate) {
			t.Fatal("invalid template accepted")
		}
	}
	for _, file := range []string{"relative.status.json", statusFile(t, "{}"), statusFile(t, strings.Repeat(" ", 9000)), filepath.Join(t.TempDir(), "missing.status.json")} {
		if _, err := CheckStatusFile(file); err != ErrStatusTemplate {
			t.Fatal("invalid file accepted or path leak")
		}
	}
	t.Run("private path and redirected ancestors", func(t *testing.T) {
		base, err := privatefile.MkdirTemp(t.TempDir(), "paths")
		if err != nil {
			t.Fatal(err)
		}
		real := filepath.Join(base, "private source")
		leaf := filepath.Join(real, "状态 数据")
		if privatefile.Mkdir(real) != nil || privatefile.Mkdir(leaf) != nil {
			t.Fatal("cannot prepare private test directories")
		}
		for name, raw := range map[string]string{"v1": sampleStatus, "v2": sampleStatusV2} {
			path := filepath.Join(leaf, name+".status.json")
			if err := privatefile.WriteExclusive(path, []byte(raw)); err != nil {
				t.Fatal(err)
			}
			want, err := CheckStatusTemplate([]byte(raw))
			if err != nil {
				t.Fatal(err)
			}
			if got, err := CheckStatusFile(path); err != nil || got != want {
				t.Fatal("regular private path rejected", err)
			}
		}
		link := filepath.Join(base, "redirect")
		if err := os.Symlink(real, link); err != nil {
			t.Skip("symbolic link creation not available on this test host")
		}
		for _, name := range []string{"v1", "v2"} {
			redirected := filepath.Join(link, filepath.Base(leaf), name+".status.json")
			if privatefile.CheckDirectory(filepath.Dir(redirected)) != nil {
				t.Fatal("expected a real private immediate parent beyond the test link")
			}
			if got, err := CheckStatusFile(redirected); err != ErrStatusTemplate || got != (StatusSummary{}) {
				t.Fatal("redirected ancestor accepted or exposed template summary")
			}
		}
	})
	runtime, _ := lureRuntime(t)
	if s, err := Open(runtime, Bind{Status: "127.0.0.1:0"}); err != ErrStatusTemplate {
		if s != nil {
			s.Close()
		}
		t.Fatal("raw service without template")
	}
	runtime.Config.StatusTemplateFile = statusFile(t, "{}")
	if s, err := Open(runtime, Bind{Telnet: "127.0.0.1:0", FTP: "127.0.0.1:0"}); err != ErrStatusTemplate {
		if s != nil {
			s.Close()
		}
		t.Fatal("invalid template silently replaced")
	}
}

func TestTelnetBoundedNegotiationAndQueries(t *testing.T) {
	runtime, db := lureRuntime(t)
	s := statusServer(t, runtime, Bind{Telnet: "127.0.0.1:0"}, 0)
	conn := dial(t, s.Addr("telnet"))
	defer conn.Close()
	expectBytes(t, conn, telnetWelcome)
	// Bidirectional SGA accepted twice. No unsolicited echo or terminal
	// type, even when the client tries to enable otherwise common options.
	send(t, conn, telnetAccept+telnetAccept+"\xff\xfd\x01\xff\xfb\x18")
	expectBytes(t, conn, "\xff\xfc\x01\xff\xfe\x18")
	// A subnegotiation, escaped IAC and unrelated option can fragment a query.
	for _, part := range []string{"ST\xff", "\xfa\x18\x00hidden-term\xff", "\xff\xff", "\xf0ATx", "\xff\xf7US\r", "\n"} {
		send(t, conn, part)
	}
	expectBytes(t, conn, "200 print-queue state=ready components=2\r\n")
	send(t, conn, "discard\xff\xf8LiST\r\x00SHOW RENDERER\r\nSHOW missing\r\n")
	expectBytes(t, conn, "200 renderer scheduler\r\n200 renderer state=ready jobs=2 capacity=12\r\n404 Component unavailable.\r\n")
	send(t, conn, "\xff\xf6VERSION\nHELP\r\n")
	expectBytes(t, conn, "200 Online.\r\n200 print-queue 1.4.0\r\n200 HELP STATUS LIST SHOW <component> VERSION QUIT\r\n")
	send(t, conn, "\xff\xfe\x03\xff\xfc\x03STATUS\r\n")
	expectBytes(t, conn, "\xff\xfc\x03\xff\xfe\x03200 print-queue state=ready components=2\r\n\xff\xf9")
	send(t, conn, "QUIT\r\n")
	expectBytes(t, conn, "221 Bye.\r\n")
	expectClosed(t, conn)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	got := s.Stats()["telnet"]
	if got.Negotiations != 8 || got.Commands != 8 || got.Refused != 1 || got.Help != 1 || got.Show != 1 || got.List != 1 || got.Status != 2 || got.Version != 1 || got.Quit != 1 || got.Recorded+got.Queued+got.RecordErrors != 0 {
		t.Fatal("unexpected classifications", got)
	}
	var events int
	if err := db.DB.QueryRow("SELECT count(*) FROM events").Scan(&events); err != nil || events != 0 {
		t.Fatal("unexpected login", events, err)
	}
}

func TestStatusStaticTemplateHealthAndPrivacy(t *testing.T) {
	runtime, db := lureRuntime(t)
	var custom = strings.Replace(sampleStatus, "ready", "degraded", 1)
	path := statusFile(t, custom)
	runtime.Config.StatusTemplateFile = path
	s := statusServer(t, runtime, Bind{Telnet: "127.0.0.1:0", Status: "127.0.0.1:0"}, 0)
	// Replacing a template after startup must never alter active listeners.
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"telnet", "status"} {
		conn := dial(t, s.Addr(kind))
		if kind == "telnet" {
			expectBytes(t, conn, telnetWelcome)
			send(t, conn, telnetAccept)
		} else {
			expectBytes(t, conn, statusWelcome)
		}
		send(t, conn, "STATUS\r\nSHOW renderer\r\n")
		expectBytes(t, conn, "200 print-queue state=degraded components=2\r\n200 renderer state=degraded jobs=2 capacity=12\r\n")
		send(t, conn, "unknown hidden-input\r\nSTATUS\r\n")
		expectBytes(t, conn, "500 Unsupported query.\r\n")
		expectClosed(t, conn)
		conn.Close()
	}
	req := httptest.NewRequest("GET", "/_sensor/healthz", nil)
	req.RemoteAddr = "127.0.0.1:8100"
	response := httptest.NewRecorder()
	runtime.Handler().ServeHTTP(response, req)
	var status struct {
		Lures struct {
			Listeners map[string]ProtocolStats `json:"listeners"`
			Template  StatusSummary            `json:"status_template"`
		} `json:"lure_protocols"`
	}
	raw := response.Body.String()
	if json.Unmarshal(response.Body.Bytes(), &status) != nil || len(status.Lures.Listeners) != 2 || status.Lures.Template.State != "degraded" || status.Lures.Listeners["status"].Refused != 1 || status.Lures.Listeners["telnet"].Show != 1 {
		t.Fatal("health missing fixed counters")
	}
	for _, secret := range []string{"hidden-input", "renderer", "print-queue", "fixture.status.json"} {
		if strings.Contains(raw, secret) {
			t.Fatal("static service exposed user data")
		}
	}
	req.RemoteAddr = "192.0.2.8:8100"
	response = httptest.NewRecorder()
	runtime.Handler().ServeHTTP(response, req)
	if response.Code != 404 || strings.Contains(response.Body.String(), "lure_protocols") {
		t.Fatal("non-loopback health")
	}
	var events int
	if err := db.DB.QueryRow("SELECT count(*) FROM events").Scan(&events); err != nil || events != 0 {
		t.Fatal("unexpected login", events, err)
	}
	if n, err := runtime.Outbox.Pending(t.Context()); err != nil || n != 0 {
		t.Fatal("unexpected queued observation", n, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	snapshot := runtime.Traffic.Snapshot()
	if !snapshot.Valid("http") || len(snapshot) != 2 {
		t.Fatal("missing traffic summary")
	}
	for _, r := range snapshot {
		if r.Active != 0 || r.Received == 0 || r.Sent == 0 {
			t.Fatal("incorrect traffic summary", r)
		}
	}
}

func TestTelnetStatusLimitsAndPolicy(t *testing.T) {
	runtime, db := lureRuntime(t)
	runtime.Config.StatusTemplateFile = statusFile(t, sampleStatus)
	s := statusServer(t, runtime, Bind{Telnet: "127.0.0.1:0", Status: "127.0.0.1:0"}, 0)
	for _, entry := range []struct{ kind, payload, response string }{
		{"telnet", strings.Repeat("\xff\xf1", maxTelnetControls+1), ""},
		{"telnet", "\xff\xfa\x18" + strings.Repeat("x", maxSubnegotiation+1), ""},
		{"telnet", "\xff\xfa\x18\xff\xf1", "500 Invalid frame.\r\n"},
		{"telnet", "\xff\xff", "500 Invalid frame.\r\n"},
		{"telnet", "STAT\rX", "500 Invalid frame.\r\n"},
		{"telnet", "\xff\xf4", ""},
		{"telnet", strings.Repeat("x", maxLine-1), "500 Invalid frame.\r\n"},
		{"telnet", strings.Repeat("x\b", maxCommand/2), ""},
		{"status", "HELP\n", "500 Invalid frame.\r\n"},
		{"status", "HELP\x00\r\n", "500 Invalid frame.\r\n"},
		{"status", "SHOW a/b\r\n", "500 Unsupported query.\r\n"},
		{"status", "LOGIN\r\n", "500 Unsupported query.\r\n"},
		{"status", strings.Repeat("VERSION\r\n", maxCommands+1), strings.Repeat("200 print-queue 1.4.0\r\n", maxCommands)},
	} {
		c := dial(t, s.Addr(entry.kind))
		if entry.kind == "telnet" {
			expectBytes(t, c, telnetWelcome)
		} else {
			expectBytes(t, c, statusWelcome)
		}
		send(t, c, entry.payload)
		if entry.response != "" {
			expectBytes(t, c, entry.response)
		}
		expectClosed(t, c)
		c.Close()
	}
	a := dial(t, s.Addr("telnet"))
	defer a.Close()
	expectBytes(t, a, telnetWelcome)
	if _, _, err := db.ChangePolicy(t.Context(), model.PolicyChange{ExpectedVersion: 2, Mode: "paused", TTLSeconds: 900}, ""); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	send(t, a, "\xff\xf6")
	expectClosed(t, a)
	b := dial(t, s.Addr("status"))
	defer b.Close()
	expectClosed(t, b)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	stats := s.Stats()
	if stats["telnet"].Limited != 3 || stats["telnet"].Malformed != 4 || stats["status"].Limited != 1 || stats["status"].Malformed != 2 || stats["status"].Rejected != 1 || stats["telnet"].Rejected != 1 {
		t.Fatal(stats)
	}
	for _, row := range runtime.Traffic.Snapshot() {
		if row.Rejected != 1 || row.Limited != stats[row.Protocol].Limited {
			t.Fatal(row)
		}
	}
}

func TestTelnetTimeoutDrainAndRollback(t *testing.T) {
	runtime, _ := lureRuntime(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	if s, err := Open(runtime, Bind{FTP: addr, Telnet: addr}); err == nil {
		s.Close()
		t.Fatal("bind conflict allowed")
	}
	s := statusServer(t, runtime, Bind{Telnet: addr}, 250*time.Millisecond)
	conn := dial(t, addr)
	defer conn.Close()
	expectBytes(t, conn, telnetWelcome)
	send(t, conn, "\xff")
	expectClosed(t, conn)
	active := dial(t, addr)
	defer active.Close()
	expectBytes(t, active, telnetWelcome)
	send(t, active, "\xff\xfa")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, active)
	if p := s.Stats()["telnet"]; p.Active != 0 || p.TimedOut != 1 {
		t.Fatal(p)
	}
}

func TestTelnetRealClients(t *testing.T) {
	runStatusStandardClients(t, false)
}

func TestStatusV2RealClients(t *testing.T) {
	runStatusStandardClients(t, true)
}

func runStatusStandardClients(t *testing.T, timeline bool) {
	t.Helper()
	if os.Getenv("SAHARA_TEST_TELNET_CLIENTS") != "1" {
		t.Skip("set SAHARA_TEST_TELNET_CLIENTS=1 with curl Telnet and Python 3.12")
	}
	runtime, _ := lureRuntime(t)
	fixture := sampleStatus
	if timeline {
		fixture = sampleStatusV2
	}
	runtime.Config.StatusTemplateFile = statusFile(t, fixture)
	s := statusServer(t, runtime, Bind{Telnet: "127.0.0.1:0", Status: "127.0.0.1:0"}, 0)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	t.Run("Python", func(t *testing.T) {
		python := "python"
		if _, err := exec.LookPath(python); err != nil {
			python = "python3"
		}
		cmd := exec.CommandContext(ctx, python, "-I", "-B", "testdata/status_clients.py", s.Addr("telnet"), s.Addr("status"))
		if timeline {
			cmd.Args = append(cmd.Args, "v2")
		}
		standardClientVersion(t, cmd)
	})
	t.Run("Curl", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, "curl", "--disable", "--noproxy", "*", "--silent", "--show-error", "--max-time", "5", "telnet://"+s.Addr("telnet"))
		query, load := "STATUS\r\nSHOW renderer\r\nQUIT\r\n", "jobs=2 capacity=12"
		if timeline {
			query, load = "STATUS\r\nNEXT\r\nSHOW renderer\r\nPREV\r\nQUIT\r\n", "jobs=11 capacity=12"
		}
		cmd.Stdin = strings.NewReader(query)
		out, err := cmd.CombinedOutput()
		if err != nil || !bytes.Contains(out, []byte("state=ready components=2")) || !bytes.Contains(out, []byte(load)) || !bytes.Contains(out, []byte("221 Bye.")) ||
			timeline && (!bytes.Contains(out, []byte("phase=2/4 state=degraded")) || !bytes.Contains(out, []byte("phase=1/4 state=ready"))) {
			t.Fatal("local curl Telnet checks failed")
		}
		meta, err := exec.CommandContext(ctx, cmd.Path, "--disable", "--version").Output()
		parts := strings.Fields(string(meta))
		if err != nil || len(parts) < 2 || parts[0] != "curl" || len(parts[1]) > 20 || strings.Trim(parts[1], "0123456789.") != "" {
			t.Fatal("local curl checks did not provide a version")
		}
		t.Logf("curl %s", parts[1])
	})
	if n, err := runtime.Outbox.Pending(ctx); err != nil || n != 0 {
		t.Fatal("unexpected queued status observation", n, err)
	}
}
