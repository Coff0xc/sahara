package archive

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/fernet"
)

func archiveRecords() []Record {
	when := time.Date(2026, 12, 22, 4, 0, 0, 0, time.UTC)
	return []Record{
		{ID: "event-001", CreatedAt: when, Payload: []byte(strings.Repeat("alpha", 120))},
		{ID: "event-002", CreatedAt: when.Add(time.Second), Payload: []byte(strings.Repeat("bravo", 120))},
		{ID: "event-003", CreatedAt: when.Add(2 * time.Second), Payload: []byte(strings.Repeat("charlie", 90))},
	}
}

func TestCreateVerifySegmentsAndExternalCheckpoint(t *testing.T) {
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "archive")
	checkpoint := filepath.Join(t.TempDir(), "checkpoint.json")
	manifest, err := Create(dir, key, archiveRecords(), Options{SegmentBytes: 1024, CheckpointPath: checkpoint})
	if err != nil {
		t.Fatal(err)
	}
	if manifest.SegmentCount != 3 || manifest.RecordCount != 3 {
		t.Fatalf("manifest counts: %+v", manifest)
	}
	if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(checkpoint); err != nil {
		t.Fatal(err)
	}
	for _, segment := range manifest.Segments {
		sealed, err := os.ReadFile(filepath.Join(dir, segment.File))
		if err != nil {
			t.Fatal(err)
		}
		if string(sealed) == string(archiveRecords()[0].Payload) || len(sealed) == 0 {
			t.Fatal("segment is empty or plaintext")
		}
	}
	verified, records, err := Verify(dir, key, checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	if verified.ArchiveID != manifest.ArchiveID || len(records) != 3 || string(records[2].Payload) != strings.Repeat("charlie", 90) {
		t.Fatalf("verified archive mismatch: %+v %#v", verified, records)
	}
}

func TestCreateFromAndVerifyEachStreamRecordsAndPropagateErrors(t *testing.T) {
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	records := archiveRecords()
	index, visited := 0, 0
	destination := filepath.Join(root, "archive")
	checkpoint := filepath.Join(root, "checkpoint.json")
	manifest, err := CreateFrom(destination, key, func() (Record, bool, error) {
		if index == len(records) {
			return Record{}, false, nil
		}
		record := records[index]
		index++
		return record, true, nil
	}, Options{SegmentBytes: 1024, CheckpointPath: checkpoint})
	if err != nil || manifest.RecordCount != len(records) || index != len(records) {
		t.Fatalf("streamed create: manifest=%+v read=%d err=%v", manifest, index, err)
	}
	_, err = VerifyEach(destination, key, checkpoint, func(Record) error {
		visited++
		if visited == 2 {
			return errors.New("stop visitor")
		}
		return nil
	})
	if err == nil || visited != 2 {
		t.Fatalf("visitor failure was ignored: visited=%d err=%v", visited, err)
	}
}

func TestCreateFromFailureRemovesPartialArchive(t *testing.T) {
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	destination := filepath.Join(root, "archive")
	checkpoint := filepath.Join(root, "checkpoint.json")
	index := 0
	_, err = CreateFrom(destination, key, func() (Record, bool, error) {
		index++
		if index <= 2 {
			return archiveRecords()[index-1], true, nil
		}
		return Record{}, false, errors.New("source snapshot failed")
	}, Options{SegmentBytes: 1024, CheckpointPath: checkpoint})
	if err == nil {
		t.Fatal("source iterator failure was ignored")
	}
	if _, statErr := os.Stat(destination); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("partial archive remains: %v", statErr)
	}
	if _, statErr := os.Stat(checkpoint); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("partial checkpoint remains: %v", statErr)
	}
}

func TestVerifyRejectsTamperedSegment(t *testing.T) {
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "archive")
	checkpoint := filepath.Join(t.TempDir(), "checkpoint.json")
	manifest, err := Create(dir, key, archiveRecords(), Options{SegmentBytes: 1024, CheckpointPath: checkpoint})
	if err != nil {
		t.Fatal(err)
	}
	segmentPath := filepath.Join(dir, manifest.Segments[0].File)
	sealed, err := os.ReadFile(segmentPath)
	if err != nil {
		t.Fatal(err)
	}
	sealed[len(sealed)-1] ^= 1
	if err := os.WriteFile(segmentPath, sealed, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Verify(dir, key, checkpoint); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("tampered segment accepted: %v", err)
	}
}

func TestVerifyRejectsTamperedCheckpoint(t *testing.T) {
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	dir := filepath.Join(root, "archive")
	checkpoint := filepath.Join(root, "checkpoint.json")
	if _, err := Create(dir, key, archiveRecords(), Options{SegmentBytes: 1024, CheckpointPath: checkpoint}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	var value Checkpoint
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	value.RecordCount++
	data, err = json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(checkpoint, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Verify(dir, key, checkpoint); !errors.Is(err, ErrCheckpoint) {
		t.Fatalf("tampered checkpoint accepted: %v", err)
	}
}

func TestCreateRefusesExistingDestinationAndCheckpointInsideArchive(t *testing.T) {
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "archive")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(dir, key, archiveRecords(), Options{}); !errors.Is(err, ErrConfiguration) {
		t.Fatalf("existing destination accepted: %v", err)
	}
	dir = filepath.Join(t.TempDir(), "archive")
	if _, err := Create(dir, key, archiveRecords(), Options{CheckpointPath: filepath.Join(dir, "checkpoint.json")}); !errors.Is(err, ErrConfiguration) {
		t.Fatalf("checkpoint inside archive accepted: %v", err)
	}
}

func TestCreatePreservesPreexistingCheckpoint(t *testing.T) {
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	destination := filepath.Join(root, "archive")
	checkpoint := filepath.Join(root, "checkpoint.json")
	want := []byte("external checkpoint must not be removed or replaced")
	if err := os.WriteFile(checkpoint, want, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(destination, key, archiveRecords(), Options{CheckpointPath: checkpoint}); !errors.Is(err, ErrConfiguration) {
		t.Fatalf("preexisting checkpoint was accepted: %v", err)
	}
	got, err := os.ReadFile(checkpoint)
	if err != nil || string(got) != string(want) {
		t.Fatalf("preexisting checkpoint was modified or removed: %q err=%v", got, err)
	}
	if _, err := os.Stat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed archive directory remains: %v", err)
	}
}
