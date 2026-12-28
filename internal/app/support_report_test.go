package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/backup"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

func readSupportReport(t *testing.T, mode, status string, args ...string) supportReport {
	t.Helper()
	var out, diag bytes.Buffer
	err := Run(t.Context(), append([]string{"support-report", "--json"}, args...), &out, &diag)
	var r supportReport
	if json.Unmarshal(out.Bytes(), &r) != nil || r.Format != "sahara-support-v1" || r.Mode != mode || r.Status != status ||
		(r.Status == "ok") != (err == nil) || (err != nil && !errors.Is(err, errSupportAttention)) || diag.Len() != 0 || r.ToolVersion != control.Version ||
		len(r.Checks) != len(supportCatalog) || r.Sharing != supportSharing || r.Checked.IsZero() || r.Checked.Second() != 0 ||
		(mode == "offline") != (r.ServiceVersion == "not_running") {
		t.Fatalf("unexpected safe diagnostic status %s/%s (expected %s/%s)", r.Mode, r.Status, mode, status)
	}
	for i, c := range r.Checks {
		if c.Key != supportCatalog[i].key || supportText[c.Reason].level != c.Status {
			t.Fatal("unbounded check or state")
		}
	}
	for _, hidden := range []string{"127.0.0.1", "localhost", os.TempDir(), "hidden-marker", "synthetic-hidden", "offline-1", "<script", "TRAP_", ".env", "private-service"} {
		if out.Len() > 64<<10 || strings.Contains(out.String(), hidden) {
			t.Fatal("unredacted output")
		}
	}
	return r
}

func expectSupport(t *testing.T, r supportReport, key, reason string) {
	t.Helper()
	for _, c := range r.Checks {
		if c.Key == key {
			if c.Reason != reason {
				t.Fatalf("unexpected %s check, got %s want %s", key, c.Reason, reason)
			}
			return
		}
	}
	t.Fatalf("missing check %s", key)
}
func TestSupportReportOfflineAndReceipts(t *testing.T) {
	root, site := backupTestSite(t)
	hub, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(testPrivateParent(t), "hidden-marker.support.html")
	before := storageFiles(t, root)
	r := readSupportReport(t, "offline", "ok", "--site", root, "--html", archive)
	for k, v := range map[string]string{"site": "site_verified", "control": "not_run", "journal": "journal_absent", "tls": "tls_disabled", "ports": "ports_free", "schema": "schema_ok", "audit": "audit_ok", "registration": "registration_ok", "storage": "storage_ok", "checkpoint": "checkpoint_missing"} {
		expectSupport(t, r, k, v)
	}
	file, err := readUpdateFile(archive, 64<<10)
	if err != nil || !bytes.Contains(file, []byte("default-src 'none'")) || !bytes.Contains(file, []byte("维护者的摘要")) {
		t.Fatal("missing or unsafe static report", err)
	}
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"support-report", "--site", root}, &out, io.Discard); err != nil || !strings.Contains(out.String(), "停机检查") || !strings.Contains(out.String(), supportSharing) {
		t.Fatal("missing operator guidance", err)
	}
	raw, _ := json.Marshal(r)
	for _, secret := range []string{strings.TrimSpace(hub.AdminToken), hub.AuditKey, hub.ApproverToken, site.NodeID, root, archive, "hidden-marker", "127.0.0.1", "<script", "http://", "https://", "TRAP_", ".env"} {
		if secret != "" && strings.Contains(out.String()+string(file)+string(raw), secret) {
			t.Fatal("private detail in support output")
		}
	}
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("report changed site")
	}
	if err := backup.RecordRehearsal(hub.StateDir, hub.AuditKey, time.Now().Add(-8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	old := readSupportReport(t, "offline", "warning", "--site", root)
	expectSupport(t, old, "checkpoint", "checkpoint_old")
	if err := backup.RecordRehearsal(hub.StateDir, hub.AuditKey, time.Now()); err != nil {
		t.Fatal(err)
	}
	fresh := readSupportReport(t, "offline", "ok", "--site", root)
	expectSupport(t, fresh, "checkpoint", "checkpoint_recent")
	future := time.Now().Add(time.Hour)
	if err := backup.RecordRehearsal(hub.StateDir, hub.AuditKey, future); err != nil {
		t.Fatal(err)
	}
	journal := restartJournal{Events: []restartEvent{{Sequence: 1, Time: future.Unix(), Run: strings.Repeat("A", 26), State: "cancelled", Limit: 1}}}
	journal.MAC = journal.tag(hub.AuditKey)
	journalData, err := json.Marshal(journal)
	if err != nil {
		t.Fatal(err)
	}
	updateWrite(t, filepath.Join(hub.StateDir, restartFile), journalData)
	clock := readSupportReport(t, "offline", "unknown", "--site", root)
	expectSupport(t, clock, "checkpoint", "checkpoint_unknown")
	expectSupport(t, clock, "journal", "journal_invalid")
	updateWrite(t, filepath.Join(hub.StateDir, "control-backup-rehearsal.json"), []byte("hidden-marker"))
	updateWrite(t, filepath.Join(hub.StateDir, restartFile), []byte("<script>hidden-marker</script>"))
	before = storageFiles(t, root)
	bad := readSupportReport(t, "offline", "unknown", "--site", root)
	expectSupport(t, bad, "checkpoint", "checkpoint_unknown")
	expectSupport(t, bad, "journal", "journal_invalid")
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("bad receipt rewritten")
	}
}

