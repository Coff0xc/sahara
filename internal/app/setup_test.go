package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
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
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

func testLocalSite(t *testing.T) (string, localSite) {
	t.Helper()
	for _, key := range []string{"TRAP_AIDECOY_DATABASE", "TRAP_AIDECOY_GATEWAY", "TRAP_AIDECOY_EVIDENCE_KEY"} {
		t.Setenv(key, "")
	}
	root := filepath.Join(t.TempDir(), "本机 #1")
	args := []string{"setup", "--site", root, "--node-id", "offline-1", "--json"}
	for _, flag := range []string{"--control-port", "--http-port", "--ssh-port"} {
		l := wizardPort(t)
		defer l.Close()
		args = append(args, flag, strconv.Itoa(l.Addr().(*net.TCPAddr).Port))
	}
	var out bytes.Buffer
	if err := Run(t.Context(), args, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	site, err := readLocalSite(root)
	if err != nil {
		t.Fatal(err)
	}
	var printed localSite
	if err := json.Unmarshal(out.Bytes(), &printed); err != nil || site != printed || site.NodeID != "offline-1" {
		t.Fatal("setup did not return its public manifest")
	}
	for _, role := range localRoles {
		cfg, err := site.roleConfig(root, role)
		if err != nil {
			t.Fatal(role, err)
		}
		if role != "control" && (cfg.SSHRecording || cfg.AdminToken != "" || cfg.AuditKey != "" || cfg.ApproverToken != "") {
			t.Fatal("wrong role defaults")
		}
		for _, secret := range []string{cfg.AdminToken, cfg.SensorToken, cfg.PrivacyKey, cfg.AuditKey, cfg.ApproverToken, cfg.EvidenceKey} {
			if secret != "" && strings.Contains(out.String(), secret) {
				t.Fatal("setup leaked a secret")
			}
		}
	}
	return root, site
}

func testDoctor(t *testing.T, dir string, wantPass bool) doctorReport {
	t.Helper()
	var out bytes.Buffer
	err := Run(t.Context(), []string{"doctor", "--site", dir, "--json"}, &out, io.Discard)
	var report doctorReport
	if json.Unmarshal(out.Bytes(), &report) != nil || report.Passed != wantPass || (err == nil) != wantPass || report.Version != control.Version || report.ControlSchema != store.SchemaVersion {
		t.Fatalf("unexpected preflight status, checks=%v err=%v", report.Checks, err)
	}
	if strings.Contains(out.String(), dir) || strings.Contains(out.String(), "SYNTHETIC-PRIVATE-DATA") {
		t.Fatal("preflight did not redact local information")
	}
	return report
}

func TestSetupAndDoctorReadOnly(t *testing.T) {
	t.Setenv("TRAP_ADMIN_TOKEN", "SYNTHETIC-PRIVATE-DATA")
	t.Setenv("TRAP_SSH_PORT", "invalid")
	t.Setenv("SAHARA_BIND", "0.0.0.0")
	root, site := testLocalSite(t)
	path := filepath.Join(root, "control", "control.db")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), []string{"setup", "--site", root}, io.Discard, io.Discard); err == nil {
		t.Fatal("overwrote an existing site")
	}
	report := testDoctor(t, root, true)
	if report.DatabaseSchema != store.SchemaVersion {
		t.Fatal("database schema not read")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) || !cleanLocalDatabase(path) {
		t.Fatal("preflight modified the control database or sidecars")
	}
	for _, args := range [][]string{
		{"serve", "sensor", "--site", root, "--host", "0.0.0.0"},
		{"serve", "control", "--site", root, "--state-dir", root},
		{"serve", "agent", "--site", root},
		{"serve", "sensor", "--site", ""},
	} {
		if err := Run(t.Context(), args, io.Discard, io.Discard); err == nil {
			t.Fatal("accepted unsupported local service overrides")
		}
	}
	occupied, err := net.Listen("tcp4", site.address("sensor"))
	if err != nil {
		t.Fatal(err)
	}
	recheck := testDoctor(t, root, false)
	occupied.Close()
	if !hasDoctorCheck(recheck, "sensor.listener", "fail") {
		t.Fatal("busy sensor port not identified")
	}
	if err := privatefile.WriteExclusive(path+"-wal", []byte("SYNTHETIC-PRIVATE-DATA")); err != nil {
		t.Fatal(err)
	}
	if !hasDoctorCheck(testDoctor(t, root, false), "database", "fail") {
		t.Fatal("ignored active database sidecar")
	}
	if err := os.Remove(path + "-wal"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	testDoctor(t, root, false)
	if err := Run(t.Context(), []string{"serve", "control", "--site", root}, io.Discard, io.Discard); err == nil {
		t.Fatal("silently initialized a missing database")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created missing database")
	}
}

