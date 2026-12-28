package app

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

// Exercise the same binary a user receives, with no database or probe
// substitutes. The only listeners belong to this private test supervisor.
func TestSupportReportExecutable(t *testing.T) {
	if testing.Short() {
		t.Skip("requires a three-process loopback fixture")
	}
	if (os.Getenv("SAHARA_TEST_SITE_EXECUTABLE") == "") != (os.Getenv("SAHARA_TEST_SITE_SHA256") == "") {
		t.Fatal("provide the program and pinned digest together")
	}
	binary := testSiteExecutable(t)
	for _, mode := range []string{"http", "sensor-https", "both-https"} {
		t.Run(mode, func(t *testing.T) {
			siteSetup := backupTestSite
			if mode != "http" {
				siteSetup = supportHTTPSFixture
			}
			root, site := siteSetup(t)
			if mode == "both-https" {
				runtimeTLSFixture(t, root)
			}
			checkSupportExecutable(t, binary, root, site, mode == "both-https", mode != "http")
		})
	}
}

func checkSupportExecutable(t *testing.T, binary, root string, site localSite, hubTLS, sensorTLS bool) {
	t.Helper()
	dir := testPrivateParent(t)
	home := testPrivateParent(t)
	check := func(ctx context.Context, mode string) {
		t.Helper()
		target := filepath.Join(dir, mode+".support.html")
		cmd := exec.CommandContext(ctx, binary, "support-report", "--site", root, "--json", "--html", target)
		configureSiteCommand(cmd)
		cmd.Env = []string{"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "WINDIR=" + os.Getenv("WINDIR"), "TEMP=" + home, "TMP=" + home, "TMPDIR=" + home, "HOME=" + home, "USERPROFILE=" + home,
			"HTTP_PROXY=http://unreachable.invalid", "HTTPS_PROXY=http://unreachable.invalid"}
		cmd.Dir = dir
		raw, err := cmd.Output()
		if err != nil {
			code := -1
			if cmd.ProcessState != nil {
				code = cmd.ProcessState.ExitCode()
			}
			t.Fatalf("candidate diagnostic command failed for %s (exit=%d)", mode, code)
		}
		var r supportReport
		if json.Unmarshal(raw, &r) != nil || r.Mode != mode || r.Status != "ok" || len(r.Checks) != len(supportCatalog) {
			t.Fatalf("unexpected candidate diagnostic summary for %s", mode)
		}
		if _, err := privatefile.StatRegular(target); err != nil {
			t.Fatal("no private output")
		}
		expected := map[bool]string{false: "disabled", true: "ok"}
		expectSupport(t, r, "tls", "tls_"+expected[hubTLS])
		expectSupport(t, r, "sensor_tls", "sensor_tls_"+expected[sensorTLS])
		if sensorTLS {
			supportNoHTTPSSecrets(t, root, string(raw), string(updateRead(t, target)))
		}
		if mode == "online" {
			for _, role := range localRoles {
				expectSupport(t, r, role, "ready")
			}
			expectSupport(t, r, "delivery", "no_pending")
			expectSupport(t, r, "registration", "not_run")
			expectSupport(t, r, "schema", "not_run")
			if r.ServiceVersion != "unknown" {
				t.Fatal("reported unverified running version")
			}
		} else {
			expectSupport(t, r, "control", "not_run")
			expectSupport(t, r, "schema", "schema_ok")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	runner := localSupervisor{root: root, executable: binary}
	observed := false
	runner.exercise = func(ctx context.Context) error {
		check(ctx, "online")
		state := runtimeStatusTest(t, root, true)
		if state.TLS != hubTLS || state.SensorTLS != sensorTLS {
			t.Fatal("status conflated control and sensor HTTPS")
		}
		if sensorTLS {
			checkPilotHTTPSOnline(t, ctx, root)
		}
		if hubTLS && sensorTLS {
			checkSupportOnlineTLSFailures(t, root)
		}
		observed = true
		return nil
	}
	if err := runner.run(ctx, io.Discard); err != nil || !observed {
		t.Fatal("real managed site did not complete the exercise")
	}
	waitSiteStopped(t, root, site)
	check(ctx, "offline")
}

func TestSupportReportBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for offline report browser checks")
	}
	script, err := filepath.Abs(filepath.Join("testdata", "support_report.py"))
	if err != nil {
		t.Fatal("test script location unavailable")
	}
	work := testPrivateParent(t)
	root, _ := supportHTTPSFixture(t)
	good, bad := filepath.Join(work, "healthy.support.html"), filepath.Join(work, "blocked.support.html")
	tlsBroken := filepath.Join(work, "certificate.support.html")
	readSupportReport(t, "offline", "ok", "--site", root, "--html", good)
	updateWrite(t, filepath.Join(root, "control", "control.db-wal"), []byte("hidden-marker"))
	readSupportReport(t, "offline", "critical", "--site", root, "--html", bad)
	other, _ := supportHTTPSFixture(t)
	runtimeTLSFixture(t, other)
	if os.WriteFile(filepath.Join(other, "sensor", "sensor-ca.pem"), []byte("hidden-marker"), 0600) != nil {
		t.Fatal("cannot prepare invalid CA")
	}
	readSupportReport(t, "offline", "critical", "--site", other, "--html", tlsBroken)
	runOfflineReportCheck(t, python, script, work, good, bad, tlsBroken)
}

func offlineBrowserEnv(t *testing.T, work string) []string {
	t.Helper()
	home := filepath.Join(work, "profile")
	local, roaming := filepath.Join(home, "AppData", "Local"), filepath.Join(home, "AppData", "Roaming")
	if privatefile.MkdirAll(local) != nil || privatefile.Mkdir(roaming) != nil {
		t.Fatal("browser isolation failed")
	}
	env := []string{"TEMP=" + work, "TMP=" + work, "TMPDIR=" + work, "HOME=" + home, "USERPROFILE=" + home, "LOCALAPPDATA=" + local, "APPDATA=" + roaming}
	for _, k := range []string{"SYSTEMROOT", "WINDIR", "PATH", "PATHEXT", "COMSPEC", "LANG", "LC_ALL", "SAHARA_UI_CHROMIUM", "PLAYWRIGHT_BROWSERS_PATH"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	if os.Getenv("SAHARA_UI_CHROMIUM") == "" && os.Getenv("PLAYWRIGHT_BROWSERS_PATH") == "" {
		if cache, err := os.UserCacheDir(); err == nil {
			env = append(env, "PLAYWRIGHT_BROWSERS_PATH="+filepath.Join(cache, "ms-playwright"))
		}
	}
	return env
}

func runOfflineReportCheck(t *testing.T, python, script, work string, pages ...string) {
	t.Helper()
	env := offlineBrowserEnv(t, work)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, append([]string{"-I", "-B", "-X", "utf8", script}, pages...)...)
	configureSiteCommand(cmd)
	cmd.Dir, cmd.Env = work, env
	out, err := cmd.Output()
	var result struct {
		OK   bool
		Step int
	}
	if json.Unmarshal(out, &result) != nil || err != nil || !result.OK {
		t.Fatalf("offline report browser check failed at %d", result.Step)
	}
}
