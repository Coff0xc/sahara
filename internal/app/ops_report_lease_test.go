package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/opsreport"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestOpsReportRollingColdCompatibility(t *testing.T) {
	site, local := testLocalSite(t)
	cfg, err := local.roleConfig(site, "control")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	before := storageFiles(t, site)
	parent := siteSnapshotFolder(t)
	args := []string{"--site", site, "--directory", parent, "--days", "3", "--timezone", "UTC"}
	locked, err := lockSiteManifest(site, false)
	if err != nil {
		t.Fatal(err)
	}
	calendarCLI(t, errSiteBusy, args...)
	locked()
	first := calendarCLI(t, nil, args...)
	if first.Period != "" || first.Reused != nil {
		t.Fatal("rolling report unexpectedly marked periodic")
	}
	check := func(dir string, partial bool) {
		t.Helper()
		receipt, err := verifyOpsReport(dir, cfg.AuditKey)
		if err != nil || receipt.Version != 1 || receipt.Calendar != nil {
			t.Fatal("rolling manifest changed", err)
		}
		raw, err := opsFile(filepath.Join(dir, "operations.json"))
		var report opsreport.Report
		if err != nil || json.Unmarshal(raw, &report) != nil || report.Window.Calendar != nil || report.Window.Partial != partial || report.Window.Days != 3 {
			t.Fatal("unexpected rolling window", err)
		}
	}
	check(first.Directory, true)
	second := calendarCLI(t, nil, append(args, "--end", "2024-03-01")...)
	check(second.Directory, false)
	stopCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	sink := &opsStopWriter{stop: cancel}
	if err := Run(stopCtx, append([]string{"report", "--interval", "1m"}, args...), sink, io.Discard); err != nil {
		t.Fatal(err)
	}
	var repeated calendarStatus
	if stopCtx.Err() != context.Canceled || json.Unmarshal(sink.Bytes(), &repeated) != nil || repeated.Directory == first.Directory {
		t.Fatal("rolling interval did not preserve fresh output and cancellation")
	}
	check(repeated.Directory, true)
	// Existing deployments can also name the role's state directory.
	t.Chdir(cfg.StateDir)
	t.Setenv("TRAP_AUDIT_KEY", cfg.AuditKey)
	args[0], args[1] = "--state-dir", cfg.StateDir
	check(calendarCLI(t, nil, args...).Directory, true)
	if !maps.Equal(before, storageFiles(t, site)) {
		t.Fatal("rolling or interval report changed cold source files")
	}
}

func TestOpsReportCalendarColdLease(t *testing.T) {
	ctx := t.Context()
	site, local := testLocalSite(t)
	cfg, err := local.roleConfig(site, "control")
	if err != nil {
		t.Fatal(err)
	}
	c := opsOptions{site: site}
	path := filepath.Join(cfg.StateDir, "control.db")
	dir := filepath.Join(t.TempDir(), "reports")
	args := []string{"--site", site, "--directory", dir, "--period", "day", "--timezone", "UTC"}
	before := storageFiles(t, site)
	if !standaloneQuiet(path) {
		t.Fatal("expected a stopped fixture")
	}
	// A running process can hold the site lock before opening SQLite.
	release, err := lockSiteManifest(site, false)
	if err != nil {
		t.Fatal(err)
	}
	calendarCLI(t, errSiteBusy, args...)
	release()
	unlock, err := controlProfileLease(cfg.StateDir, false)
	if err != nil {
		t.Fatal(err)
	}
	calendarCLI(t, errReportLease, args...)
	unlock()
	calendarCLI(t, errReportLease, "--state-dir", cfg.StateDir, "--directory", dir, "--period", "day", "--timezone", "UTC")
	if !maps.Equal(before, storageFiles(t, site)) {
		t.Fatal("unproven cold read changed the site")
	}
	scope, err := c.reportAccess(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.close()
	if !scope.offline {
		t.Fatal("expected exclusive access")
	}
	if unlock, err := holdSiteAccess(site, ""); err == nil {
		unlock()
		t.Fatal("cold lease did not exclude running roles")
	}
	if unlock, err := controlProfileLease(cfg.StateDir, false); err == nil {
		unlock()
		t.Fatal("cold lease did not exclude a direct control writer")
	}
	// Even an unexpected new WAL from a non-cooperating program must
	// invalidate the output. Only a private synthetic fixture is used.
	err = withOpsSnapshot(ctx, cfg, scope, func(*sql.Tx) error {
		if err := privatefile.WriteExclusive(path+"-wal", []byte("synthetic")); err != nil {
			t.Fatal(err)
		}
		return nil
	})
	if !errors.Is(err, errReportState) {
		t.Fatal("new sidecar during read", err)
	}
	scope.close()
	calendarCLI(t, errReportState, args...)
	if raw, err := os.ReadFile(path + "-wal"); err != nil || string(raw) != "synthetic" {
		t.Fatal("unexpected WAL was altered")
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unproven state was published")
	}
}

func TestOpsReportCalendarStandaloneColdProfile(t *testing.T) {
	state := siteSnapshotFolder(t)
	t.Chdir(state)
	key := strings.Repeat("s", 48)
	t.Setenv("TRAP_AUDIT_KEY", key)
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(state, "control.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		return db.Audit(ctx, tx, "report_source", nil)
	}); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	dir := siteSnapshotFolder(t)
	args := []string{"--state-dir", state, "--directory", dir, "--timezone", "UTC", "--period", "day"}
	before := storageFiles(t, state)
	calendarCLI(t, errReportLease, args...)
	if !maps.Equal(before, storageFiles(t, state)) {
		t.Fatal("missing profile treated as an offline lease")
	}
	if err := privatefile.WriteExclusive(filepath.Join(state, ".env"), []byte("TRAP_AUDIT_KEY="+key+"\n")); err != nil {
		t.Fatal(err)
	}
	before = storageFiles(t, state)
	held, err := controlProfileLease(state, false)
	if err != nil {
		t.Fatal(err)
	}
	calendarCLI(t, errReportLease, args...)
	held()
	calendarCLI(t, nil, args...)
	calendarCLI(t, nil, args[:6]...)
	if !maps.Equal(before, storageFiles(t, state)) {
		t.Fatal("explicit standalone cold source changed")
	}
}