func TestSupportReportPersonalAndArguments(t *testing.T) {
	home := backupTestHome(t)
	missing := readSupportReport(t, "unknown", "unknown", "--personal")
	expectSupport(t, missing, "site", "site_unavailable")
	if files, err := os.ReadDir(home); err != nil || len(files) != 0 {
		t.Fatal("personal inspection created profile")
	}
	root, err := personalSitePath()
	if err != nil || !snapshotUnder(home, root) || privatefile.MkdirAll(filepath.Dir(root)) != nil {
		t.Fatal("invalid test profile")
	}
	func() {
		args := []string{"setup", "--site", root, "--json"}
		for _, flag := range []string{"--control-port", "--http-port", "--ssh-port"} {
			l := wizardPort(t)
			defer l.Close()
			args = append(args, flag, strconv.Itoa(l.Addr().(*net.TCPAddr).Port))
		}
		if err := Run(t.Context(), args, io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
	}()
	before := storageFiles(t, home)
	readSupportReport(t, "offline", "ok", "--personal")
	for _, args := range [][]string{{}, {"--unknown", "hidden-marker"}, {"--site", "relative"}, {"--personal", "--site", root}, {"--personal", "--personal"}, {"--personal", "--json", "--json"}, {"--site", root, "--site", root}, {"--personal", "--html", "hidden-marker"}} {
		var b bytes.Buffer
		err := Run(t.Context(), append([]string{"support-report"}, args...), &b, &b)
		if !errors.Is(err, errSupportArgs) || b.Len() != 0 || strings.Contains(err.Error(), "hidden-marker") {
			t.Fatal("argument handling reflected unsafe values")
		}
	}
	dir := testPrivateParent(t)
	existing := filepath.Join(dir, "hidden-marker.support.html")
	updateWrite(t, existing, []byte("keep"))
	files := storageFiles(t, dir)
	for _, target := range []string{existing, filepath.Join(dir, "hidden-marker.html"), filepath.Join(dir, "missing", "hidden-marker.support.html"), filepath.Join(root, "inside.support.html"), filepath.Join(root, "terminal", "inside.support.html")} {
		var out bytes.Buffer
		err := Run(t.Context(), []string{"support-report", "--personal", "--html", target}, &out, &out)
		if !errors.Is(err, errSupportOutput) || out.Len() != 0 {
			t.Fatal("invalid destination accepted")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Run(ctx, []string{"support-report", "--personal", "--html", filepath.Join(dir, "cancelled.support.html")}, io.Discard, io.Discard); !errors.Is(err, errSupportCancel) {
		t.Fatal("cancelled report was published")
	}
	if !maps.Equal(before, storageFiles(t, home)) || !maps.Equal(files, storageFiles(t, dir)) {
		t.Fatal("invalid request wrote files")
	}
	first := filepath.Join(dir, "reports")
	if err := privatefile.Mkdir(first); err != nil {
		t.Fatal(err)
	}
	opt := supportOptions{root: root, html: filepath.Join(first, "changed.support.html")}
	pinned, err := opt.destination()
	if err != nil || os.Rename(first, filepath.Join(dir, "reports-prior")) != nil || privatefile.Mkdir(first) != nil {
		t.Fatal("could not prepare a last-minute report directory change")
	}
	if pinned.prepare(t.Context()) == nil {
		t.Fatal("report accepted a replaced output directory")
	}
}

func TestSupportReportExclusionAndSidecars(t *testing.T) {
	root, site := backupTestSite(t)
	before := storageFiles(t, root)
	locked := func(label string) {
		r := readSupportReport(t, "unknown", "unknown", "--site", root)
		expectSupport(t, r, "access", label)
		expectSupport(t, r, "control", "not_run")
		expectSupport(t, r, "schema", "not_run")
		expectSupport(t, r, "storage", "not_run")
	}
	for _, lock := range []func(string, bool) (func(), error){lockSupervisor, lockSiteManifest} {
		release, err := lock(root, true)
		if err != nil {
			t.Fatal(err)
		}
		func() { defer release(); locked("busy") }()
	}
	func() {
		for i, role := range localRoles {
			fp, err := storage.OpenPrivate(filepath.Join(root, role, ".env"))
			if err != nil {
				t.Fatal(err)
			}
			defer fp.Close()
			if err := lockSiteFile(fp, true); err != nil {
				t.Fatal(err)
			}
			defer unlockSiteFile(fp)
			if i == 0 {
				locked("mixed")
			}
		}
		locked("busy")
	}()
	l, err := net.Listen("tcp4", site.address("sensor"))
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer l.Close()
		r := readSupportReport(t, "unknown", "critical", "--site", root)
		expectSupport(t, r, "ports", "ports_busy")
		expectSupport(t, r, "schema", "not_run")
	}()
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("busy inspection wrote site")
	}
	wal := filepath.Join(root, "control", "control.db-wal")
	updateWrite(t, wal, []byte("hidden-marker"))
	before = storageFiles(t, root)
	r := readSupportReport(t, "offline", "critical", "--site", root)
	expectSupport(t, r, "schema", "sidecars")
	expectSupport(t, r, "storage", "not_run")
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("sidecar was touched")
	}
}

