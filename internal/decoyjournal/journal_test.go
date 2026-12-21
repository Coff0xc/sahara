package decoyjournal

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/aidecoy"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/google/uuid"
)

func sample() aidecoy.Event {
	return aidecoy.Event{EventID: uuid.NewString(), ScenarioID: "atlas", ScenarioRevision: 2,
		PlacementID: "ops-config", CredentialID: "cred-12ab", Operation: "inference_requested", Outcome: "accepted",
		RequestModel: "atlas-small", MessageCount: 1, ToolCount: 1, ToolCallCount: 2,
		Excerpt: "private-evidence-sk-UNIQUE-NEVER-PLAINTEXT", PeerIP: "198.51.100.147", UserAgent: "private-agent-identifier",
		RawRequestSHA256: strings.Repeat("a", 64), OccurredAt: time.Now().UTC()}
}

func fixture(t *testing.T, capacity int) (*Journal, string, string) {
	t.Helper()
	t.Parallel()
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "observations.db")
	j, err := Open(path, key, capacity)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Close() })
	return j, path, key
}

func TestEncryptedPersistenceAndDurabilitySettings(t *testing.T) {
	j, path, key := fixture(t, 10)
	ctx := context.Background()
	event := sample()
	if err := j.Record(ctx, event); err != nil {
		t.Fatal(err)
	}
	var journalMode string
	var syncMode int
	if err := j.db.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatal(err)
	}
	if err := j.db.QueryRow("PRAGMA synchronous").Scan(&syncMode); err != nil {
		t.Fatal(err)
	}
	if journalMode != "wal" || syncMode != 2 {
		t.Fatalf("durability: %s/%d", journalMode, syncMode)
	}
	for _, suffix := range []string{"", "-wal"} {
		data, err := os.ReadFile(path + suffix)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{key, event.Excerpt, event.PeerIP, event.UserAgent, event.RawRequestSHA256} {
			if bytes.Contains(data, []byte(secret)) {
				t.Fatalf("sensitive field found in %s", suffix)
			}
		}
	}
	got, err := j.Get(ctx, event.EventID)
	if err != nil || got != event {
		t.Fatalf("roundtrip mismatch: %v", err)
	}
	if _, err := j.Get(ctx, uuid.NewString()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing event: %v", err)
	}
}

