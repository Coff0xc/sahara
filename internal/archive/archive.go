// Package archive writes and verifies encrypted, segmented evidence archives.
// The manifest is non-secret metadata; record payloads are encrypted in
// bounded segment files. An external checkpoint binds the archive directory
// to the manifest hash so it can be retained separately from the archive.
package archive

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/google/uuid"
)

const (
	FormatVersion      = 1
	DefaultSegmentSize = 1 << 20
	MaxSegmentSize     = 16 << 20
	MaxRecordSize      = 8 << 20
	MaxRecords         = 1_000_000
)

var (
	ErrConfiguration = errors.New("invalid archive configuration")
	ErrIntegrity     = errors.New("archive integrity check failed")
	ErrCheckpoint    = errors.New("archive checkpoint mismatch")
	ErrNoRecords     = errors.New("archive has no records")
)

// Record is the opaque source row preserved in an archive. Payload bytes are
// encrypted in segment files and never written to the manifest.
type Record struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Payload   []byte    `json:"payload"`
}

type Segment struct {
	Sequence         int    `json:"sequence"`
	File             string `json:"file"`
	Records          int    `json:"records"`
	PlaintextBytes   int    `json:"plaintext_bytes"`
	PlaintextSHA256  string `json:"plaintext_sha256"`
	CiphertextSHA256 string `json:"ciphertext_sha256"`
}

type Manifest struct {
	Version         int       `json:"version"`
	ArchiveID       string    `json:"archive_id"`
	CreatedAt       string    `json:"created_at"`
	RecordCount     int       `json:"record_count"`
	SegmentCount    int       `json:"segment_count"`
	PlaintextSHA256 string    `json:"plaintext_sha256"`
	Segments        []Segment `json:"segments"`
}

type Checkpoint struct {
	Version        int    `json:"version"`
	ArchiveID      string `json:"archive_id"`
	ManifestSHA256 string `json:"manifest_sha256"`
	RecordCount    int    `json:"record_count"`
	SegmentCount   int    `json:"segment_count"`
	CreatedAt      string `json:"created_at"`
	MAC            string `json:"mac"`
}

type Options struct {
	SegmentBytes   int
	CheckpointPath string
	Now            func() time.Time
}

func (value Options) normalized() (Options, error) {
	if value.SegmentBytes == 0 {
		value.SegmentBytes = DefaultSegmentSize
	}
	if value.SegmentBytes < 1024 || value.SegmentBytes > MaxSegmentSize {
		return Options{}, ErrConfiguration
	}
	if value.Now == nil {
		value.Now = time.Now
	}
	return value, nil
}

func digest(value []byte) string {
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

// ManifestDigest returns the SHA-256 hex digest of exact manifest bytes.
func ManifestDigest(manifestBytes []byte) string { return digest(manifestBytes) }

func validDigest(value string) bool {
	if len(value) != sha256.Size*2 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func recordLine(record Record) ([]byte, error) {
	if strings.TrimSpace(record.ID) == "" || strings.ContainsAny(record.ID, "\r\n") || len(record.ID) > 256 || len(record.Payload) > MaxRecordSize || record.CreatedAt.IsZero() {
		return nil, ErrConfiguration
	}
	value := struct {
		ID        string `json:"id"`
		CreatedAt string `json:"created_at"`
		Payload   []byte `json:"payload"`
	}{record.ID, record.CreatedAt.UTC().Format(time.RFC3339Nano), record.Payload}
	encoded, err := canonical.Marshal(value)
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}

func checkpointPath(destination, supplied string) (string, error) {
	absDestination, err := filepath.Abs(destination)
	if err != nil {
		return "", ErrConfiguration
	}
	if supplied == "" {
		supplied = absDestination + ".checkpoint.json"
	}
	abs, err := filepath.Abs(supplied)
	if err != nil {
		return "", ErrConfiguration
	}
	rel, err := filepath.Rel(absDestination, abs)
	if err != nil || rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))) {
		return "", ErrConfiguration
	}
	return abs, nil
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".archive-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

