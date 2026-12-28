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
	"time"

	"github.com/Coff0xc/sahara/internal/serviceaccount"
)

func TestSiteAccessSensorRenewal(t *testing.T) {
	ctx := t.Context()
	root, site := sensorHTTPSFixture(t)
	hub, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal("missing synthetic site")
	}
	file := func(name string) string { return filepath.Join(siteSnapshotFolder(t), name) }
	archive, key, dest := file("saved.tar.age"), file("backup.key"), file("restored")
	signer, trust, proof := file("sign.access.key"), file("trust.access.pub"), file("proof.access.json")
	runSnapshotTest(t, true, "keygen", "--key", key)
	runSnapshotTest(t, true, "create", "--site", root, "--key", key, "--output", archive)
	renew := func(target string) string {
		t.Helper()
		summary := runSnapshotTest(t, true, "restore", "--input", archive, "--key", key, "--restore-to", target,
			"--accept-identity-rollback", "--renew-sensor-https")
		if !proofDigest(summary.SensorReceipt) {
			t.Fatal("missing renewal receipt")
		}
		return summary.SensorReceipt
	}
	receipt := renew(dest)
	old, fresh := storageFiles(t, root), storageFiles(t, dest)
	run := func(want error, args ...string) []byte {
		t.Helper()
		var out, diag bytes.Buffer
		err := Run(ctx, args, &out, &diag)
		if !errors.Is(err, want) {
			t.Fatalf("unexpected %s status, wanted %v, got %v", args[0], want, err)
		}
		if !maps.Equal(old, storageFiles(t, root)) || !maps.Equal(fresh, storageFiles(t, dest)) {
			t.Fatal("a read-only comparison modified a site")
		}
		for _, private := range []string{root, dest, key, receipt, hub.AdminToken, hub.AuditKey, "BEGIN PRIVATE KEY"} {
			if strings.Contains(out.String()+diag.String(), private) {
				t.Fatal("sensitive data in output")
			}
		}
		return out.Bytes()
	}
	var result struct {
		Pin string `json:"trust_sha256"`
	}
	if json.Unmarshal(run(nil, "site-access-proof", "keygen", "--signing-key", signer, "--trust", trust), &result) != nil || !proofDigest(result.Pin) {
		t.Fatal("missing independent pin")
	}
	issue := []string{"site-access-proof", "issue", "--current", root, "--archive", archive, "--key", key,
		"--trust", trust, "--trust-sha256", result.Pin, "--signing-key", signer, "--sequence", "4", "--output", proof}
	run(errProofArgs, append(issue, "--sensor-https-receipt", receipt)...)
	var issued proofSummary
	if json.Unmarshal(run(nil, issue...), &issued) != nil || issued.Report.Status != "matched" || !proofDigest(issued.Digest) {
		t.Fatal("proof was not bound to the original archive")
	}
	check := []string{"site-access-check", "--current", root, "--restored", dest, "--archive", archive, "--key", key, "--json", "--strict"}
	verify := []string{"site-access-proof", "verify", "--restored", dest, "--archive", archive, "--key", key,
		"--trust", trust, "--trust-sha256", result.Pin, "--proof", proof, "--latest-sequence", "4", "--proof-sha256", issued.Digest}
	flag := "--sensor-https-receipt"
	for _, extra := range [][]string{{flag, ""}, {flag, "a"}, {flag, strings.Repeat("A", 64)}, {flag, receipt, flag, receipt}} {
		if len(run(errAccessArgs, append(check, extra...)...)) != 0 || len(run(errProofArgs, append(verify, extra...)...)) != 0 {
			t.Fatal("invalid arguments returned a decision")
		}
	}
	other := renew(file("separate"))
	if receipt == other {
		t.Fatal("different restorations shared a receipt")
	}
	for _, invalid := range [][]string{nil, {flag, other}} {
		var report accessReport
		if json.Unmarshal(run(errAccessUnknown, append(check, invalid...)...), &report) != nil || report.Status != "unknown" || report.Reason != "restore_mismatch" {
			t.Fatal("verified a replacement without the matching receipt")
		}
		if len(run(errAccessUnknown, append(verify, invalid...)...)) != 0 {
			t.Fatal("proof was applied to the wrong restoration")
		}
	}
	var report accessReport
	if json.Unmarshal(run(nil, append(check, flag, receipt)...), &report) != nil || report.Status != "matched" {
		t.Fatal("legitimate renewal did not match")
	}
	var summary proofSummary
	if json.Unmarshal(run(nil, append(verify, flag, receipt)...), &summary) != nil || summary.Report.Status != "matched" ||
		summary.CurrentVerified || summary.Release || summary.Digest != issued.Digest {
		t.Fatal("renewal exceeded the scope of the signed proof")
	}
	registry := serviceaccount.Registry{StateDir: hub.StateDir, AuditKey: hub.AuditKey}
	if _, err := registry.Issue("post-snapshot", serviceaccount.Monitor, file("monitor.token"), time.Hour, time.Now()); err != nil {
		t.Fatal("cannot simulate a post-backup access change")
	}
	old = storageFiles(t, root)
	if json.Unmarshal(run(errAccessChanged, append(check, flag, receipt)...), &report) != nil || report.Status != "changed" {
		t.Fatal("sensor renewal concealed a later access change")
	}
}