func TestCapacityIdempotencyConflictAndCancellation(t *testing.T) {
	j, _, _ := fixture(t, 1)
	ctx := context.Background()
	one := sample()
	if err := j.Record(ctx, one); err != nil {
		t.Fatal(err)
	}
	if err := j.Record(ctx, one); err != nil {
		t.Fatalf("retry at capacity: %v", err)
	}
	conflict := one
	conflict.PeerIP = "203.0.113.4"
	if err := j.Record(ctx, conflict); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflict: %v", err)
	}
	if err := j.Record(ctx, sample()); !errors.Is(err, ErrFull) || !errors.Is(err, aidecoy.ErrRecorderCapacity) {
		t.Fatalf("capacity sentinel: %v", err)
	}
	stats, err := j.Stats(ctx)
	if err != nil || stats.Events != 1 || stats.Remaining != 0 {
		t.Fatalf("stats: %+v, %v", stats, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := j.Record(cancelled, one); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestReadOnlyMissingKeyMismatchAndPermissions(t *testing.T) {
	j, path, key := fixture(t, 20)
	missing := filepath.Join(t.TempDir(), "missing", "events.db")
	if _, err := ReadOnly(missing, key); err == nil {
		t.Fatal("created missing readonly db")
	}
	if _, err := os.Stat(filepath.Dir(missing)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created readonly parent")
	}
	other, _ := fernet.GenerateKey()
	if _, err := ReadOnly(path, other); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("wrong reader key: %v", err)
	}
	if _, err := Open(path, other, 20); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("wrong writer key: %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := os.Stat(path)
	ro, err := ReadOnly(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	after, _ := os.Stat(path)
	if before.Mode() != after.Mode() {
		t.Fatal("readonly open changed mode")
	}
	if err := ro.Record(context.Background(), sample()); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("readonly record: %v", err)
	}
	if _, err := ro.db.Exec("UPDATE journal_meta SET capacity=1"); err == nil {
		t.Fatal("readonly SQLite handle accepted a source database write")
	}
	if err := j.Record(context.Background(), sample()); err != nil {
		t.Fatal(err)
	}
	items, err := ro.List(context.Background(), 20)
	if err != nil || len(items) != 1 {
		t.Fatalf("reader missed live WAL: %v, %d", err, len(items))
	}
}

func TestMigrateCapacityPreservesEveryStoredByteBeyondListLimit(t *testing.T) {
	ctx := context.Background()
	const oldCapacity = 1001
	const newCapacity = 2000
	j, sourcePath, key := fixture(t, oldCapacity)
	events := make([]aidecoy.Event, oldCapacity)
	for i := range events {
		event := sample()
		event.EventID = uuid.NewString()
		event.MessageCount = i
		events[i] = event
		if err := j.Record(ctx, event); err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
	}
	if _, err := j.db.ExecContext(ctx, "UPDATE sqlite_sequence SET seq=2001 WHERE name='journal_events'"); err != nil {
		t.Fatal(err)
	}
	var beforeSeq int64
	var beforeReceived, beforeSealed string
	if err := j.db.QueryRowContext(ctx, "SELECT seq,received_at,sealed FROM journal_events WHERE event_id=?", events[1000].EventID).Scan(&beforeSeq, &beforeReceived, &beforeSealed); err != nil {
		t.Fatal(err)
	}
	beforeFiles := readSQLiteFiles(t, sourcePath)

	destination := filepath.Join(filepath.Dir(sourcePath), "expanded.db")
	if err := MigrateCapacity(ctx, sourcePath, destination, key, newCapacity); err != nil {
		t.Fatal(err)
	}
	got, err := ReadOnly(destination, key)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := got.Verify(ctx)
	if err != nil || verified != oldCapacity {
		t.Fatalf("migrated verification: count=%d err=%v", verified, err)
	}
	stats, err := got.Stats(ctx)
	if err != nil || stats.Events != oldCapacity || stats.Capacity != newCapacity || stats.Remaining != newCapacity-oldCapacity {
		t.Fatalf("migrated stats: %+v err=%v", stats, err)
	}
	var afterSeq int64
	var afterReceived, afterSealed string
	if err := got.db.QueryRowContext(ctx, "SELECT seq,received_at,sealed FROM journal_events WHERE event_id=?", events[1000].EventID).Scan(&afterSeq, &afterReceived, &afterSealed); err != nil {
		t.Fatal(err)
	}
	if beforeSeq != afterSeq || beforeReceived != afterReceived || beforeSealed != afterSealed {
		t.Fatal("migration rewrote the original sequence, receive time, or encrypted payload")
	}
	if err := got.Close(); err != nil {
		t.Fatal(err)
	}
	writer, err := Open(destination, key, newCapacity)
	if err != nil {
		t.Fatalf("new capacity could not reopen: %v", err)
	}
	if err := writer.Record(ctx, events[0]); err != nil {
		t.Fatalf("identical retry after migration: %v", err)
	}
	newEvent := sample()
	if err := writer.Record(ctx, newEvent); err != nil {
		t.Fatalf("new event after migration: %v", err)
	}
	var nextSeq int64
	if err := writer.db.QueryRowContext(ctx, "SELECT seq FROM journal_events WHERE event_id=?", newEvent.EventID).Scan(&nextSeq); err != nil || nextSeq != 2002 {
		t.Fatalf("migration did not preserve sequence high-water mark: seq=%d err=%v", nextSeq, err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	var retained int
	if err := j.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM journal_events").Scan(&retained); err != nil || retained != oldCapacity {
		t.Fatalf("source was changed: count=%d err=%v", retained, err)
	}
	if afterFiles := readSQLiteFiles(t, sourcePath); !equalSQLiteFiles(beforeFiles, afterFiles) {
		t.Fatal("source SQLite bytes changed during migration")
	}
}

func TestMigrateCapacityRefusesUnsafeInputsWithoutReplacingData(t *testing.T) {
	ctx := context.Background()
	j, sourcePath, key := fixture(t, 2)
	first := sample()
	if err := j.Record(ctx, first); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Dir(sourcePath)
	if err := MigrateCapacity(ctx, sourcePath, filepath.Join(parent, "not-full.db"), key, 3); !errors.Is(err, ErrMigrationSourceNotFull) {
		t.Fatalf("not-full source was accepted: %v", err)
	}
	if err := j.Record(ctx, sample()); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		key  string
		cap  int
	}{
		{name: "wrong key", key: strings.Repeat("x", 48), cap: 3},
		{name: "non-increasing capacity", key: key, cap: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			destination := filepath.Join(parent, test.name+".db")
			if err := MigrateCapacity(ctx, sourcePath, destination, test.key, test.cap); err == nil {
				t.Fatal("unsafe migration unexpectedly succeeded")
			}
			if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed migration left destination: %v", err)
			}
		})
	}
	existing := filepath.Join(parent, "existing.db")
	if err := os.WriteFile(existing, []byte("keep this destination"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := MigrateCapacity(ctx, sourcePath, existing, key, 3); err == nil {
		t.Fatal("existing destination was replaced")
	}
	retained, err := os.ReadFile(existing)
	if err != nil || string(retained) != "keep this destination" {
		t.Fatalf("existing destination changed: %q err=%v", retained, err)
	}
	if err := MigrateCapacity(ctx, sourcePath, sourcePath, key, 3); err == nil {
		t.Fatal("source was accepted as destination")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	cancelledTarget := filepath.Join(parent, "cancelled.db")
	if err := MigrateCapacity(cancelled, sourcePath, cancelledTarget, key, 3); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation was not returned: %v", err)
	}
	if _, err := os.Lstat(cancelledTarget); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled migration left target: %v", err)
	}
}

func TestMigrateCapacityRejectsCorruptSnapshotAndKeepsSource(t *testing.T) {
	ctx := context.Background()
	j, sourcePath, key := fixture(t, 1)
	event := sample()
	if err := j.Record(ctx, event); err != nil {
		t.Fatal(err)
	}
	if _, err := j.db.ExecContext(ctx, "UPDATE journal_events SET sealed='not-a-valid-token' WHERE event_id=?", event.EventID); err != nil {
		t.Fatal(err)
	}
	var original string
	if err := j.db.QueryRowContext(ctx, "SELECT sealed FROM journal_events WHERE event_id=?", event.EventID).Scan(&original); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(filepath.Dir(sourcePath), "corrupt-expanded.db")
	if err := MigrateCapacity(ctx, sourcePath, destination, key, 2); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("corrupt source migrated: %v", err)
	}
	var retained string
	if err := j.db.QueryRowContext(ctx, "SELECT sealed FROM journal_events WHERE event_id=?", event.EventID).Scan(&retained); err != nil || retained != original {
		t.Fatalf("source changed after failed migration: %q err=%v", retained, err)
	}
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed migration left target: %v", err)
	}
}

