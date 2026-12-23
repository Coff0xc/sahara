package app

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/aidecoy"
	"github.com/Coff0xc/sahara/internal/decoyjournal"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/google/uuid"
)

func TestAIVerifyCLICompleteTamperedAndMissingKey(t *testing.T) {
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "events.db")
	journal, err := decoyjournal.Open(path, key, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	event := aidecoy.Event{
		EventID: uuid.NewString(), ScenarioID: "verify-test", ScenarioRevision: 1,
		PlacementID: "config", CredentialID: "cred-verify", Operation: "inference_requested", Outcome: "accepted",
		RequestModel: "verify-model", MessageCount: 1, PeerIP: "198.51.100.9",
		UserAgent: "never-print-this-agent", Excerpt: "never-print-this-evidence",
		RawRequestSHA256: strings.Repeat("a", 64), OccurredAt: time.Now().UTC(),
	}
	if err := journal.Record(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	args := []string{"ai-verify", "--database", path}
	var stdout, stderr bytes.Buffer
	t.Setenv("TRAP_AIDECOY_EVIDENCE_KEY", key)
	if err := Run(context.Background(), args, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "1 retained events") {
		t.Fatal("verified count missing")
	}
	for _, secret := range []string{key, event.PeerIP, event.Excerpt, event.UserAgent, event.EventID} {
		if strings.Contains(stdout.String()+stderr.String(), secret) {
			t.Fatal("CLI disclosed evidence or key")
		}
	}
	stdout.Reset()
	stderr.Reset()
	t.Setenv("TRAP_AIDECOY_EVIDENCE_KEY", "")
	if err := Run(context.Background(), args, &stdout, &stderr); !errors.Is(err, decoyjournal.ErrConfiguration) || stdout.Len() != 0 {
		t.Fatalf("missing key accepted or printed success: %v", err)
	}
	other, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRAP_AIDECOY_EVIDENCE_KEY", other)
	if err := Run(context.Background(), args, &stdout, &stderr); !errors.Is(err, decoyjournal.ErrKeyMismatch) || stdout.Len() != 0 {
		t.Fatalf("wrong key accepted or printed success: %v", err)
	}
	t.Setenv("TRAP_AIDECOY_EVIDENCE_KEY", key)
	db, err := sql.Open("sqlite", filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("UPDATE journal_events SET credential_id='other-credential'"); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), args, &stdout, &stderr); !errors.Is(err, decoyjournal.ErrIntegrity) || stdout.Len() != 0 {
		t.Fatalf("tampered index accepted or printed success: %v", err)
	}
}

func TestAIMigrateCLIUsesProcessKeyAndRetainsSource(t *testing.T) {
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	sourcePath := filepath.Join(root, "full.db")
	destination := filepath.Join(root, "expanded.db")
	journal, err := decoyjournal.Open(sourcePath, key, 1)
	if err != nil {
		t.Fatal(err)
	}
	event := aidecoy.Event{
		EventID: uuid.NewString(), ScenarioID: "migrate-test", ScenarioRevision: 1,
		PlacementID: "config", CredentialID: "cred-migrate", Operation: "inference_requested", Outcome: "accepted",
		RequestModel: "migrate-model", MessageCount: 1, PeerIP: "198.51.100.10",
		RawRequestSHA256: strings.Repeat("b", 64), OccurredAt: time.Now().UTC(),
	}
	if err := journal.Record(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRAP_AIDECOY_EVIDENCE_KEY", key)
	var stdout, stderr bytes.Buffer
	if err := Run(context.Background(), []string{"ai-migrate", "--database", sourcePath, "--output", destination, "--max-events", "10"}, &stdout, &stderr); err != nil {
		t.Fatalf("ai-migrate: %v: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "source journal was retained") {
		t.Fatalf("migration did not state cutover boundary: %s", stdout.String())
	}
	for _, secret := range []string{key, event.PeerIP, event.EventID} {
		if strings.Contains(stdout.String()+stderr.String(), secret) {
			t.Fatal("migration CLI disclosed a key or event detail")
		}
	}
	newJournal, err := decoyjournal.Open(destination, key, 10)
	if err != nil {
		t.Fatalf("expanded journal did not open: %v", err)
	}
	defer newJournal.Close()
	if got, err := newJournal.Get(context.Background(), event.EventID); err != nil || got != event {
		t.Fatalf("migrated event mismatch: %+v err=%v", got, err)
	}
	original, err := decoyjournal.ReadOnly(sourcePath, key)
	if err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	if count, err := original.Verify(context.Background()); err != nil || count != 1 {
		t.Fatalf("source changed: count=%d err=%v", count, err)
	}
}