func writeAtomicExclusive(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".archive-checkpoint-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Link(tmpName, path); err != nil {
		return err
	}
	if err := os.Remove(tmpName); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

func syncDirectory(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	err = directory.Sync()
	closeErr := directory.Close()
	return errors.Join(err, closeErr)
}

func checkpointMAC(key string, checkpoint Checkpoint) (string, error) {
	checkpoint.MAC = ""
	body, err := canonical.Marshal(checkpoint)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte("sahara-outbox-archive-checkpoint-v1\x00"))
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func writeCheckpoint(path, key string, checkpoint Checkpoint) error {
	mac, err := checkpointMAC(key, checkpoint)
	if err != nil {
		return err
	}
	checkpoint.MAC = mac
	data, err := canonical.Marshal(checkpoint)
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		return ErrConfiguration
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeAtomicExclusive(path, data, 0o600)
}

// Create snapshots records into a new directory and writes the checkpoint to
// a separate sibling path. Source records are never modified or deleted.
func Create(destination, key string, records []Record, options Options) (Manifest, error) {
	if len(records) == 0 {
		return Manifest{}, ErrNoRecords
	}
	if len(records) > MaxRecords {
		return Manifest{}, ErrConfiguration
	}
	index := 0
	return CreateFrom(destination, key, func() (Record, bool, error) {
		if index == len(records) {
			return Record{}, false, nil
		}
		record := records[index]
		index++
		return record, true, nil
	}, options)
}

// CreateFrom streams records into bounded encrypted segments. The iterator
// must return a stable ordered snapshot and may be called until it reports
// done. At most one segment and one look-ahead record are retained in memory.
func CreateFrom(destination, key string, next func() (Record, bool, error), options Options) (Manifest, error) {
	var zero Manifest
	if strings.TrimSpace(destination) == "" || next == nil {
		return zero, ErrConfiguration
	}
	options, err := options.normalized()
	if err != nil {
		return zero, err
	}
	cryptoKey, err := fernet.ParseKey(key)
	if err != nil {
		return zero, ErrConfiguration
	}
	absDestination, err := filepath.Abs(destination)
	if err != nil {
		return zero, ErrConfiguration
	}
	checkpoint, err := checkpointPath(absDestination, options.CheckpointPath)
	if err != nil {
		return zero, err
	}
	if _, err := os.Stat(absDestination); err == nil {
		return zero, ErrConfiguration
	} else if !errors.Is(err, os.ErrNotExist) {
		return zero, err
	}
	if err := os.Mkdir(absDestination, 0o700); err != nil {
		return zero, err
	}
	checkpointWritten := false
	checkpointCreated := false
	defer func() {
		if !checkpointWritten {
			if checkpointCreated {
				_ = os.Remove(checkpoint)
			}
			_ = os.RemoveAll(absDestination)
		}
	}()
	now := options.Now().UTC()
	manifest := Manifest{Version: FormatVersion, ArchiveID: uuid.NewString(), CreatedAt: now.Format(time.RFC3339Nano)}
	allPlain := sha256.New()
	segmentSeq := 0
	var pending *Record
	exhausted := false
	for !exhausted || pending != nil {
		segmentSeq++
		var plain bytes.Buffer
		count := 0
		for !exhausted || pending != nil {
			var record Record
			if pending != nil {
				record, pending = *pending, nil
			} else {
				var ok bool
				var nextErr error
				record, ok, nextErr = next()
				if nextErr != nil {
					return zero, nextErr
				}
				if !ok {
					exhausted = true
					break
				}
			}
			line, lineErr := recordLine(record)
			if lineErr != nil {
				return zero, lineErr
			}
			if plain.Len() > 0 && plain.Len()+len(line) > options.SegmentBytes {
				pending = &record
				break
			}
			if len(line) > options.SegmentBytes {
				return zero, ErrConfiguration
			}
			plain.Write(line)
			count++
			manifest.RecordCount++
			if manifest.RecordCount > MaxRecords {
				return zero, ErrConfiguration
			}
		}
		if count == 0 {
			break
		}
		plainBytes := plain.Bytes()
		sealed, sealErr := cryptoKey.Encrypt(plainBytes)
		if sealErr != nil {
			return zero, sealErr
		}
		name := fmt.Sprintf("segment-%06d.seg", segmentSeq)
		if err := writeAtomic(filepath.Join(absDestination, name), []byte(sealed), 0o600); err != nil {
			return zero, err
		}
		manifest.Segments = append(manifest.Segments, Segment{Sequence: segmentSeq, File: name, Records: count, PlaintextBytes: len(plainBytes), PlaintextSHA256: digest(plainBytes), CiphertextSHA256: digest([]byte(sealed))})
		_, _ = allPlain.Write(plainBytes)
	}
	if manifest.RecordCount == 0 {
		return zero, ErrNoRecords
	}
	manifest.SegmentCount = len(manifest.Segments)
	manifest.PlaintextSHA256 = hex.EncodeToString(allPlain.Sum(nil))
	manifestBytes, err := canonical.Marshal(manifest)
	if err != nil {
		return zero, err
	}
	if err := writeAtomic(filepath.Join(absDestination, "manifest.json"), manifestBytes, 0o600); err != nil {
		return zero, err
	}
	checkpointValue := Checkpoint{Version: FormatVersion, ArchiveID: manifest.ArchiveID, ManifestSHA256: digest(manifestBytes), RecordCount: manifest.RecordCount, SegmentCount: manifest.SegmentCount, CreatedAt: manifest.CreatedAt}
	if err := writeCheckpoint(checkpoint, key, checkpointValue); err != nil {
		return zero, err
	}
	checkpointCreated = true
	if _, err := VerifyEach(absDestination, key, checkpoint, func(Record) error { return nil }); err != nil {
		return zero, err
	}
	checkpointWritten = true
	return manifest, nil
}

