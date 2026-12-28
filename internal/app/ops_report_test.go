package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/opsreport"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

type opsStopWriter struct {
	bytes.Buffer
	stop context.CancelFunc
}

func (w *opsStopWriter) Write(b []byte) (int, error) {
	n, err := w.Buffer.Write(b)
	w.stop()
	return n, err
}

func TestOpsReportCLIOnPairedStore(t *testing.T) {
	site, local := testLocalSite(t)
	cfg, err := local.roleConfig(site, "control")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	path := filepath.Join(cfg.StateDir, "control.db")
	copy := filepath.Join(t.TempDir(), "mirror.db")
	db, err := store.OpenWriter(ctx, path, cfg.AuditKey, copy)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	commit := func() string {
		var id string
		if err := db.DB.QueryRowContext(ctx, "SELECT commit_id FROM recovery_pair WHERE id=1").Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	audit := func() {
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			return db.Audit(ctx, tx, "report_test", map[string]any{"internal": "private-fixture"})
		}); err != nil {
			t.Fatal(err)
		}
	}
	audit()
	before := commit()
	dir := filepath.Join(t.TempDir(), "reports")
	var out bytes.Buffer
	args := []string{"report", "--site", site, "--timezone", "Asia/Shanghai", "--days", "3", "--directory", dir}
	if err := Run(ctx, args, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if before != commit() || !db.ReplicaReady() {
		t.Fatal("read changed replica state")
	}
	var status struct {
		Directory, Status string
		Files             int
	}
	if json.Unmarshal(out.Bytes(), &status) != nil || status.Files != 2 || status.Status != "verified" || filepath.Dir(status.Directory) != dir {
		t.Fatal("missing private result")
	}
	verify := []string{"report", "verify", "--site", site, "--directory", status.Directory}
	if err := Run(ctx, verify, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := Run(ctx, append(append([]string(nil), verify...), "--directory", status.Directory), io.Discard, io.Discard); err == nil {
		t.Fatal("verify accepted a repeated directory")
	}
	if err := Run(ctx, append(append([]string(nil), args...), "--days", "3"), io.Discard, io.Discard); err == nil {
		t.Fatal("rolling report accepted a repeated boundary")
	}
	expired, expire := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer expire()
	if err := Run(expired, args, io.Discard, io.Discard); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("rolling report hid its deadline", err)
	}
	var parse bytes.Buffer
	bad := "synthetic-report-flag-value"
	if err := runOpsReport(ctx, []string{"--days", bad}, &parse, &parse); err == nil || strings.Contains(err.Error()+parse.String(), bad) {
		t.Fatal("unsafe report flag diagnostic")
	}
	for _, name := range []string{"operations.json", "operations.html", "receipt.json"} {
		body, err := opsFile(filepath.Join(status.Directory, name))
		if err != nil || len(body) < 32 || bytes.Contains(body, []byte("private-fixture")) || bytes.Contains(body, []byte(cfg.AuditKey)) ||
			bytes.Contains(body, []byte(cfg.AdminToken)) || bytes.Contains(body, []byte(site)) {
			t.Fatal("private metadata in output", name, err)
		}
	}
	if _, err := verifyOpsReport(status.Directory, strings.Repeat("x", 48)); err == nil {
		t.Fatal("accepted other key")
	}
	file := filepath.Join(status.Directory, "operations.json")
	link := filepath.Join(dir, "report-copy.json")
	if err := os.Link(file, link); err == nil {
		if _, err := opsFile(file); err == nil {
			t.Fatal("accepted a multi-link report file")
		}
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(status.Directory, "operations.html"), []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Run(ctx, verify, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted modified report")
	}
	if err := Run(ctx, []string{"report", "--site", site, "--directory", filepath.Join(site, "reports")}, io.Discard, io.Discard); err == nil {
		t.Fatal("allowed report inside managed site")
	}
	stopCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	sink := &opsStopWriter{stop: cancel}
	if err := Run(stopCtx, append(args, "--format", "json", "--interval", "1m"), sink, io.Discard); err != nil {
		t.Fatal(err)
	}
	if strings.Count(sink.String(), "verified") != 1 || stopCtx.Err() != context.Canceled || before != commit() {
		t.Fatal("foreground cancellation or unexpected write")
	}
	audit()
	if before == commit() {
		t.Fatal("replica no longer advances")
	}
}

func TestOpsReportDoesNotCreateOrMigrate(t *testing.T) {
	ctx := t.Context()
	cfg := config.Defaults()
	cfg.StateDir = filepath.Join(t.TempDir(), "control")
	cfg.AuditKey = strings.Repeat("a", 48)
	if err := privatefile.Mkdir(cfg.StateDir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cfg.StateDir, "control.db")
	now := time.Now()
	w, _ := opsreport.NewWindow("UTC", "", 7, now)
	if _, err := readOpsReport(ctx, cfg, w, now); !errors.Is(err, errReportRead) {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created missing control database")
	}
	db, err := store.Open(ctx, path, cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.Exec("PRAGMA user_version=1"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readOpsReport(ctx, cfg, w, now); !errors.Is(err, opsreport.ErrSchema) {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("legacy control state modified")
	}
}