func TestDoctorRequiresExclusiveStoppedSiteLease(t *testing.T) {
	root, site := testLocalSite(t)
	path := filepath.Join(root, "control", "control.db")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		name string
		hold func() (func(), error)
	}{
		{"supervisor between role startups", func() (func(), error) { return lockSupervisor(root, true) }},
		{"maintenance writer without listeners", func() (func(), error) { return lockSiteManifest(root, false) }},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			lease, err := fixture.hold()
			if err != nil {
				t.Fatal(err)
			}
			defer lease()
			// All real role ports are free while the legitimate owner holds
			// the site. Port availability alone cannot authorize an immutable
			// read of a database that a maintenance process may still write.
			ports, err := reserveSite(site)
			if err != nil {
				t.Fatal("fixture ports should be available", err)
			}
			ports()
			report := testDoctor(t, root, false)
			if !hasDoctorCheck(report, "site.ownership", "fail") || hasDoctorCheck(report, "database.audit", "pass") || report.DatabaseSchema != 0 {
				t.Fatal("offline diagnostic certified a site held by another legitimate owner")
			}
		})
	}
	recovered := testDoctor(t, root, true)
	if !hasDoctorCheck(recovered, "site.ownership", "pass") || !hasDoctorCheck(recovered, "database.audit", "pass") {
		t.Fatal("offline diagnostic failed to recover after releasing ownership")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) || !cleanLocalDatabase(path) {
		t.Fatal("diagnostic changed the authoritative database or its sidecars")
	}
}

func TestDoctorRefusesMissingControlAuthority(t *testing.T) {
	root, site := testLocalSite(t)
	hub, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(hub.StateDir, "control.db")
	s, err := store.Open(t.Context(), path, hub.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec("DELETE FROM policy"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	report := testDoctor(t, root, false)
	if !hasDoctorCheck(report, "database.authority", "fail") {
		t.Fatal("missing policy was not reported as a control authority failure")
	}
	db, err := snapshotDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var rows int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM policy").Scan(&rows); err != nil || rows != 0 {
		t.Fatal("diagnostic regenerated missing state", rows, err)
	}
}

func hasDoctorCheck(report doctorReport, name, status string) bool {
	for _, check := range report.Checks {
		if check.Name == name && check.Status == status {
			return true
		}
	}
	return false
}

func TestSetupCancellationAndValidation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new-site")
	for _, args := range [][]string{
		{"--control-port", "8080"}, {"--http-port", "0"}, {"--ssh-port", "65536"}, {"--node-id", "bad id"}, {"--interactive", "--json"}, {"--interactive"},
	} {
		if err := runSetup(t.Context(), append([]string{"--site", dir}, args...), strings.NewReader("\n\n\n\n\nno\n"), io.Discard, io.Discard); err == nil {
			t.Fatal("invalid or canceled setup succeeded")
		}
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("created state before confirmation")
		}
	}
	t.Setenv("TRAP_AIDECOY_GATEWAY", "SYNTHETIC-PRIVATE-DATA")
	if err := Run(t.Context(), []string{"setup", "--site", dir}, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted external AI journal configuration")
	}
}

func TestDoctorReportsDriftAndRejectedRegistration(t *testing.T) {
	root, site := testLocalSite(t)
	cfg, err := site.roleConfig(root, "sensor")
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"sensor", "terminal"} {
		path := filepath.Join(root, role, ".env")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, bytes.ReplaceAll(raw, []byte(cfg.SensorToken), []byte(strings.Repeat("SYNTHETIC-PRIVATE-DATA", 3))), 0o600); err != nil {
			t.Fatal(err)
		}
		field := "cross_role"
		if role == "terminal" {
			field = "node.registration"
		}
		if !hasDoctorCheck(testDoctor(t, root, false), field, "fail") {
			t.Fatalf("missed %s error", field)
		}
	}
}