func TestSupportReportTLSAndUnownedListener(t *testing.T) {
	root, site := backupTestSite(t)
	runtimeTLSFixture(t, root)
	expectSupport(t, readSupportReport(t, "offline", "ok", "--site", root), "tls", "tls_ok")
	func() {
		listener, err := net.Listen("tcp4", site.address("control"))
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		blocked := readSupportReport(t, "unknown", "critical", "--site", root)
		expectSupport(t, blocked, "ports", "ports_busy")
		expectSupport(t, blocked, "control", "not_run")
		if err := listener.(*net.TCPListener).SetDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		if conn, err := listener.Accept(); err == nil {
			conn.Close()
			t.Fatal("contacted an unowned port")
		} else if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal("could not verify that no probe was sent")
		}
	}()
	path := filepath.Join(root, "sensor", "cert.pem")
	updateWrite(t, path, []byte("hidden-marker"))
	r := readSupportReport(t, "offline", "critical", "--site", root)
	expectSupport(t, r, "tls", "tls_invalid")
}

func TestSupportReportRetirementAndPrivacy(t *testing.T) {
	root, _ := backupTestSite(t)
	name := retiredPrefix + strings.Repeat("a", 64)
	if err := privatefile.Mkdir(filepath.Join(root, name)); err != nil {
		t.Fatal(err)
	}
	r := readSupportReport(t, "retired", "warning", "--site", root)
	expectSupport(t, r, "access", "retired")
	expectSupport(t, r, "profile", "not_run")
	updateWrite(t, filepath.Join(root, name, "hidden-marker"), []byte("hidden-marker"))
	expectSupport(t, readSupportReport(t, "unknown", "critical", "--site", root), "access", "marker_invalid")
	fresh, _ := backupTestSite(t)
	updateWrite(t, filepath.Join(fresh, "sensor", ".env"), []byte("TRAP_CONTROL_URL=https://hidden-marker.invalid\n"))
	expectSupport(t, readSupportReport(t, "offline", "critical", "--site", fresh), "profile", "profile_invalid")
	if runtime.GOOS != "windows" {
		if err := os.Chmod(fresh, 0755); err != nil {
			t.Fatal(err)
		}
		expectSupport(t, readSupportReport(t, "unknown", "unknown", "--site", fresh), "site", "site_unavailable")
	}
}
func TestSupportReportUpgradeAndRollback(t *testing.T) {
	path := func(p string) string {
		v, err := filepath.EvalSymlinks(p)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	root := path(previousTestSite(t))
	before := storageFiles(t, root)
	prev := readSupportReport(t, "offline", "critical", "--site", root)
	expectSupport(t, prev, "schema", "upgrade_required")
	expectSupport(t, prev, "storage", "not_run")
	next, rollback := exerciseSiteUpgrade(t, root)
	expectSupport(t, readSupportReport(t, "offline", "ok", "--site", path(next)), "schema", "schema_ok")
	expectSupport(t, readSupportReport(t, "offline", "critical", "--site", path(rollback)), "schema", "upgrade_required")
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("changed previous schema")
	}
}

