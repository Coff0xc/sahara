package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
)

func sensorHTTPSFixture(t *testing.T) (string, localSite) {
	t.Helper()
	root, site := wizardTestRoot(t), wizardSite(t)
	var out, prompt bytes.Buffer
	flags := append(setupMCPArgs(root, site), "--sensor-https", "--enable-mcp", "--interactive")
	if err := runSetup(t.Context(), flags, strings.NewReader("\n\n\n\n\nyes\n"), &out, &prompt); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{out.String(), prompt.String()} {
		if !strings.Contains(body, "https://"+site.address("sensor")+"/mcp/readonly") ||
			strings.Contains(body, "http://"+site.address("sensor")) ||
			!strings.Contains(body, "sensor/sensor-ca.pem") || strings.Contains(body, "PRIVATE KEY") {
			t.Fatal("incorrect listener guidance")
		}
	}
	if !strings.Contains(out.String(), "http://"+site.address("control")) {
		t.Fatal("incorrect control scheme")
	}
	return root, site
}

func TestSiteSensorHTTPSProfile(t *testing.T) {
	for _, options := range [][]string{{"--sensor-https=TRUE"}, {"--sensor-https", "--sensor-https=false"}, {"--sensor-https", "--interactive"}} {
		root, s := wizardTestRoot(t), wizardSite(t)
		args := append(setupMCPArgs(root, s), options...)
		if runSetup(t.Context(), args, strings.NewReader("\n\n\n\n\nno\n"), io.Discard, io.Discard) == nil {
			t.Fatal("bad or canceled TLS option accepted")
		}
		if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("canceled profile left files")
		}
	}
	plainRoot, plainSite := testLocalSite(t)
	if !hasDoctorCheck(testDoctor(t, plainRoot, true), "sensor.tls", "disabled") {
		t.Fatal("default changed")
	}
	plain, err := plainSite.roleConfig(plainRoot, "sensor")
	if err != nil || plain.SensorTLSCert != "" || plain.SensorTLSKey != "" || plain.SensorTLSCA != "" {
		t.Fatal("default role was modified")
	}
	root, s := sensorHTTPSFixture(t)
	report := testDoctor(t, root, true)
	if !hasDoctorCheck(report, "sensor.tls", "pass") || !hasDoctorCheck(report, "control.tls", "disabled") {
		t.Fatal("expected independent TLS checks")
	}
	for _, role := range localRoles {
		cfg, err := s.roleConfig(root, role)
		if err != nil || (role == "sensor") != (cfg.SensorTLSCert != "" && cfg.SensorTLSKey != "" && cfg.SensorTLSCA != "") {
			t.Fatal("incorrect role isolation")
		}
	}
	cfg, _ := s.roleConfig(root, "sensor")
	if cfg.SensorTLSCA != filepath.Join(root, "sensor", "sensor-ca.pem") {
		t.Fatal("CA not resolved in the local role")
	}
	if _, err := siteSensorCertificate(cfg, time.Now().Add(91*24*time.Hour)); err == nil {
		t.Fatal("expired leaf accepted")
	}
	for _, name := range []string{"", "sensor-cert.pem", "SENSOR-KEY.PEM", "a.env", ".hidden.pem", "CON.pem", "../sensor/ca.pem", "a/ca.pem", `a\ca.pem`, cfg.SensorTLSCA} {
		in := config.Config{SensorTLSCert: "sensor-cert.pem", SensorTLSKey: "sensor-key.pem", SensorTLSCA: name}
		if resolveSiteSensorTLS(&in, filepath.Join(root, "sensor"), "sensor") == nil {
			t.Fatal("unsafe or missing role reference accepted")
		}
	}
	if origin, err := s.sensorProbe(&http.Transport{}, config.Config{SensorTLSCert: "x", SensorTLSKey: "y"}); err == nil || origin != "" {
		t.Fatal("probe fell back to cleartext without a root")
	}
	other, otherSite := sensorHTTPSFixture(t)
	second, err := otherSite.roleConfig(other, "sensor")
	if err != nil {
		t.Fatal(err)
	}
	cfg.SensorTLSCA = second.SensorTLSCA
	var check doctorReport
	check.retiredTLSAt = time.Now().Add(-time.Minute)
	check.inspectSensorTLS(cfg)
	if !hasDoctorCheck(check, "sensor.tls", "fail") || check.renewTLS {
		t.Fatal("foreign trust accepted as an expiry")
	}
	runtimeTLSFixture(t, root)
	both := testDoctor(t, root, true)
	if !hasDoctorCheck(both, "sensor.tls", "pass") || !hasDoctorCheck(both, "control.tls", "pass") {
		t.Fatal("control and sensor certificates cannot coexist")
	}
	foreign, err := os.ReadFile(second.SensorTLSCA)
	if err != nil || os.WriteFile(filepath.Join(root, "sensor", "sensor-ca.pem"), foreign, 0600) != nil {
		t.Fatal("cannot change isolated test root")
	}
	bad := testDoctor(t, root, false)
	if !hasDoctorCheck(bad, "sensor.tls", "fail") || !hasDoctorCheck(bad, "control.tls", "pass") {
		t.Fatal("wrong TLS check failed")
	}
}

