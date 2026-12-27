package control

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/fleet"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/testutil"
)

func fleetConsoleFixture(t *testing.T) (*controlFixture, *httptest.Server, fleet.Plan, []string) {
	t.Helper()
	ca, cert := testutil.FleetTLS(t, time.Now())
	f := newControlFixtureWithConfig(t, func(c *config.Config) {
		c.ControlTLSCert = "fixture-cert"
		c.ControlTLSKey = "fixture-key"
	})
	hub := httptest.NewUnstartedServer(f.server.Handler)
	hub.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	hub.Config.TLSConfig = hub.TLS
	f.server.httpServer = hub.Config
	hub.StartTLS()
	t.Cleanup(hub.Close)
	p := fleet.Plan{Format: fleet.PlanFormat, CA: ca, Minutes: 10, Origin: hub.URL}
	var keys []string
	for _, id := range []string{"branch-a", "branch-b"} {
		key, recipient, err := fleet.GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key)
		p.Nodes = append(p.Nodes, fleet.Target{ID: id, Label: "办公室 " + id, Recipient: recipient})
	}
	return f, hub, p, keys
}

func TestFleetControl(t *testing.T) {
	f, hub, p, _ := fleetConsoleFixture(t)
	const root = "/api/v1/fleet/"
	if res := f.request(t, "POST", root+"prepare", f.admin, p); res.Code != 403 {
		t.Fatal("plaintext accepted", res.Code)
	}
	key := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Publisher))
	check := func(path string, body any, token, confirm string, expected int) []byte {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", hub.URL+root+path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		if confirm != "" {
			req.Header.Set("X-Sahara-Fleet-Confirm", confirm)
		}
		res := httptest.NewRecorder()
		f.server.Handler.ServeHTTP(res, req)
		if res.Code != expected {
			t.Fatalf("%s got %d want %d", path, res.Code, expected)
		}
		if expected < 400 && res.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("cacheable batch")
		}
		return res.Body.Bytes()
	}
	check("prepare", p, key, "", 403)
	check("prepare", p, f.node, "", 401)
	wrong := p
	wrong.Origin = "https://hub.example.invalid"
	check("prepare", wrong, f.admin, "", 422)
	wrong = p
	wrong.CA, _ = testutil.FleetTLS(t, time.Now())
	check("prepare", wrong, f.admin, "", 422)
	var b fleet.Batch
	raw := check("prepare", p, f.admin, "", 201)
	if err := json.Unmarshal(raw, &b); err != nil || !b.Match(p) || fleet.SHA256(bytes.TrimSpace(raw)) != b.Digest() {
		t.Fatal("invalid batch", err)
	}
	check("activate", b, f.admin, "", 409)
	check("activate", b, f.admin, b.Digest()+"0", 409)
	check("activate", b, key, b.Digest(), 403)
	changed := b
	changed.Nodes = append([]fleet.Delivery(nil), b.Nodes...)
	changed.Nodes[0].ID = "different"
	check("activate", changed, f.admin, changed.Digest(), 422)
	// Simulate a control restart with another trust root before activation.
	saved := f.server.httpServer
	_, newPair := testutil.FleetTLS(t, time.Now())
	f.server.httpServer = &http.Server{TLSConfig: &tls.Config{Certificates: []tls.Certificate{newPair}, MinVersion: tls.VersionTLS12}}
	check("activate", b, f.admin, b.Digest(), 422)
	f.server.httpServer = saved
	if !bytes.Contains(check("status", b, f.admin, "", 200), []byte(`"state":"prepared"`)) {
		t.Fatal("premature activation")
	}
	check("activate", b, f.admin, b.Digest(), 200)
	check("activate", b, f.admin, b.Digest(), 200)
	if !bytes.Contains(check("status", b, f.admin, "", 200), []byte(`"state":"active"`)) {
		t.Fatal("activation not durable")
	}
}

func TestFleetConsole(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for embedded console checks")
	}
	f, hub, p, keys := fleetConsoleFixture(t)
	p.Minutes = 60
	dir := t.TempDir()
	input, err := json.Marshal(map[string]any{"plan": p, "token": f.admin, "directory": dir})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), python, "-B", "testdata/fleet_console.py")
	cmd.Stdin = bytes.NewReader(input)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fleet console: %v\n%s", err, output)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "batch.fleet.json"))
	var b fleet.Batch
	if err != nil || json.Unmarshal(raw, &b) != nil || !b.Match(p) || b.Digest() != fleet.SHA256(raw) {
		t.Fatal("invalid downloaded archive")
	}
	for i, item := range b.Nodes {
		cipher, err := os.ReadFile(filepath.Join(dir, "node-"+item.ID+".fleet.age"))
		if err != nil || !bytes.Equal(cipher, item.Bundle) {
			t.Fatal("invalid downloaded device package")
		}
		bundle, err := fleet.Open(cipher, keys[i], item.SHA256, item.ID, hub.URL, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		identity, found, err := f.server.Registry.Authenticate(t.Context(), bundle.SensorToken)
		if err != nil || !found || identity.ID != item.ID || identity.EvidenceKey != bundle.EvidenceKey {
			t.Fatal("console-issued bundle not usable")
		}
	}
}