func TestSiteAccessSensorExpiredArchive(t *testing.T) {
	ctx := t.Context()
	root, _ := sensorHTTPSFixture(t)
	archive := filepath.Join(siteSnapshotFolder(t), "historical.tar.age")
	key := filepath.Join(siteSnapshotFolder(t), "historical.key")
	dest := filepath.Join(siteSnapshotFolder(t), "isolated")
	runSnapshotTest(t, true, "keygen", "--key", key)
	pass, err := snapshotPassphrase(key)
	if err != nil {
		t.Fatal("cannot inspect synthetic key")
	}
	issueAt := func(at time.Time) {
		t.Helper()
		leaf, ca, key, err := newLoopbackSensorPairAt(at)
		if err != nil {
			t.Fatal("certificate fixture failed")
		}
		defer clear(key)
		for name, data := range map[string][]byte{"sensor-cert.pem": leaf, "sensor-key.pem": key, "sensor-ca.pem": ca} {
			if os.WriteFile(filepath.Join(root, "sensor", name), data, 0o600) != nil {
				t.Fatal("cannot set synthetic certificate time")
			}
		}
	}
	past := time.Now().UTC().Add(-91 * 24 * time.Hour)
	issueAt(past)
	m, err := inventorySite(ctx, root)
	if err != nil {
		t.Fatal("missing synthetic inventory")
	}
	m.Created = past
	if encodeSiteArchive(ctx, root, archive, pass, m) != nil {
		t.Fatal("cannot prepare an archived certificate with a past validity period")
	}
	result := runSnapshotTest(t, true, "restore", "--input", archive, "--key", key, "--restore-to", dest,
		"--accept-identity-rollback", "--renew-sensor-https")
	base := []string{"site-access-check", "--current", root, "--restored", dest, "--archive", archive, "--key", key, "--strict", "--json"}
	withReceipt := append(base, "--sensor-https-receipt", result.SensorReceipt)
	check := func(args []string, want error, status, reason string) {
		t.Helper()
		var out, diag bytes.Buffer
		err := Run(ctx, args, &out, &diag)
		var result accessReport
		if !errors.Is(err, want) || json.Unmarshal(out.Bytes(), &result) != nil || result.Status != status || result.Reason != reason {
			t.Fatalf("expected %s %s, received %s %s", status, reason, result.Status, result.Reason)
		}
	}
	check(withReceipt, errAccessUnknown, "unknown", "current_invalid")
	issueAt(time.Now())
	check(base, errAccessUnknown, "unknown", "archive_invalid")
	check(withReceipt, nil, "matched", "")
}

func TestSiteAccessSensorRenewalScope(t *testing.T) {
	old, next := siteManifest{}, siteManifest{}
	for _, name := range []string{"sensor/sensor-cert.pem", "sensor/sensor-ca.pem", "sensor/sensor-key.pem"} {
		old.Files = append(old.Files, siteEntry{Name: name, Hash: "before"})
		next.Files = append(next.Files, siteEntry{Name: name, Hash: "after"})
	}
	if sameRestoredFiles(old, next) || !sameRestoredFilesAfterRenewal(old, next, true) {
		t.Fatal("ordinary and renewed file checks were not distinct")
	}
	if sameRestoredFilesAfterRenewal(old, old, true) {
		t.Fatal("receipt cannot authorize an unchanged key")
	}
	next.Files = append(next.Files, siteEntry{Name: "terminal/extra", Hash: "changed"})
	if sameRestoredFilesAfterRenewal(old, next, true) {
		t.Fatal("receipt authorized changes outside the collector certificate files")
	}
}