func decodeStrict(data []byte, destination any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return ErrIntegrity
	}
	return nil
}

func readRegular(path string, max int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > max {
		return nil, ErrIntegrity
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, ErrIntegrity
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, max+1))
	if err != nil || int64(len(data)) > max {
		return nil, ErrIntegrity
	}
	return data, nil
}

func validateManifest(manifest Manifest) error {
	if manifest.Version != FormatVersion || manifest.ArchiveID == "" || manifest.RecordCount < 1 || manifest.RecordCount > MaxRecords || manifest.SegmentCount < 1 || manifest.SegmentCount != len(manifest.Segments) || !validDigest(manifest.PlaintextSHA256) {
		return ErrIntegrity
	}
	total := 0
	for index, segment := range manifest.Segments {
		if segment.Sequence != index+1 || segment.File != fmt.Sprintf("segment-%06d.seg", index+1) || segment.Records < 1 || segment.Records > MaxRecords || segment.PlaintextBytes < 1 || segment.PlaintextBytes > MaxSegmentSize || !validDigest(segment.PlaintextSHA256) || !validDigest(segment.CiphertextSHA256) {
			return ErrIntegrity
		}
		if total > MaxRecords-segment.Records {
			return ErrIntegrity
		}
		total += segment.Records
	}
	if total != manifest.RecordCount {
		return ErrIntegrity
	}
	return nil
}

// Verify authenticates the external checkpoint, decrypts every segment and
// reconstructs all records. It performs no writes.
func Verify(destination, key, suppliedCheckpoint string) (Manifest, []Record, error) {
	records := make([]Record, 0)
	manifest, err := VerifyEach(destination, key, suppliedCheckpoint, func(record Record) error {
		records = append(records, record)
		return nil
	})
	if err != nil {
		return Manifest{}, nil, err
	}
	return manifest, records, nil
}

