package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func checkSupportOnlineTLSFailures(t *testing.T, root string) {
	t.Helper()
	// The running servers still have their key material in memory. A changed
	// local input must prevent the corresponding probe, even if the listener
	// would still return a normal health result.
	for _, role := range []string{"control", "sensor"} {
		key := filepath.Join(root, role, "sensor-key.pem")
		if role == "control" {
			key = filepath.Join(root, role, "tls.key")
		}
		func() {
			original := updateRead(t, key)
			defer func() {
				if os.WriteFile(key, original, 0600) != nil {
					t.Fatal("cannot restore test material")
				}
			}()
			if os.WriteFile(key, []byte("hidden-marker"), 0600) != nil {
				t.Fatal("cannot change test material")
			}
			r := readSupportReport(t, "online", "critical", "--site", root)
			expectSupport(t, r, role, "not_run")
			expectSupport(t, r, "terminal", "ready")
			if role == "control" {
				expectSupport(t, r, "tls", "tls_invalid")
				expectSupport(t, r, "sensor_tls", "sensor_tls_ok")
				expectSupport(t, r, "sensor", "ready")
			} else {
				expectSupport(t, r, "tls", "tls_ok")
				expectSupport(t, r, "sensor_tls", "sensor_tls_invalid")
				expectSupport(t, r, "control", "ready")
				expectSupport(t, r, "delivery", "queue_unknown")
			}
		}()
	}
}

func TestSupportReportIndependentSensorTLS(t *testing.T) {
	plain, _ := backupTestSite(t)
	check := func(root, status, control, sensor string) {
		t.Helper()
		before := storageFiles(t, root)
		r := readSupportReport(t, "offline", status, "--site", root)
		expectSupport(t, r, "tls", "tls_"+control)
		expectSupport(t, r, "sensor_tls", "sensor_tls_"+sensor)
		expectSupport(t, r, "control", "not_run")
		expectSupport(t, r, "sensor", "not_run")
		if !maps.Equal(before, storageFiles(t, root)) {
			t.Fatal("diagnostic changed a private test site")
		}
	}
	check(plain, "ok", "disabled", "disabled")
	runtimeTLSFixture(t, plain)
	check(plain, "ok", "ok", "disabled")

	root, _ := supportHTTPSFixture(t)
	check(root, "ok", "disabled", "ok")
	runtimeTLSFixture(t, root)
	check(root, "ok", "ok", "ok")

	// Both CAs are stored by the sensor role, but serve different purposes.
	controlCA := filepath.Join(root, "sensor", "cert.pem")
	sensorCA := filepath.Join(root, "sensor", "sensor-ca.pem")
	controlPEM, sensorPEM := updateRead(t, controlCA), updateRead(t, sensorCA)
	write := func(name string, body []byte) {
		t.Helper()
		if os.WriteFile(name, body, 0600) != nil {
			t.Fatal("cannot change synthetic fixture")
		}
	}
	write(controlCA, sensorPEM)
	check(root, "critical", "invalid", "ok")
	write(controlCA, controlPEM)
	write(sensorCA, controlPEM)
	check(root, "critical", "ok", "invalid")
	write(sensorCA, sensorPEM)

	key := filepath.Join(root, "sensor", "sensor-key.pem")
	original := updateRead(t, key)
	write(key, bytes.Repeat([]byte("x"), sensorTLSFileLimit+1))
	check(root, "critical", "ok", "invalid")
	write(key, original)
	write(filepath.Join(root, "sensor", "sensor-cert.pem"), []byte("hidden-marker"))
	target := filepath.Join(testPrivateParent(t), "test.support.html")
	bad := readSupportReport(t, "offline", "critical", "--site", root, "--html", target)
	expectSupport(t, bad, "tls", "tls_ok")
	expectSupport(t, bad, "sensor_tls", "sensor_tls_invalid")
	raw, err := json.Marshal(bad)
	if err != nil {
		t.Fatal("cannot read redacted report")
	}
	var out bytes.Buffer
	if !errors.Is(Run(t.Context(), []string{"support-report", "--site", root}, &out, &out), errSupportAttention) {
		t.Fatal("invalid sensor certificate was not reported")
	}
	html := string(updateRead(t, target))
	for _, body := range []string{html, out.String()} {
		if !strings.Contains(body, "控制中心证书") || !strings.Contains(body, "Web 采集端证书") {
			t.Fatal("missing independent certificate labels")
		}
	}
	supportNoHTTPSSecrets(t, root, string(raw), out.String(), html)
}

func TestSupportReportTLSFileScope(t *testing.T) {
	root, _ := supportHTTPSFixture(t)
	dir := filepath.Join(root, "sensor")
	var inputs []retentionInput
	check := func(file string, inspect func(*doctorReport)) string {
		files := []supportTLSInput{{file, sensorTLSChainLimit}}
		return supportTLSCheck(t.Context(), dir, &inputs, "sensor.tls", "sensor_tls", files, inspect)
	}
	for _, name := range []string{filepath.Join(root, "control", ".env"), filepath.Join(dir, "missing.pem")} {
		if check(name, func(_ *doctorReport) { t.Fatal("attempted to use an unconfirmed file") }) != "sensor_tls_invalid" || len(inputs) != 0 {
			t.Fatal("out-of-scope certificate accepted")
		}
	}
	file := filepath.Join(dir, "sensor-cert.pem")
	due := check(file, func(d *doctorReport) {
		d.add("control.tls", "pass", "control detail")
		d.add("sensor.tls", "warning", "hidden-marker")
	})
	if due != "sensor_tls_due" || supportText[due].level != "warning" || len(inputs) != 1 || !inputs[0].unchanged(t.Context()) {
		t.Fatal("independent expiry warning or input tracking lost")
	}
	if os.WriteFile(file, []byte("hidden-marker"), 0600) != nil || inputs[0].unchanged(t.Context()) {
		t.Fatal("did not detect a mid-check certificate change")
	}
}
