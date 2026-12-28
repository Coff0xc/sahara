package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSiteSensorHTTPSRenewal(t *testing.T) {
	root, s := sensorHTTPSFixture(t)
	cfg, err := s.roleConfig(root, "sensor")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-95 * 24 * time.Hour).Truncate(time.Second)
	leaf, ca, key, err := newLoopbackSensorPairAt(at)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(key)
	for name, body := range map[string][]byte{cfg.SensorTLSCert: leaf, cfg.SensorTLSCA: ca, cfg.SensorTLSKey: key} {
		if os.WriteFile(name, body, 0600) != nil {
			t.Fatal("cannot prepare expired fixture")
		}
	}
	if !hasDoctorCheck(testDoctor(t, root, false), "sensor.tls", "fail") {
		t.Fatal("expired sensor accepted today")
	}
	if !renewableSensorPair(cfg, at) || renewableSensorPair(cfg, time.Now()) {
		t.Fatal("historical verification unavailable")
	}
	var asleep doctorReport
	asleep.retiredTLSAt = at
	asleep.inspectSensorTLS(cfg)
	if !asleep.renewTLS || !hasDoctorCheck(asleep, "sensor.tls", "warning") {
		t.Fatal("disabled-site expiry not recognized")
	}
	source, err := inventorySite(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	source.Created = at
	keyFile := filepath.Join(siteSnapshotFolder(t), "local.key")
	archive := filepath.Join(siteSnapshotFolder(t), "old.tar.age")
	runSnapshotTest(t, true, "keygen", "--key", keyFile)
	pass, err := snapshotPassphrase(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := encodeSiteArchive(t.Context(), root, archive, pass, source); err != nil {
		t.Fatal(err)
	}
	original, err := retentionDigest(t.Context(), archive)
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(siteSnapshotFolder(t), "renewed")
	restore := []string{"restore", "--key", keyFile, "--input", archive, "--restore-to", dest, "--accept-identity-rollback"}
	verify := []string{"verify", "--key", keyFile, "--input", archive}
	runSnapshotTest(t, false, verify...)
	runSnapshotTest(t, false, restore...)
	runSnapshotTest(t, false, append(verify, "--renew-sensor-https=false")...)
	runSnapshotTest(t, false, append(verify, "--renew-sensor-https=TRUE")...)
	runSnapshotTest(t, false, append(verify, "--renew-sensor-https", "--renew-sensor-https=false")...)
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("rejected restore created a site")
	}
	trial := runSnapshotTest(t, true, append(verify, "--renew-sensor-https")...)
	if trial.SensorRenewal != "rehearsed" || trial.SensorReceipt != "" || trial.StreamRenewed {
		t.Fatal("rehearsal advertised as installed")
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("rehearsal created a site")
	}
	installed := runSnapshotTest(t, true, append(restore, "--renew-sensor-https")...)
	if installed.SensorRenewal != "installed" || len(installed.SensorReceipt) != 64 || !installed.StreamRenewed {
		t.Fatal("missing renewal receipt")
	}
	testDoctor(t, dest, true)
	testDoctor(t, root, false)
	if current, err := inventorySite(t.Context(), root); err != nil || !source.unchanged(current) {
		t.Fatal("original site changed")
	}
	if digest, err := retentionDigest(t.Context(), archive); err != nil || digest != original {
		t.Fatal("original archive changed")
	}
	if !renewableSensorPair(cfg, at) {
		t.Fatal("old profile unavailable")
	}
	newCfg, err := s.roleConfig(dest, "sensor")
	if err != nil || !renewableSensorPair(newCfg, time.Now()) {
		t.Fatal("new profile unavailable")
	}
	for path, old := range map[string][]byte{newCfg.SensorTLSCert: leaf, newCfg.SensorTLSCA: ca, newCfg.SensorTLSKey: key} {
		body, err := os.ReadFile(path)
		if err != nil || bytes.Equal(body, old) {
			t.Fatal("reused old sensor material")
		}
		clear(body)
	}
	m, err := inventorySite(t.Context(), dest)
	if err != nil || !verifySensorRenewalReceipt(pass, source, m, installed.SensorReceipt) || verifySensorRenewalReceipt(pass, source, m, strings.Repeat("0", 64)) || verifySensorRenewalReceipt("another", source, m, installed.SensorReceipt) {
		t.Fatal("invalid receipt binding")
	}
	m.Files[0].Hash = strings.Repeat("0", 64)
	if verifySensorRenewalReceipt(pass, source, m, installed.SensorReceipt) {
		t.Fatal("receipt accepted substituted content")
	}
	source.Created = at.Add(-time.Hour)
	bad := filepath.Join(siteSnapshotFolder(t), "invalid.tar.age")
	if err := encodeSiteArchive(t.Context(), root, bad, pass, source); err != nil {
		t.Fatal(err)
	}
	runSnapshotTest(t, false, "verify", "--input", bad, "--key", keyFile, "--renew-sensor-https")
}

func TestSiteSensorHTTPSRenewalScope(t *testing.T) {
	key := filepath.Join(siteSnapshotFolder(t), "renew.key")
	runSnapshotTest(t, true, "keygen", "--key", key)
	for _, kind := range []string{"plain", "custom"} {
		t.Run(kind, func(t *testing.T) {
			var root string
			if kind == "plain" {
				root, _ = testLocalSite(t)
			} else {
				root, _ = sensorHTTPSFixture(t)
				dir := filepath.Join(root, "sensor")
				env, err := os.ReadFile(filepath.Join(dir, ".env"))
				if err != nil || os.Rename(filepath.Join(dir, "sensor-ca.pem"), filepath.Join(dir, "custom.pem")) != nil {
					t.Fatal("cannot prepare custom CA name")
				}
				if os.WriteFile(filepath.Join(dir, ".env"), bytes.ReplaceAll(env, []byte("sensor-ca.pem"), []byte("custom.pem")), 0600) != nil {
					t.Fatal("cannot update fixture")
				}
			}
			testDoctor(t, root, true)
			archive := filepath.Join(siteSnapshotFolder(t), "existing.tar.age")
			runSnapshotTest(t, true, "create", "--key", key, "--site", root, "--output", archive)
			runSnapshotTest(t, true, "verify", "--key", key, "--input", archive)
			runSnapshotTest(t, false, "verify", "--input", archive, "--key", key, "--renew-sensor-https")
			dest := filepath.Join(siteSnapshotFolder(t), "untouched")
			runSnapshotTest(t, false, "restore", "--key", key, "--input", archive, "--restore-to", dest, "--accept-identity-rollback", "--renew-sensor-https")
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Fatal("unrelated TLS material replaced")
			}
		})
	}
}