// VerifyEach authenticates the complete archive and visits records one at a
// time. Callers that mutate a database should do so inside a transaction and
// commit only after this function returns successfully.
func VerifyEach(destination, key, suppliedCheckpoint string, visit func(Record) error) (Manifest, error) {
	var zero Manifest
	if visit == nil {
		return zero, ErrConfiguration
	}
	cryptoKey, err := fernet.ParseKey(key)
	if err != nil {
		return zero, ErrConfiguration
	}
	absDestination, err := filepath.Abs(destination)
	if err != nil {
		return zero, ErrConfiguration
	}
	checkpointValue, err := checkpointPath(absDestination, suppliedCheckpoint)
	if err != nil {
		return zero, err
	}
	manifestBytes, err := readRegular(filepath.Join(absDestination, "manifest.json"), 1<<20)
	if err != nil {
		return zero, err
	}
	var manifest Manifest
	if err := decodeStrict(manifestBytes, &manifest); err != nil || validateManifest(manifest) != nil {
		return zero, ErrIntegrity
	}
	checkpointBytes, err := readRegular(checkpointValue, 1<<20)
	if err != nil {
		return zero, ErrCheckpoint
	}
	var checkpoint Checkpoint
	if err := decodeStrict(checkpointBytes, &checkpoint); err != nil || checkpoint.Version != FormatVersion || checkpoint.ArchiveID != manifest.ArchiveID || checkpoint.ManifestSHA256 != digest(manifestBytes) || checkpoint.RecordCount != manifest.RecordCount || checkpoint.SegmentCount != manifest.SegmentCount || !validDigest(checkpoint.MAC) {
		return zero, ErrCheckpoint
	}
	expectedMAC, macErr := checkpointMAC(key, checkpoint)
	if macErr != nil || !hmac.Equal([]byte(expectedMAC), []byte(checkpoint.MAC)) {
		return zero, ErrCheckpoint
	}
	seen := make(map[string]struct{}, manifest.RecordCount)
	allPlain := sha256.New()
	for _, segment := range manifest.Segments {
		sealed, err := readRegular(filepath.Join(absDestination, segment.File), int64(MaxSegmentSize*2))
		if err != nil || digest(sealed) != segment.CiphertextSHA256 {
			return zero, ErrIntegrity
		}
		plain, err := cryptoKey.Decrypt(string(sealed))
		if err != nil || len(plain) != segment.PlaintextBytes || digest(plain) != segment.PlaintextSHA256 {
			return zero, ErrIntegrity
		}
		_, _ = allPlain.Write(plain)
		lines := bytes.Split(plain, []byte{'\n'})
		if len(lines) < 2 || len(lines[len(lines)-1]) != 0 || len(lines)-1 != segment.Records {
			return zero, ErrIntegrity
		}
		for _, line := range lines[:len(lines)-1] {
			var encoded struct {
				ID        string `json:"id"`
				CreatedAt string `json:"created_at"`
				Payload   []byte `json:"payload"`
			}
			if err := decodeStrict(line, &encoded); err != nil || encoded.ID == "" || strings.ContainsAny(encoded.ID, "\r\n") || len(encoded.Payload) > MaxRecordSize {
				return zero, ErrIntegrity
			}
			created, err := time.Parse(time.RFC3339Nano, encoded.CreatedAt)
			if err != nil {
				return zero, ErrIntegrity
			}
			record := Record{ID: encoded.ID, CreatedAt: created, Payload: encoded.Payload}
			canonicalLine, err := recordLine(record)
			if err != nil || !bytes.Equal(canonicalLine, append(append([]byte(nil), line...), '\n')) {
				return zero, ErrIntegrity
			}
			if _, exists := seen[record.ID]; exists {
				return zero, ErrIntegrity
			}
			seen[record.ID] = struct{}{}
			if err := visit(record); err != nil {
				return zero, err
			}
		}
	}
	if len(seen) != manifest.RecordCount || hex.EncodeToString(allPlain.Sum(nil)) != manifest.PlaintextSHA256 {
		return zero, ErrIntegrity
	}
	return manifest, nil
}