func readSQLiteFiles(t *testing.T, path string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		body, err := os.ReadFile(path + suffix)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		files[suffix] = body
	}
	return files
}

func equalSQLiteFiles(left, right map[string][]byte) bool {
	if len(left) != len(right) {
		return false
	}
	for suffix, body := range left {
		if !bytes.Equal(body, right[suffix]) {
			return false
		}
	}
	return true
}

func TestReadOnlyObservesConcurrentWALAndBackup(t *testing.T) {
	j, _, key := fixture(t, 100)
	ctx := context.Background()
	ro, err := ReadOnly(j.path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	var wg sync.WaitGroup
	errCh := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 25 {
			if err := j.Record(ctx, sample()); err != nil {
				errCh <- err
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 25 {
			if _, err := ro.List(ctx, 100); err != nil {
				errCh <- err
				return
			}
		}
	}()
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	items, err := ro.List(ctx, 100)
	if err != nil || len(items) != 25 {
		t.Fatalf("live read: %v / %d", err, len(items))
	}
	backup := filepath.Join(t.TempDir(), "snapshot.db")
	sourceBefore := make(map[string][]byte)
	for _, suffix := range []string{"", "-wal"} {
		sourceBefore[suffix], err = os.ReadFile(j.path + suffix)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := ro.Backup(ctx, backup); err != nil {
		t.Fatalf("readonly snapshot: %v", err)
	}
	for suffix, before := range sourceBefore {
		after, err := os.ReadFile(j.path + suffix)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("snapshot changed source %q: %v", suffix, err)
		}
	}
	if err := ro.Backup(ctx, backup); err == nil {
		t.Fatal("overwrote existing snapshot")
	}
	if err := j.Record(ctx, sample()); err != nil {
		t.Fatal(err)
	}
	copy, err := ReadOnly(backup, key)
	if err != nil {
		t.Fatal(err)
	}
	defer copy.Close()
	saved, err := copy.List(ctx, 100)
	if err != nil || len(saved) != 25 {
		t.Fatalf("snapshot lost WAL consistency: %v / %d", err, len(saved))
	}
	var integrity string
	if err = copy.db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("snapshot integrity: %v", err)
	}
}

func TestConcurrentWritersNeverExceedCapacity(t *testing.T) {
	j, path, key := fixture(t, 1)
	other, err := Open(path, key, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	start := make(chan struct{})
	out := make(chan error, 2)
	for _, writer := range []*Journal{j, other} {
		go func(w *Journal) { <-start; out <- w.Record(context.Background(), sample()) }(writer)
	}
	close(start)
	first, second := <-out, <-out
	if !((first == nil && errors.Is(second, ErrFull)) || (second == nil && errors.Is(first, ErrFull))) {
		t.Fatalf("concurrent results: %v / %v", first, second)
	}
}

func TestTamperAndInvalidMetadataAreRejected(t *testing.T) {
	j, _, _ := fixture(t, 10)
	ctx := context.Background()
	event := sample()
	bad := event
	bad.ScenarioID = "private secret\n"
	if err := j.Record(ctx, bad); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("unsafe metadata: %v", err)
	}
	if err := j.Record(ctx, event); err != nil {
		t.Fatal(err)
	}
	if _, err := j.db.Exec("UPDATE journal_events SET scenario_id='other' WHERE event_id=?", event.EventID); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Get(ctx, event.EventID); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("index tamper: %v", err)
	}
	if _, err := j.List(ctx, 10); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("list tamper: %v", err)
	}
}

func TestIdempotentRetryRejectsCorruptedStoredEvidence(t *testing.T) {
	for _, update := range []string{
		"UPDATE journal_events SET sealed='corrupt'",
		"UPDATE journal_events SET placement_id='other-placement'",
	} {
		t.Run(update, func(t *testing.T) {
			j, _, _ := fixture(t, 1)
			event := sample()
			if err := j.Record(context.Background(), event); err != nil {
				t.Fatal(err)
			}
			if _, err := j.db.Exec(update); err != nil {
				t.Fatal(err)
			}
			if err := j.Record(context.Background(), event); !errors.Is(err, ErrIntegrity) {
				t.Fatalf("corrupt retained event acknowledged as durable: %v", err)
			}
		})
	}
}
