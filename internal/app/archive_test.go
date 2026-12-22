package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

func testArchiveObservation() model.Observation {
	return model.Observation{EventID: uuid.New(), SensorID: "archive-test-http", SessionKey: strings.Repeat("a", 64), PeerRef: strings.Repeat("b", 24), Transport: "http", Target: "root", Method: "GET", Signals: []model.Signal{}, Canary: "", Evidence: ""}
}

func TestArchiveOutboxCLIRoundTripAndVerifiedPrune(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	database := filepath.Join(root, "outbox.db")
	outbox, err := delivery.OpenOutbox(ctx, database, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := outbox.Put(ctx, testArchiveObservation()); err != nil {
		t.Fatal(err)
	}
	if err := outbox.Close(); err != nil {
		t.Fatal(err)
	}
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRAP_EVIDENCE_KEY", key)
	archiveDir := filepath.Join(root, "archive")
	checkpoint := filepath.Join(root, "archive.checkpoint.json")
	var stdout, stderr bytes.Buffer
	if err := Run(ctx, []string{"archive-outbox", "--database", database, "--output", archiveDir, "--checkpoint", checkpoint}, &stdout, &stderr); err != nil {
		t.Fatalf("archive-outbox failed: %v; stderr=%s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "records=1") {
		t.Fatalf("archive output does not report row count: %s", stdout.String())
	}
	stdout.Reset()
	if err := Run(ctx, []string{"verify-archive", "--archive", archiveDir, "--checkpoint", checkpoint}, &stdout, &stderr); err != nil {
		t.Fatalf("verify-archive failed: %v", err)
	}
	stdout.Reset()
	if err := Run(ctx, []string{"prune-archived-outbox", "--database", database, "--archive", archiveDir, "--checkpoint", checkpoint}, &stdout, &stderr); err != nil {
		t.Fatalf("prune-archived-outbox failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "pruned after verification: 1") {
		t.Fatalf("prune output is unclear: %s", stdout.String())
	}
	stdout.Reset()
	if err := Run(ctx, []string{"restore-archived-outbox", "--database", database, "--archive", archiveDir, "--checkpoint", checkpoint}, &stdout, &stderr); err != nil {
		t.Fatalf("restore-archived-outbox failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "restored idempotently: 1") {
		t.Fatalf("restore output is unclear: %s", stdout.String())
	}
	if _, err := os.Stat(checkpoint); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveOutboxCLIRejectsEmptyQueueWithoutCreatingArtifact(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	database := filepath.Join(root, "outbox.db")
	outbox, err := delivery.OpenOutbox(ctx, database, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := outbox.Close(); err != nil {
		t.Fatal(err)
	}
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRAP_EVIDENCE_KEY", key)
	archiveDir := filepath.Join(root, "empty-archive")
	checkpoint := filepath.Join(root, "empty-checkpoint.json")
	var stdout, stderr bytes.Buffer
	if err := Run(ctx, []string{"archive-outbox", "--database", database, "--output", archiveDir, "--checkpoint", checkpoint}, &stdout, &stderr); err == nil {
		t.Fatal("empty queue archive unexpectedly succeeded")
	}
	if _, err := os.Stat(archiveDir); !os.IsNotExist(err) {
		t.Fatalf("empty queue created archive directory: %v", err)
	}
	if _, err := os.Stat(checkpoint); !os.IsNotExist(err) {
		t.Fatalf("empty queue created checkpoint: %v", err)
	}
}