func TestSiteSensorHTTPSExecutable(t *testing.T) {
	if testing.Short() {
		t.Skip("three isolated processes")
	}
	binary := testSiteExecutable(t)
	work := siteSnapshotFolder(t)
	s := wizardSite(t)
	root := filepath.Join(work, "original")
	run := func(args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, args...)
		configureSiteCommand(cmd)
		cmd.Dir = work
		cmd.Env = []string{"TEMP=" + work, "TMP=" + work, "TMPDIR=" + work, "HOME=" + work, "USERPROFILE=" + work, "HTTPS_PROXY=http://127.0.0.1:1"}
		for _, k := range []string{"SYSTEMROOT", "WINDIR", "PATH", "COMSPEC", "PATHEXT", "LANG", "LC_ALL"} {
			if v, found := os.LookupEnv(k); found {
				cmd.Env = append(cmd.Env, k+"="+v)
			}
		}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("candidate failed %s", args[0])
		}
		return out
	}
	args := append([]string{"setup"}, setupMCPArgs(root, s)...)
	var manifest localSite
	raw := run(append(args, "--enable-mcp", "--sensor-https=true", "--json")...)
	want, _ := json.Marshal(s)
	if !bytes.Equal(bytes.TrimSpace(raw), want) || json.Unmarshal(raw, &manifest) != nil || manifest != s {
		t.Fatal("setup manifest changed")
	}
	exercise := func(dir string, both, restarted bool) {
		t.Helper()
		run("doctor", "--site", dir, "--json")
		sup := localSupervisor{root: dir, executable: binary}
		checked := false
		sup.exercise = func(ctx context.Context) error {
			var status siteRuntimeStatus
			if json.Unmarshal(run("status", "--site", dir, "--json"), &status) != nil || !status.Ready || len(status.Roles) != 3 || !status.SensorTLS || status.TLS != both {
				t.Fatal("status did not verify the site protocols")
			}
			node, err := s.roleConfig(dir, "sensor")
			if err != nil {
				return err
			}
			transport := &http.Transport{Proxy: nil, DisableKeepAlives: true}
			origin, err := s.sensorProbe(transport, node)
			if err != nil || origin != "https://"+s.address("sensor") || transport.TLSClientConfig == nil || transport.TLSClientConfig.RootCAs == nil || transport.TLSClientConfig.InsecureSkipVerify {
				t.Fatal("invalid sensor trust")
			}
			exerciseSetupMCPOver(t, ctx, origin, transport, true, restarted)
			if code, err := localStatusProbe(ctx, dir, s, "Sahara-Local-Self-Test/1"); err != nil || code != http.StatusOK {
				t.Fatal("sample failed on sensor HTTPS")
			}
			checked = true
			return nil
		}
		ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
		defer cancel()
		if err := sup.run(ctx, io.Discard); err != nil || !checked || ctx.Err() != nil {
			t.Fatal("HTTPS lifecycle failed", err)
		}
		waitSiteStopped(t, dir, s)
		run("doctor", "--site", dir, "--json")
		run("verify-audit", "--site", dir)
	}
	exercise(root, false, false)
	runtimeTLSFixture(t, root)
	key := filepath.Join(siteSnapshotFolder(t), "snapshot.key")
	archive := filepath.Join(siteSnapshotFolder(t), "site.tar.age")
	dest := filepath.Join(work, "restored")
	run("site-snapshot", "keygen", "--key", key)
	run("site-snapshot", "create", "--site", root, "--key", key, "--output", archive)
	run("site-snapshot", "verify", "--input", archive, "--key", key)
	run("site-snapshot", "restore", "--input", archive, "--key", key, "--restore-to", dest, "--accept-identity-rollback")
	exercise(dest, true, true)
	for _, file := range []string{"sensor-ca.pem", "sensor-cert.pem", "sensor-key.pem"} {
		before, err := os.ReadFile(filepath.Join(root, "sensor", file))
		after, read := os.ReadFile(filepath.Join(dest, "sensor", file))
		if err != nil || read != nil || !bytes.Equal(before, after) {
			t.Fatal("restored certificate material changed")
		}
	}
}