func TestOpsReportCalendarColdStateRecheck(t *testing.T) {
	ctx := t.Context()
	site, local := testLocalSite(t)
	cfg, err := local.roleConfig(site, "control")
	if err != nil {
		t.Fatal(err)
	}
	c := opsOptions{site: site}
	path := filepath.Join(cfg.StateDir, "control.db")
	scope, err := c.reportAccess(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.close()
	err = withOpsSnapshot(ctx, cfg, scope, func(*sql.Tx) error {
		stamp := scope.main.ModTime().Add(-time.Hour)
		return os.Chtimes(path, stamp, stamp)
	})
	if !errors.Is(err, errReportState) {
		t.Fatal("file time change accepted", err)
	}
	scope.close()
	if scope.matches(ctx, path) {
		t.Fatal("released scope reused")
	}
}

func TestOpsReportCalendarWALSnapshotAndShutdown(t *testing.T) {
	ctx := t.Context()
	site, local := testLocalSite(t)
	cfg, err := local.roleConfig(site, "control")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cfg.StateDir, "control.db")
	db, err := store.OpenWriter(ctx, path, cfg.AuditKey, filepath.Join(t.TempDir(), "replica.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c := opsOptions{site: site}
	scope, err := c.reportAccess(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.close()
	if scope.offline {
		t.Fatal("ignored active WAL")
	}
	var count, concurrent, after int
	const query = "SELECT COUNT(*) FROM audit"
	err = withOpsSnapshot(ctx, cfg, scope, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, query).Scan(&count); err != nil {
			t.Fatal(err)
		}
		// Commit while this transaction remains open; the report must
		// still observe the initial snapshot of the authenticated history.
		if err := db.Write(ctx, func(next *sql.Tx) error {
			return db.Audit(ctx, next, "concurrent_fixture", map[string]any{})
		}); err != nil {
			t.Fatal(err)
		}
		return tx.QueryRowContext(ctx, query).Scan(&concurrent)
	})
	if err != nil || db.DB.QueryRowContext(ctx, query).Scan(&after) != nil || count != concurrent || count+1 != after || !db.ReplicaReady() {
		t.Fatalf("snapshot mismatch %d %d %d %v", count, concurrent, after, err)
	}
	if err := withOpsSnapshot(ctx, cfg, scope, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, query).Scan(&concurrent)
	}); err != nil || concurrent != after {
		t.Fatal("new snapshot missed the committed WAL", err)
	}
	// The service exits after access selection, before SQLite opens.
	if err := db.Close(); err != nil || !standaloneQuiet(path) {
		t.Fatal("clean shutdown failed", err)
	}
	stopped := storageFiles(t, site)
	err = withOpsSnapshot(ctx, cfg, scope, func(*sql.Tx) error {
		t.Fatal("stale online lease used after shutdown")
		return nil
	})
	if !errors.Is(err, errReportState) || !maps.Equal(stopped, storageFiles(t, site)) {
		t.Fatal("shutdown hand-off created sidecars", err)
	}
	scope.close()
	calendarCLI(t, nil, "--site", site, "--directory", filepath.Join(t.TempDir(), "reports"), "--timezone", "UTC", "--period", "day")
	if !maps.Equal(stopped, storageFiles(t, site)) {
		t.Fatal("stopped paired source changed on retry")
	}
}
