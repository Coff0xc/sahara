package app

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/narrative"
)

func TestSensorTLSInitDefaults(t *testing.T) {
	dir := testPrivateParent(t)
	env := filepath.Join(dir, ".env")
	if err := runInit([]string{"--output", env}, io.Discard, io.Discard); err != nil {
		t.Fatal("local initialization failed")
	}
	cfg, err := config.LoadDirectory(dir)
	if err != nil || cfg.SensorTLSCert != "" || cfg.SensorTLSKey != "" || cfg.SensorTLSCA != "" {
		t.Fatal("default initialization changed HTTP")
	}
	raw, err := os.ReadFile(env)
	if err != nil {
		t.Fatal("missing fixture environment")
	}
	defer clear(raw)
	for _, name := range []string{"TRAP_SENSOR_TLS_CERT", "TRAP_SENSOR_TLS_KEY", "TRAP_SENSOR_TLS_CA"} {
		if !bytes.Contains(raw, []byte("\n"+name+"=\n")) {
			t.Fatal("missing empty sensor TLS setting")
		}
	}
}

// Exercise the standalone service, including TLS preflight, node registration,
// portal caching, the read-only MCP handler and encrypted center observations.
// No external address, system certificate pool or existing site is used.
func TestSensorTLSLoopback(t *testing.T) {
	root, site := testLocalSite(t)
	center, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal("control fixture")
	}
	hub, err := control.New(t.Context(), center)
	if err != nil {
		t.Fatal("control unavailable")
	}
	defer hub.Close()
	policy, err := hub.Store.Policy(t.Context(), "")
	if err != nil {
		t.Fatal("policy unavailable")
	}
	if _, ok, err := hub.Store.ChangePolicy(t.Context(), model.PolicyChange{ExpectedVersion: policy.Version, Mode: "observe", TTLSeconds: 900}, ""); err != nil || !ok {
		t.Fatal("cannot set synthetic policy")
	}
	hubHTTP := httptest.NewServer(hub.Handler)
	defer hubHTTP.Close()
	cfg, err := site.roleConfig(root, "sensor")
	if err != nil {
		t.Fatal("sensor fixture")
	}
	cfg.StateDir = testPrivateParent(t)
	cfg.ControlURL = hubHTTP.URL
	cfg.MCPEnabled = true
	cfg.NarrativeProfile = narrative.ProfileOpsPortal
	pki := isolatedSensorPair(t, time.Now(), nil)
	cfg.SensorTLSCert, cfg.SensorTLSKey, cfg.SensorTLSCA = pki.SensorTLSCert, pki.SensorTLSKey, pki.SensorTLSCA
	if err := cfg.Validate(); err != nil {
		t.Fatal("bad test configuration")
	}
	reserved := wizardPort(t)
	addr := reserved.Addr().String()
	cfg.HTTPPort = reserved.Addr().(*net.TCPAddr).Port
	_ = reserved.Close()
	client, stop := runSensorTLSFixture(t, cfg, addr)
	defer stop()
	base := "https://" + addr
	const healthURL = "/_sensor/healthz"
	// Replace no files. Moving the synthetic key aside exercises a new
	// handshake without relying on a second read of the configured name.
	if os.Rename(cfg.SensorTLSKey, cfg.SensorTLSKey+".retired") != nil {
		t.Fatal("cannot isolate preflight material")
	}
	if _, err := loadSensorTLS(cfg); err == nil {
		t.Fatal("missing key should block the next restart")
	}
	if response, err := client.Get("http://" + addr + "/"); err == nil {
		response.Body.Close()
		if response.StatusCode != 400 {
			t.Fatal("HTTPS listener fell back to HTTP")
		}
	}
	exchange := func(path string, body []byte, headers map[string]string, status int) (http.Header, []byte) {
		t.Helper()
		method := "GET"
		if body != nil {
			method = "POST"
		}
		request, err := http.NewRequestWithContext(t.Context(), method, base+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal("invalid test request")
		}
		for key, value := range headers {
			request.Header.Set(key, value)
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal("loopback HTTPS exchange failed")
		}
		defer response.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(response.Body, 65537))
		if err != nil || len(raw) > 65536 || response.StatusCode != status || response.TLS == nil || len(response.TLS.VerifiedChains) != 1 {
			t.Fatalf("unexpected %s response (got %d, want %d)", method, response.StatusCode, status)
		}
		return response.Header, raw
	}
	_, page := exchange("/", nil, nil, 200)
	style := regexp.MustCompile(`/static/css/[a-zA-Z0-9.-]+\.css`).FindString(string(page))
	if style == "" {
		t.Fatal("synthetic portal stylesheet missing")
	}
	h, css := exchange(style, nil, nil, 200)
	if len(css) == 0 || h.Get("ETag") == "" {
		t.Fatal("HTTPS cache metadata missing")
	}
	_, cached := exchange(style, nil, map[string]string{"If-None-Match": h.Get("ETag")}, 304)
	if len(cached) > 0 {
		t.Fatal("unexpected cache body")
	}

	const version = "2026-07-28"
	const uri = "ops://staging/release"
	for i, method := range []string{"server/discover", "resources/list", "resources/read"} {
		params := map[string]any{"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": version, "io.modelcontextprotocol/clientCapabilities": map[string]any{}}}
		headers := map[string]string{"Accept": "application/json, text/event-stream", "Content-Type": "application/json", "Mcp-Method": method, "Mcp-Protocol-Version": version}
		if method == "resources/read" {
			params["uri"] = uri
			headers["Mcp-Name"] = uri
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": i + 1, "method": method, "params": params})
		h, raw := exchange("/mcp/readonly", body, headers, 200)
		var envelope struct {
			ID     int
			Error  json.RawMessage
			Result struct {
				SupportedVersions []string
				Resources         []struct{ URI string }
				Contents          []struct{ URI, Text string }
			}
		}
		if json.Unmarshal(raw, &envelope) != nil || envelope.ID != i+1 || envelope.Error != nil || h.Get("Mcp-Session-Id") != "" {
			t.Fatal("invalid MCP response")
		}
		result := envelope.Result
		switch method {
		case "server/discover":
			if len(result.SupportedVersions) != 1 || result.SupportedVersions[0] != version {
				t.Fatal("protocol version")
			}
		case "resources/list":
			if len(result.Resources) != 2 || result.Resources[0].URI != uri {
				t.Fatal("resource catalog")
			}
		case "resources/read":
			if len(result.Contents) != 1 || result.Contents[0].URI != uri || !strings.Contains(result.Contents[0].Text, "staging") {
				t.Fatal("resource read")
			}
		}
	}
	_, raw := exchange(healthURL, nil, nil, 200)
	var report struct{ MCP map[string]uint64 }
	if json.Unmarshal(raw, &report) != nil || report.MCP["readonly_accepted"] != 3 || report.MCP["recorded"] != 3 || report.MCP["queued"] != 0 {
		t.Fatal("MCP health differs from accepted samples")
	}
	var n int
	err = hub.Store.DB.QueryRow("SELECT count(*) FROM events e JOIN sessions s ON e.session_id=s.id JOIN event_evidence v ON v.event_id=e.id WHERE s.transport='http' AND s.sensor_id=? AND length(v.sealed)>0", cfg.SensorID).Scan(&n)
	if err != nil || n != 6 {
		t.Fatalf("wanted six synthetic observations, got %d", n)
	}

	// A restart on the same port with a new CA must require the new root
	// and must not replay any of the six previously accepted observations.
	stop()
	renewed := isolatedSensorPair(t, time.Now(), nil)
	cfg.SensorTLSCert, cfg.SensorTLSKey, cfg.SensorTLSCA = renewed.SensorTLSCert, renewed.SensorTLSKey, renewed.SensorTLSCA
	_, stopNew := runSensorTLSFixture(t, cfg, addr)
	defer stopNew()
	response, err := client.Get(base + healthURL)
	if response != nil {
		response.Body.Close()
	}
	var unknown x509.UnknownAuthorityError
	if !errors.As(err, &unknown) {
		t.Fatal("client using the retired root did not reject the new server certificate")
	}
	if hub.Store.DB.QueryRow("SELECT count(*) FROM events").Scan(&n) != nil || n != 6 {
		t.Fatal("unexpected event count after certificate rotation")
	}
}

func runSensorTLSFixture(t *testing.T, cfg config.Config, addr string) (*http.Client, func()) {
	t.Helper()
	roots, err := sensorTLSRoots(cfg.SensorTLSCA)
	if err != nil {
		t.Fatal("fixture CA unavailable")
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- serveSensor(ctx, cfg, addr) }()
	stop := sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("sensor stop: %v", err)
			}
		case <-time.After(16 * time.Second):
			t.Error("sensor shutdown timed out")
		}
	})
	t.Cleanup(stop)
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true, ForceAttemptHTTP2: true,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}},
		Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Cleanup(client.CloseIdleConnections)
	base := "https://" + addr
	const healthURL = "/_sensor/healthz"
	until := time.Now().Add(20 * time.Second)
	for {
		response, err := client.Get(base + healthURL)
		if err == nil {
			response.Body.Close()
			if response.StatusCode == 200 && response.TLS != nil {
				break
			}
		}
		if time.Now().After(until) {
			t.Fatal("registered HTTPS sensor unavailable")
		}
		time.Sleep(50 * time.Millisecond)
	}
	return client, stop
}
