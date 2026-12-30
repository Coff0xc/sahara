package app

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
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
	if _, err := createCheckpoint(t.Context(), cfg, dir, 1, false); err == nil {
		t.Fatal("checkpoint claimed verification with no authenticated state")
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error { return db.Audit(t.Context(), tx, "fixture", nil) }); err != nil {
		t.Fatal(err)
	}
	good, err := createCheckpoint(t.Context(), cfg, dir, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	invalid := cfg
	invalid.AuditKey = strings.Repeat("w", 48)
	if _, err := createCheckpoint(t.Context(), invalid, dir, 1, false); err == nil {
		t.Fatal("unexpected success with wrong key")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := createCheckpoint(ctx, cfg, dir, 1, false); err == nil {
		t.Fatal("accepted canceled run")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 || entries[0].Name() != checkpointLockName || entries[1].Name() != good.Name {
		t.Fatal("failed run affected existing snapshot", entries, err)
	}
	if err := snapshotControl(t.Context(), cfg, filepath.Join(dir, good.Name)); !errors.Is(err, os.ErrExist) {
		t.Fatal("manual backup replaced existing checkpoint", err)
	}
}

func TestCheckpointDirectoryLease(t *testing.T) {
	if marker := os.Getenv("SAHARA_CHECKPOINT_TEST_LEASE"); marker != "" {
		rel, err := filepath.Rel(os.TempDir(), marker)
		if err != nil || !filepath.IsLocal(rel) || filepath.Base(marker) != checkpointLockName {
			t.Fatal("lease fixture must be inside the test temporary directory")
		}
		file, err := storage.OpenPrivate(marker)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if err := lockSiteFile(file, true); err != nil {
			t.Fatal(err)
		}
		defer unlockSiteFile(file)
		fmt.Fprintln(os.Stdout, "lease-held")
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
		return
	}
	site, _ := testLocalSite(t)
	dir := filepath.Join(t.TempDir(), "checkpoints")
	run := func(args ...string) (checkpointReport, error) {
		var out bytes.Buffer
		var report checkpointReport
		err := Run(t.Context(), append([]string{"checkpoint", "--site", site}, args...), &out, io.Discard)
		if err == nil {
			err = json.Unmarshal(out.Bytes(), &report)
		}
		return report, err
	}
	first, err := run("--directory", dir, "--keep", "1")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, first.Name)
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, checkpointLockName)
	if err := privatefile.WriteExclusive(marker, nil); err != nil && !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCheckpointDirectoryLease$")
	child.Env = append(os.Environ(), "SAHARA_CHECKPOINT_TEST_LEASE="+marker)
	input, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	output, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	child.Stderr = &stderr
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		if !waited {
			_ = input.Close()
			_ = child.Wait()
		}
	}()
	ready, err := bufio.NewReader(output).ReadString('\n')
	if err != nil || strings.TrimSpace(ready) != "lease-held" {
		t.Fatalf("independent lock process did not acquire its lease: %q %v", ready, err)
	}
	if _, err := run("--directory", dir, "--keep", "1"); !errors.Is(err, errCheckpointBusy) {
		t.Fatalf("checkpoint published or misreported the independent output directory lease: %v", err)
	}
	after, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("refused run changed the verified checkpoint", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("refused run left an incomplete checkpoint: %v %v", entries, err)
	}
	// Abrupt exit, not a cooperative unlock, exercises the actual OS lease
	// recovery used after the backup job's process dies.
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	err = child.Wait()
	waited = true
	var terminated *exec.ExitError
	if !errors.As(err, &terminated) {
		t.Fatalf("independent lock process did not terminate abruptly: %v %s", err, stderr.String())
	}
	second, err := run("--directory", dir, "--keep", "1")
	if err != nil || second.Pruned != 1 || second.Name == first.Name {
		t.Fatalf("released lease did not resume backup and rotation: %+v %v", second, err)
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("previous verified checkpoint was not rotated", err)
	}
	if _, err := run("--verify", filepath.Join(dir, second.Name)); err != nil {
		t.Fatal("new checkpoint cannot be independently restored", err)
	}
}
