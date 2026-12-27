package decoyjournal

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

const (
	transferFormat     = "sahara-ai-journal-v1"
	transferFrameLimit = 32 << 10
	MaxCapacity        = 10_000_000
)

// Inventory intentionally contains no evidence, event IDs, record digests,
// identifiers from a scenario or credentials. The encrypted stream also carries
// the original key check, so a wrong evidence key fails even for an empty file.
type Inventory struct {
	Format   string `json:"format"`
	Version  int    `json:"schema"`
	Capacity int    `json:"capacity"`
	Events   int    `json:"events"`
	Sequence int64  `json:"sequence"`
}
type transferHeader struct {
	Inventory
	KeyCheck string `json:"key_check"`
}
type transferTrailer struct {
	Checkpoint string `json:"checkpoint"`
}

// The outer archive key grants access to the index. Bind the inventory,
// receipt times and ordered row digest to the separate journal evidence key
// as well, using the same Fernet implementation as the journal itself.
func checkpoint(h transferHeader, rows []byte) []byte {
	b, _ := json.Marshal(struct {
		Header transferHeader `json:"header"`
		Digest string         `json:"rows_sha256"`
	}{h, hex.EncodeToString(rows)})
	return b
}

type transferRow struct {
	Seq        int64  `json:"seq"`
	EventID    string `json:"event_id"`
	ScenarioID string `json:"scenario_id"`
	Revision   int    `json:"scenario_revision"`
	Placement  string `json:"placement_id"`
	Credential string `json:"credential_id"`
	Operation  string `json:"operation"`
	Occurred   string `json:"occurred_at"`
	Received   string `json:"received_at"`
	Digest     string `json:"content_sha256"`
	Sealed     string `json:"sealed"`
}

// Stopped holds an exclusive maintenance lease. Existing ai-backup and
// ai-verify callers continue to use ordinary read-only connections.
type Stopped struct {
	journal  *Journal
	original os.FileInfo
}

func OpenStopped(path, key string) (*Stopped, error) {
	abs, err := filepath.Abs(path)
	if err != nil || privatefile.CheckDirectory(filepath.Dir(abs)) != nil {
		return nil, ErrStorage
	}
	if _, err = privatefile.StatRegular(abs); err != nil {
		return nil, ErrStorage
	}
	lease, err := journalLease(abs, true)
	if err != nil {
		return nil, err
	}
	defer func() {
		if lease != nil {
			_ = lease.Close()
		}
	}()
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, e := os.Lstat(abs + suffix); errors.Is(e, os.ErrNotExist) {
			continue
		}
		f, e := storage.OpenPrivate(abs + suffix)
		if e != nil {
			return nil, ErrStorage
		}
		f.Close()
	}
	f, err := storage.OpenPrivate(abs)
	if err != nil {
		return nil, ErrStorage
	}
	info, err := f.Stat()
	f.Close()
	if err != nil {
		return nil, ErrStorage
	}
	j, err := ReadOnly(abs, key)
	if err != nil {
		return nil, err
	}
	j.lease, lease = lease, nil
	s := &Stopped{j, info}
	if !s.unchanged() {
		j.Close()
		return nil, ErrStorage
	}
	return s, nil
}

func (s *Stopped) Close() error { return s.journal.Close() }
func (s *Stopped) Capacity(ctx context.Context) (int, error) {
	stats, err := s.journal.Stats(ctx)
	return stats.Capacity, err
}
func (s *Stopped) unchanged() bool {
	info, err := privatefile.StatRegular(s.journal.path)
	return err == nil && os.SameFile(info, s.original)
}

func (h transferHeader) validate(j *Journal) error {
	// v1 has no row eviction. Gaps and a sequence ahead of the inventory
	// indicate loss, not an empty slot that may be reused.
	if h.Format != transferFormat || h.Version != 1 || h.Capacity < 1 || h.Capacity > MaxCapacity || h.Events < 0 || h.Events > h.Capacity || h.Sequence != int64(h.Events) || len(h.KeyCheck) > 1024 {
		return ErrIntegrity
	}
	plain, err := j.key.Decrypt(h.KeyCheck)
	if err != nil || string(plain) != marker {
		return ErrKeyMismatch
	}
	return nil
}

func (r transferRow) validate(j *Journal, position int) error {
	if r.Seq != int64(position) || len(r.Sealed) > 16384 {
		return ErrIntegrity
	}
	received, err := time.Parse(time.RFC3339Nano, r.Received)
	if err != nil || received.IsZero() || received.UTC().Format(time.RFC3339Nano) != r.Received {
		return ErrIntegrity
	}
	event, err := j.decodeEvidence(r.EventID, r.ScenarioID, r.Revision, r.Placement, r.Credential, r.Operation, r.Occurred, r.Digest, r.Sealed)
	if err != nil {
		return ErrIntegrity
	}
	_, plain, digest, err := normalize(event)
	defer clear(plain)
	if err != nil || digest != r.Digest {
		return ErrIntegrity
	}
	return nil
}

