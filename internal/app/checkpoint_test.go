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

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestCheckpointRehearsalRotationAndVerification(t *testing.T) {
	site, _ := testLocalSite(t)
	dir := filepath.Join(t.TempDir(), "备份's #2")
	run := func(args ...string) (checkpointReport, error) {
		var output bytes.Buffer
		var report checkpointReport
		err := Run(t.Context(), append([]string{"checkpoint", "--site", site}, args...), &output, io.Discard)
		if err == nil {
			err = json.Unmarshal(output.Bytes(), &report)
		}
		return report, err
	}
	create := func() string {
		t.Helper()
		report, err := run("--directory", dir, "--keep", "1", "--record-status")
		if err != nil || !report.Recovery.AuditKeyExercised || report.Recovery.Schema != store.SchemaVersion || report.VerifiedAt.IsZero() {
			t.Fatalf("invalid checkpoint: %+v err=%v", report, err)
		}
		return filepath.Join(dir, report.Name)
	}
	first := create()
	testDoctor(t, site, true)
	if _, err := privatefile.StatRegular(first); err != nil {
		t.Fatal(err)
	}
	if _, err := run("--verify", first); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "restored")
	if _, err := run("--verify", first, "--restore-to", target); err != nil {
		t.Fatal(err)
	}
	if _, err := privatefile.StatRegular(filepath.Join(target, "control.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := run("--verify", first, "--restore-to", target); err == nil {
		t.Fatal("accepted existing target")
	}
	foreign := filepath.Join(dir, "control-20000101T000000.000000000Z-"+strings.Repeat("b", 64)+".db")
	if err := privatefile.WriteExclusive(foreign, []byte("unrelated")); err != nil {
		t.Fatal(err)
	}
	latest := create()
	if _, err := os.Stat(first); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old verified checkpoint not rotated", err)
	}
	if body, err := os.ReadFile(foreign); err != nil || string(body) != "unrelated" {
		t.Fatal("foreign file affected", err)
	}
	if err := os.WriteFile(latest, []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := run("--verify", latest); err == nil {
		t.Fatal("accepted changed snapshot")
	}
	next := create()
	if _, err := os.Stat(latest); err != nil {
		t.Fatal("deleted damaged checkpoint", err)
	}
	if _, err := run("--verify", next); err != nil {
		t.Fatal(err)
	}
	if _, err := run("--directory", dir, "--interval", "1m"); err == nil {
		t.Fatal("accepted unbounded recurring snapshots")
	}
	if _, err := run("--directory", dir, "--interval", "1s", "--keep", "2"); err == nil {
		t.Fatal("invalid interval")
	}
}

func TestCheckpointFailureNeverPublishesOrRotates(t *testing.T) {
	cfg := config.Defaults()
	cfg.StateDir = filepath.Join(t.TempDir(), "source")
	cfg.AuditKey = strings.Repeat("k", 48)
	dir := filepath.Join(t.TempDir(), "snapshots")
	if err := snapshotControl(t.Context(), cfg, filepath.Join(dir, "empty.db")); err == nil {
		t.Fatal("accepted missing source")
	}
	if _, err := os.Stat(cfg.StateDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created missing source", err)
	}
	db, err := store.Open(t.Context(), filepath.Join(cfg.StateDir, "control.db"), cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := createCheckpoint(t.Context(), cfg, dir, 1); err == nil {
		t.Fatal("checkpoint claimed verification with no authenticated state")
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error { return db.Audit(t.Context(), tx, "fixture", nil) }); err != nil {
		t.Fatal(err)
	}
	good, err := createCheckpoint(t.Context(), cfg, dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	invalid := cfg
	invalid.AuditKey = strings.Repeat("w", 48)
	if _, err := createCheckpoint(t.Context(), invalid, dir, 1); err == nil {
		t.Fatal("unexpected success with wrong key")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := createCheckpoint(ctx, cfg, dir, 1); err == nil {
		t.Fatal("accepted canceled run")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != good.Name {
		t.Fatal("failed run affected existing snapshot", entries, err)
	}
	if err := snapshotControl(t.Context(), cfg, filepath.Join(dir, good.Name)); !errors.Is(err, os.ErrExist) {
		t.Fatal("manual backup replaced existing checkpoint", err)
	}
}