func TestDoctorLocalCertificate(t *testing.T) {
	dir := t.TempDir()
	server := httptest.NewTLSServer(http.NotFoundHandler())
	pair := server.TLS.Certificates[0]
	server.Close()
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{ControlTLSCert: filepath.Join(dir, "cert.pem"), ControlTLSKey: filepath.Join(dir, "key.pem")}
	if err := privatefile.WriteExclusive(cfg.ControlTLSCert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})); err != nil {
		t.Fatal(err)
	}
	if err := privatefile.WriteExclusive(cfg.ControlTLSKey, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})); err != nil {
		t.Fatal(err)
	}
	node := config.Config{ControlCA: cfg.ControlTLSCert}
	var report doctorReport
	report.inspectTLS(cfg, node, node)
	if !hasDoctorCheck(report, "control.tls", "pass") {
		t.Fatal(report.Checks)
	}
	report.inspectTLS(cfg, node, config.Config{})
	if !hasDoctorCheck(report, "control.tls", "fail") {
		t.Fatal("accepted a missing CA for the second collector")
	}
}

func TestSetupStartsRegisteredLoopbackServices(t *testing.T) {
	root, site := testLocalSite(t)
	// Services must load their own site profiles despite unrelated shell defaults.
	t.Setenv("TRAP_CONTROL_URL", "invalid")
	t.Setenv("TRAP_STATE_DIR", filepath.Join(t.TempDir(), "ambient"))
	t.Setenv("SAHARA_BIND", "invalid")
	start := func(role string) func() {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- Run(ctx, []string{"serve", role, "--site", root}, io.Discard, io.Discard) }()
		stopped := false
		stop := func() {
			if stopped {
				return
			}
			stopped = true
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("stop %s: %v", role, err)
				}
			case <-time.After(20 * time.Second):
				t.Errorf("shutdown timeout: %s", role)
			}
		}
		t.Cleanup(stop)
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case err := <-done:
				stopped = true
				cancel()
				t.Fatalf("early exit %s: %v", role, err)
			default:
			}
			var err error
			if role == "terminal" {
				err = Run(t.Context(), []string{"terminal-health", "--state-dir", filepath.Join(root, "terminal")}, io.Discard, io.Discard)
			} else {
				path := map[string]string{"control": "/readyz", "sensor": "/_sensor/healthz"}[role]
				err = Run(t.Context(), []string{"health", "--url", "http://" + site.address(role) + path}, io.Discard, io.Discard)
			}
			if err == nil {
				return stop
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("%s did not become ready", role)
		return nil
	}
	stopHub := start("control")
	stopHTTP := start("sensor")
	t.Setenv("TRAP_CONTROL_URL", "http://"+site.address("control"))
	stopSSH := start("terminal")
	testExistingSiteLiveStatus(t, root)
	client := http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Get("http://" + site.address("sensor") + "/")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	client.CloseIdleConnections()
	if res.StatusCode >= 500 {
		t.Fatalf("HTTP service unavailable %d", res.StatusCode)
	}
	stopSSH()
	stopHTTP()
	stopHub()
	testDoctor(t, root, true)
	manifest, err := inventorySite(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateSnapshotSite(t.Context(), root, manifest); err != nil {
		t.Fatal("a normally stopped three-role site must support an offline snapshot", err)
	}
	db, err := openVerificationDatabase(filepath.Join(root, "control", "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow("SELECT count(*) FROM events e JOIN sessions s ON e.session_id=s.id WHERE s.sensor_id=? AND s.transport='http'", site.NodeID+"-http").Scan(&count); err != nil || count < 1 {
		t.Fatalf("missing local HTTP observation: %d %v", count, err)
	}
}

func testExistingSiteLiveStatus(t *testing.T, root string) {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	var result bytes.Buffer
	status := func(action string) error {
		result.Reset()
		return RunExistingSiteMenu(t.Context(), bufio.NewReader(strings.NewReader(resolved+"\n"+action+"\n")), &result, io.Discard)
	}
	if err := status("1"); err != nil || !strings.Contains(result.String(), "本机控制台") {
		t.Fatalf("existing site status: %v %s", err, result.String())
	}
	if status("2") == nil || strings.Contains(result.String(), "停机检查通过") {
		t.Fatal("running site passed offline preflight")
	}
}