func checkCatalog(ctx context.Context, tx *sql.Tx) error {
	// A transfer is complete only for the known schema. Do not silently drop
	// future tables, columns, indexes or triggers from a logical backup.
	normalizeSQL := func(v string) string { return strings.Join(strings.Fields(v), " ") }
	allowed := map[string]bool{}
	for _, stmt := range strings.Split(schema, ";") {
		if s := normalizeSQL(stmt); s != "" {
			allowed[s] = true
		}
	}
	rows, err := tx.QueryContext(ctx, "SELECT sql FROM sqlite_schema WHERE substr(name,1,7)!='sqlite_'")
	if err != nil {
		return storageError(ctx)
	}
	defer rows.Close()
	for rows.Next() {
		var ddl string
		if rows.Scan(&ddl) != nil || !allowed[normalizeSQL(ddl)] {
			return ErrIntegrity
		}
		delete(allowed, normalizeSQL(ddl))
	}
	if rows.Err() != nil {
		return storageError(ctx)
	}
	if len(allowed) != 0 {
		return ErrIntegrity
	}
	return nil
}

func inventory(ctx context.Context, j *Journal, tx *sql.Tx) (transferHeader, error) {
	h := transferHeader{Inventory: Inventory{Format: transferFormat}}
	var check string
	if err := tx.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&check); err != nil {
		return h, storageError(ctx)
	}
	if check != "ok" {
		return h, ErrIntegrity
	}
	if err := checkCatalog(ctx, tx); err != nil {
		return h, err
	}
	var metaCount, sequenceCount int
	err := tx.QueryRowContext(ctx, `SELECT version,capacity,key_check,
 (SELECT count(*) FROM journal_meta),(SELECT count(*) FROM journal_events),
 (SELECT count(*) FROM sqlite_sequence),
 coalesce((SELECT seq FROM sqlite_sequence WHERE name='journal_events'),0)
 FROM journal_meta WHERE id=1`).Scan(&h.Version, &h.Capacity, &h.KeyCheck, &metaCount, &h.Events, &sequenceCount, &h.Sequence)
	if err != nil || metaCount != 1 || sequenceCount > 1 || h.Events == 0 && sequenceCount != 0 {
		return h, ErrIntegrity
	}
	return h, h.validate(j)
}

func writeTransferFrame(w io.Writer, frame any) error {
	b, err := json.Marshal(frame)
	if err != nil || len(b)+1 > transferFrameLimit {
		return ErrIntegrity
	}
	b = append(b, '\n')
	if n, err := w.Write(b); err != nil || n != len(b) {
		return ErrStorage
	}
	return nil
}

func readTransferFrame(r *bufio.Reader, dst any, w io.Writer) error {
	raw, err := r.ReadSlice('\n')
	if err != nil || json.Unmarshal(raw, dst) != nil {
		return ErrIntegrity
	}
	b, err := json.Marshal(dst)
	if err != nil || !bytes.Equal(raw[:len(raw)-1], b) {
		return ErrIntegrity
	}
	if w != nil {
		_, _ = w.Write(raw)
	}
	return nil
}

func (s *Stopped) begin(ctx context.Context) (*sql.Tx, transferHeader, error) {
	if !s.unchanged() {
		return nil, transferHeader{}, ErrStorage
	}
	tx, err := s.journal.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, transferHeader{}, storageError(ctx)
	}
	h, err := inventory(ctx, s.journal, tx)
	if err != nil {
		tx.Rollback()
		return nil, transferHeader{}, err
	}
	return tx, h, nil
}

func readStored(rows *sql.Rows) (transferRow, error) {
	r, err := scanJournalRow(rows)
	return transferRow{r.seq, r.eventID, r.scenarioID, r.revision, r.placementID, r.credentialID, r.operation, r.occurredAt, r.receivedAt, r.contentSHA256, r.sealed}, err
}

