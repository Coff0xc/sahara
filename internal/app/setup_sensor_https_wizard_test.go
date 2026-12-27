package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func checkWizardSensorHTTPS(t *testing.T, root string, site localSite, enabled bool) {
	t.Helper()
	manifest, err := os.ReadFile(filepath.Join(root, "site.json"))
	expected, marshalErr := json.MarshalIndent(site, "", "  ")
	if err != nil || marshalErr != nil || !bytes.Equal(manifest, append(expected, '\n')) {
		t.Fatal("site manifest format changed")
	}
	for _, role := range localRoles {
		cfg, err := site.roleConfig(root, role)
		if err != nil || cfg.ControlURL != "http://"+site.address("control") ||
			cfg.ControlTLSCert != "" || cfg.ControlTLSKey != "" || cfg.ControlCA != "" {
			t.Fatal("unexpected change to control TLS")
		}
		for name, ref := range map[string]string{
			"sensor-cert.pem": cfg.SensorTLSCert,
			"sensor-key.pem":  cfg.SensorTLSKey,
			"sensor-ca.pem":   cfg.SensorTLSCA,
		} {
			path := filepath.Join(root, role, name)
			_, err := os.Lstat(path)
			if enabled && role == "sensor" {
				if ref != path || err != nil {
					t.Fatal("sensor certificate reference missing")
				}
			} else if ref != "" || !errors.Is(err, os.ErrNotExist) {
				t.Fatal("TLS enabled without a sensor opt-in")
			}
		}
	}
}

func TestWizardSensorHTTPSSelection(t *testing.T) {
	request := func(t *testing.T, site localSite, action, extra string) []byte {
		body := wizardBody(t, action, site)
		if extra == "" {
			return body
		}
		return append(body[:len(body)-1], ","+extra+"}"...)
	}
	w := wizardFixture(t)
	site := wizardSite(t)
	for _, malformed := range []string{`"sensor_https":null`, `"sensor_https":1`, `"sensor_https":"true"`,
		`"SENSOR_HTTPS":true`, `"sensor_https":false,"sensor_https":true`, `"sensor_ca":"unused"`} {
		wizardResponse(t, w, wizardPOST(w, request(t, site, "create", malformed)), 400)
	}
	signed := request(t, site, "create", `"sensor_https":false`)
	tampered := wizardPOST(w, signed)
	tampered.Body = io.NopCloser(bytes.NewReader(bytes.Replace(signed, []byte("false"), []byte("true"), 1)))
	wizardResponse(t, w, tampered, 403)
	if _, err := os.Lstat(w.root); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid request created a site")
	}
	for _, tc := range []struct {
		name, extra string
		on, mcp     bool
	}{
		{"existing client", "", false, false},
		{"explicit off", `"sensor_https":false,"enable_mcp":true`, false, true},
		{"secure", `"sensor_https":true`, true, false},
		{"secure MCP", `"sensor_https":true,"enable_mcp":true`, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := wizardFixture(t)
			site := wizardSite(t)
			wizardResponse(t, w, wizardPOST(w, request(t, site, "check", tc.extra)), 200)
			if _, err := os.Lstat(w.root); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("port check wrote a certificate or site")
			}
			body := wizardResponse(t, w, wizardPOST(w, request(t, site, "create", tc.extra)), 201)
			if strings.TrimSpace(body) != `{"status":"created"}` {
				t.Fatal("unexpected wizard result")
			}
			checkWizardSensorHTTPS(t, w.root, site, tc.on)
			checkSetupMCP(t, w.root, site, tc.mcp)
			wizardResponse(t, w, wizardPOST(w, request(t, site, "create", "")), 410)
			checkWizardSensorHTTPS(t, w.root, site, tc.on)
		})
	}
}

func TestWizardSensorHTTPSBrowser(t *testing.T) {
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
	cmd.Env = append(os.Environ(), "SAHARA_WIZARD_SENSOR_HTTPS=yes", "SAHARA_CHECK_PERSONAL=no", "SAHARA_WIZARD_PREVIEW_DIR=")
	cmd.Stdin = strings.NewReader(fmt.Sprintf("%s\n%d %d %d %d\n", link, site.Control, site.HTTP, site.SSH, busy.Addr().(*net.TCPAddr).Port))
	if output, err := cmd.CombinedOutput(); err != nil {
		_, key, _ := strings.Cut(link, "#")
		t.Fatalf("browser: %v\n%s", err, strings.ReplaceAll(string(output), key, "[private]"))
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal("wizard failed after HTTPS selection")
		}
	case <-ctx.Done():
		t.Fatal("wizard timed out after HTTPS selection")
	}
	checkWizardSensorHTTPS(t, root, site, true)
	checkSetupMCP(t, root, site, true)
}
