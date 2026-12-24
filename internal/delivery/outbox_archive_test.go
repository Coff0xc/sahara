package delivery

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/archive"
	"github.com/Coff0xc/sahara/internal/fernet"
)

func TestOutboxArchiveAndVerifiedPrune(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	outbox, err := OpenOutbox(ctx, filepath.Join(root, "outbox.db"), 100)
	if err != nil {
		t.Fatal(err)
	}
	defer outbox.Close()
	first, second := testObservation(1), testObservation(2)
	if err := outbox.Put(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := outbox.Put(ctx, second); err != nil {
		t.Fatal(err)
	}
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(root, "archive")
	checkpoint := filepath.Join(root, "archive.checkpoint.json")
	manifest, err := outbox.Archive(ctx, destination, checkpoint, key, archive.DefaultSegmentSize)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.RecordCount != 2 {
		t.Fatalf("archive count=%d", manifest.RecordCount)
	}
	if pending, err := outbox.Pending(ctx); err != nil || pending != 2 {
		t.Fatalf("archive removed source rows: pending=%d err=%v", pending, err)
	}
	removed, err := outbox.PruneArchive(ctx, destination, checkpoint, key)
	if err != nil || removed != 2 {
		t.Fatalf("verified prune removed=%d err=%v", removed, err)
	}
	if pending, err := outbox.Pending(ctx); err != nil || pending != 0 {
		t.Fatalf("source rows remain: pending=%d err=%v", pending, err)
	}
	restored, err := OpenOutbox(ctx, filepath.Join(root, "restored.db"), 100)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	inserted, err := restored.RestoreArchive(ctx, destination, checkpoint, key)
	if err != nil || inserted != 2 {
		t.Fatalf("archive restore inserted=%d err=%v", inserted, err)
	}
	inserted, err = restored.RestoreArchive(ctx, destination, checkpoint, key)
	if err != nil || inserted != 0 {
		t.Fatalf("idempotent archive restore inserted=%d err=%v", inserted, err)
	}
	if pending, err := restored.Pending(ctx); err != nil || pending != 2 {
		t.Fatalf("restored rows missing: pending=%d err=%v", pending, err)
	}
}

func TestOutboxArchivePrunePreservesChangedSource(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	outbox, err := OpenOutbox(ctx, filepath.Join(root, "outbox.db"), 100)
	if err != nil {
		t.Fatal(err)
	}
	defer outbox.Close()
	observation := testObservation(3)
	if err := outbox.Put(ctx, observation); err != nil {
		t.Fatal(err)
	}
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(root, "archive")
	checkpoint := filepath.Join(root, "archive.checkpoint.json")
	if _, err := outbox.Archive(ctx, destination, checkpoint, key, archive.DefaultSegmentSize); err != nil {
		t.Fatal(err)
	}
	if _, err := outbox.DB.ExecContext(ctx, "UPDATE outbox SET payload=? WHERE id=?", "changed", observation.EventID.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := outbox.PruneArchive(ctx, destination, checkpoint, key); !errors.Is(err, ErrArchiveSourceChanged) {
		t.Fatalf("changed source was pruned: %v", err)
	}
	if pending, err := outbox.Pending(ctx); err != nil || pending != 1 {
		t.Fatalf("changed source disappeared: pending=%d err=%v", pending, err)
	}
}

func TestOutboxArchivePrunePreservesChangedCreationTime(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	outbox, err := OpenOutbox(ctx, filepath.Join(root, "outbox.db"), 100)
	if err != nil {
		t.Fatal(err)
	}
	defer outbox.Close()
	observation := testObservation(4)
	if err := outbox.Put(ctx, observation); err != nil {
		t.Fatal(err)
	}
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(root, "archive")
	checkpoint := filepath.Join(root, "archive.checkpoint.json")
	if _, err := outbox.Archive(ctx, destination, checkpoint, key, archive.DefaultSegmentSize); err != nil {
		t.Fatal(err)
	}
	if _, err := outbox.DB.ExecContext(ctx, "UPDATE outbox SET created=created+1 WHERE id=?", observation.EventID.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := outbox.PruneArchive(ctx, destination, checkpoint, key); !errors.Is(err, ErrArchiveSourceChanged) {
		t.Fatalf("changed creation time was pruned: %v", err)
	}
	if pending, err := outbox.Pending(ctx); err != nil || pending != 1 {
		t.Fatalf("changed source disappeared: pending=%d err=%v", pending, err)
	}
}

func TestOutboxArchiveReturnsQueryErrorWithoutPanic(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	outbox, err := OpenOutbox(ctx, filepath.Join(root, "outbox.db"), 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := outbox.DB.ExecContext(ctx, "DROP TABLE outbox"); err != nil {
		t.Fatal(err)
	}
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := outbox.Archive(ctx, filepath.Join(root, "archive"), filepath.Join(root, "checkpoint.json"), key, 4096); err == nil {
		t.Fatal("archive query failure was ignored")
	}
	if err := outbox.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestStreamingPruneAndRestoreRollbackOnLateArchiveCorruption(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	source, err := OpenOutbox(ctx, filepath.Join(root, "source.db"), 100)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	for index := 0; index < 3; index++ {
		if err := source.Put(ctx, testObservation(index)); err != nil {
			t.Fatal(err)
		}
	}
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(root, "archive")
	checkpoint := filepath.Join(root, "archive.checkpoint.json")
	manifest, err := source.Archive(ctx, destination, checkpoint, key, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.SegmentCount < 2 {
		t.Fatalf("test requires a late segment, got %d", manifest.SegmentCount)
	}
	segmentPath := filepath.Join(destination, manifest.Segments[len(manifest.Segments)-1].File)
	sealed, err := os.ReadFile(segmentPath)
	if err != nil {
		t.Fatal(err)
	}
	sealed[len(sealed)-1] ^= 1
	if err := os.WriteFile(segmentPath, sealed, 0o600); err != nil {
		t.Fatal(err)
	}

	restored, err := OpenOutbox(ctx, filepath.Join(root, "restored.db"), 100)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if _, err := restored.RestoreArchive(ctx, destination, checkpoint, key); !errors.Is(err, archive.ErrIntegrity) {
		t.Fatalf("late segment corruption was accepted: %v", err)
	}
	if pending, err := restored.Pending(ctx); err != nil || pending != 0 {
		t.Fatalf("partial streamed restore escaped rollback: pending=%d err=%v", pending, err)
	}
	if _, err := source.PruneArchive(ctx, destination, checkpoint, key); !errors.Is(err, archive.ErrIntegrity) {
		t.Fatalf("late segment corruption was pruned: %v", err)
	}
	if pending, err := source.Pending(ctx); err != nil || pending != 3 {
		t.Fatalf("partial streamed prune escaped rollback: pending=%d err=%v", pending, err)
	}
}

func TestOutboxReadSnapshotDoesNotBlockWALAdmission(t *testing.T) {
	ctx := context.Background()
	outbox, err := OpenOutbox(ctx, filepath.Join(t.TempDir(), "outbox.db"), 100)
	if err != nil {
		t.Fatal(err)
	}
	defer outbox.Close()
	first := testObservation(1)
	if err := outbox.Put(ctx, first); err != nil {
		t.Fatal(err)
	}
	dsn, err := outboxReadDSN(outbox.Path)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	reader.SetMaxOpenConns(1)
	tx, err := reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT id FROM outbox ORDER BY created,id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.Next() {
		t.Fatalf("snapshot has no first row: %v", rows.Err())
	}
	second := testObservation(2)
	writeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := outbox.Put(writeCtx, second); err != nil {
		t.Fatalf("concurrent WAL admission blocked by read snapshot: %v", err)
	}
	if rows.Next() {
		t.Fatal("read snapshot included a later event")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