func TestSupportReportAssessmentVocabulary(t *testing.T) {
	zero, backlog := 0, 10
	ready := siteRoleStatus{State: "ready", Pending: &zero}
	degraded := siteRoleStatus{State: "degraded", Pending: &backlog}
	unknown := siteRoleStatus{State: "unknown", Pending: &zero}
	stale := siteRoleStatus{State: "stale", Pending: &backlog}
	for _, c := range []struct {
		samples []siteRoleStatus
		want    string
	}{
		{[]siteRoleStatus{ready, ready}, "no_pending"},
		{[]siteRoleStatus{ready, degraded}, "pending"},
		{[]siteRoleStatus{ready, unknown}, "queue_unknown"},
		{[]siteRoleStatus{ready, stale}, "queue_unknown"},
		{[]siteRoleStatus{degraded}, "pending_incomplete"},
		{[]siteRoleStatus{degraded, unknown}, "pending_incomplete"},
	} {
		if got := supportDeliveryReason(c.samples); got != c.want {
			t.Fatalf("delivery classification = %s, want %s", got, c.want)
		}
	}
	s := supportScan{mode: "offline", checks: map[string]string{"site": "hidden-marker"}}
	a := storage.Assessment{Sample: storage.Report{Complete: true}}
	for _, code := range []string{"quota_pressure", "old_backlog", "archive_due", "free_space_low", "hidden-marker"} {
		a.Findings = append(a.Findings, storage.Finding{Level: "critical", Code: code, Area: "hidden-marker", Action: "hidden-marker"})
	}
	s.storage(a)
	r := s.report(time.Now())
	expectSupport(t, r, "site", "unverified")
	expectSupport(t, r, "storage", "storage_unknown")
	expectSupport(t, r, "quota", "quota_critical")
	expectSupport(t, r, "retention", "archive_due")
	expectSupport(t, r, "backlog", "backlog")
	expectSupport(t, r, "disk", "disk_low")
	if r.Status != "critical" || len(r.Advice) < 4 || strings.Contains(r.terminal(), "hidden-marker") {
		t.Fatal("assessment values escaped the allowlist")
	}
}