// Seal writes the original ordered index and ciphertext directly into age.
// No unencrypted copy of the index is created on the archive volume.
func (s *Stopped) Seal(ctx context.Context, out io.Writer, recipient *age.ScryptRecipient) (Inventory, error) {
	var empty Inventory
	if out == nil || recipient == nil {
		return empty, ErrConfiguration
	}
	tx, h, err := s.begin(ctx)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	writer, err := age.Encrypt(out, recipient)
	if err != nil {
		return empty, ErrStorage
	}
	if err = writeTransferFrame(writer, h); err != nil {
		return empty, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+journalRowColumns+" FROM journal_events ORDER BY seq")
	if err != nil {
		return empty, storageError(ctx)
	}
	defer rows.Close()
	hash := sha256.New()
	sink := io.MultiWriter(writer, hash)
	n := 0
	for rows.Next() {
		if err = ctx.Err(); err != nil {
			return empty, err
		}
		n++
		r, err := readStored(rows)
		if err != nil || r.validate(s.journal, n) != nil {
			return empty, ErrIntegrity
		}
		if err = writeTransferFrame(sink, r); err != nil {
			return empty, err
		}
	}
	if rows.Err() != nil {
		return empty, storageError(ctx)
	}
	if n != h.Events || !s.unchanged() {
		return empty, ErrIntegrity
	}
	seal, err := s.journal.key.Encrypt(checkpoint(h, hash.Sum(nil)))
	if err != nil {
		return empty, ErrStorage
	}
	if err = writeTransferFrame(writer, transferTrailer{seal}); err != nil {
		return empty, err
	}
	if writer.Close() != nil {
		return empty, ErrStorage
	}
	return h.Inventory, ctx.Err()
}

type transferReader struct {
	journal *Journal
	header  transferHeader
	reader  *bufio.Reader
}

func openTransfer(ctx context.Context, in io.Reader, key string, identity *age.ScryptIdentity) (*transferReader, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if identity == nil || in == nil {
		return nil, ErrConfiguration
	}
	parsed, err := fernet.ParseKey(key)
	if err != nil {
		return nil, ErrConfiguration
	}
	dec, err := age.Decrypt(in, identity)
	if err != nil {
		return nil, ErrIntegrity
	}
	r := &transferReader{journal: &Journal{key: parsed}, reader: bufio.NewReaderSize(dec, transferFrameLimit)}
	if err = readTransferFrame(r.reader, &r.header, nil); err != nil {
		return nil, err
	}
	if err = r.header.validate(r.journal); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *transferReader) each(ctx context.Context, visit func(transferRow) error) error {
	hash := sha256.New()
	for i := 1; i <= r.header.Events; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var row transferRow
		if readTransferFrame(r.reader, &row, hash) != nil || row.validate(r.journal, i) != nil {
			return ErrIntegrity
		}
		if visit != nil {
			if err := visit(row); err != nil {
				return err
			}
		}
	}
	var tail transferTrailer
	if readTransferFrame(r.reader, &tail, nil) != nil {
		return ErrIntegrity
	}
	proof, err := r.journal.key.Decrypt(tail.Checkpoint)
	defer clear(proof)
	if err != nil || !bytes.Equal(proof, checkpoint(r.header, hash.Sum(nil))) {
		return ErrIntegrity
	}
	// Consume the authentication tag, reject truncated streams and extra records.
	if _, err := r.reader.ReadByte(); err != io.EOF {
		return ErrIntegrity
	}
	return ctx.Err()
}

// VerifyTransfer reads the complete authenticated stream and optionally
// compares every field and key check against a stopped journal. A larger
// restored capacity is allowed; sequence and inventory must remain identical.
func VerifyTransfer(ctx context.Context, in io.Reader, key string, identity *age.ScryptIdentity, source *Stopped) (Inventory, error) {
	var empty Inventory
	transfer, err := openTransfer(ctx, in, key, identity)
	if err != nil {
		return empty, err
	}
	var visit func(transferRow) error
	var rows *sql.Rows
	if source != nil {
		tx, h, err := source.begin(ctx)
		if err != nil {
			return empty, err
		}
		defer tx.Rollback()
		if h.Capacity < transfer.header.Capacity {
			return empty, ErrIntegrity
		}
		h.Capacity = transfer.header.Capacity
		if h != transfer.header {
			return empty, ErrIntegrity
		}
		rows, err = tx.QueryContext(ctx, "SELECT "+journalRowColumns+" FROM journal_events ORDER BY seq")
		if err != nil {
			return empty, storageError(ctx)
		}
		defer rows.Close()
		visit = func(expected transferRow) error {
			if !rows.Next() {
				return ErrIntegrity
			}
			actual, err := readStored(rows)
			if err != nil || actual != expected {
				return ErrIntegrity
			}
			return nil
		}
	}
	if err = transfer.each(ctx, visit); err != nil {
		return empty, err
	}
	if rows != nil && (rows.Next() || rows.Err() != nil || !source.unchanged()) {
		return empty, ErrIntegrity
	}
	return transfer.header.Inventory, nil
}
