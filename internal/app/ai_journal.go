package app

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"

	"filippo.io/age"
	"github.com/Coff0xc/sahara/internal/decoyjournal"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

var (
	errAIJournalOptions  = errors.New("invalid ai-journal options; use archive, verify or restore --help")
	errAIJournalPrivate  = errors.New("AI journal requires private local paths, the original evidence key and an independent snapshot key")
	errAIJournalTransfer = errors.New("AI journal transfer or integrity check failed; retain the source and inspect available space and key versions")
	errAIJournalDigest   = errors.New("encrypted archive does not match the expected external SHA-256")
	errAIJournalPublish  = errors.New("AI journal publication not confirmed; inspect the new destination before retrying")
)

const aiArchiveSuffix = ".ai-journal.age"
const aiJournalReserve int64 = 64 << 20

type aiJournalOptions struct {
	op, state, key, archive, digest, target string
	capacity                                int
}
type aiJournalReport struct {
	decoyjournal.Inventory
	Status            string `json:"status"`
	SHA256            string `json:"archive_sha256"`
	Compared          bool   `json:"compared"`
	EffectiveCapacity int    `json:"effective_capacity"`
	Remaining         int    `json:"remaining"`
}

func runAIJournal(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errAIJournalOptions
	}
	c := aiJournalOptions{op: args[0]}
	fs := flag.NewFlagSet("ai-journal "+c.op, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&c.key, "key", "", "separate private *.key from site-snapshot keygen")
	fs.StringVar(&c.archive, "archive", "", "encrypted *.ai-journal.age archive")
	switch c.op {
	case "archive", "verify":
		fs.StringVar(&c.state, "state-dir", "", "stopped aidecoy journal directory (optional for verify)")
	case "restore":
		fs.StringVar(&c.target, "restore-to", "", "new private journal directory")
		fs.IntVar(&c.capacity, "max-events", 0, "keep archived capacity if omitted; only equal or larger values up to 10000000 are allowed")
	default:
		return errAIJournalOptions
	}
	if c.op != "archive" {
		fs.StringVar(&c.digest, "sha256", "", "expected independent SHA-256 of encrypted archive")
	}
	err := fs.Parse(args[1:])
	if errors.Is(err, flag.ErrHelp) {
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return nil
	}
	if err != nil || fs.NArg() != 0 || !strings.HasSuffix(c.key, ".key") || !strings.HasSuffix(c.archive, aiArchiveSuffix) || c.op == "archive" && c.state == "" || c.op == "restore" && c.target == "" {
		return errAIJournalOptions
	}
	seen := map[string]bool{}
	for i := 1; i < len(args); i++ {
		name, _, inline := strings.Cut(strings.TrimLeft(args[i], "-"), "=")
		if name == "" || seen[name] {
			return errAIJournalOptions
		}
		seen[name] = true
		if !inline {
			i++
		}
	}
	if seen["state-dir"] && c.state == "" || seen["max-events"] && (c.capacity < 1 || c.capacity > decoyjournal.MaxCapacity) {
		return errAIJournalOptions
	}
	if c.op != "archive" {
		b, err := hex.DecodeString(c.digest)
		if err != nil || len(b) != sha256.Size || hex.EncodeToString(b) != c.digest {
			return errAIJournalOptions
		}
	}
	report, err := c.execute(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, decoyjournal.ErrMigrationCapacity) {
			return errors.New("restored capacity must be at least the archive capacity and no greater than 10000000")
		}
		for _, safe := range []error{errAIJournalDigest, errAIJournalPrivate, errAIJournalPublish, decoyjournal.ErrBusy} {
			if errors.Is(err, safe) {
				return safe
			}
		}
		return errAIJournalTransfer
	}
	return json.NewEncoder(stdout).Encode(report)
}

func (c aiJournalOptions) execute(ctx context.Context) (aiJournalReport, error) {
	var result aiJournalReport
	if err := ctx.Err(); err != nil {
		return result, err
	}
	evidence := os.Getenv("TRAP_AIDECOY_EVIDENCE_KEY")
	raw, err := base64.URLEncoding.Strict().DecodeString(evidence)
	if err != nil || len(raw) != 32 {
		return result, errAIJournalPrivate
	}
	defer clear(raw)
	key, err := snapshotPath(c.key, false)
	if err != nil {
		return result, errAIJournalPrivate
	}
	pass, err := snapshotPassphrase(key)
	if err != nil || base64.RawURLEncoding.EncodeToString(raw) == pass {
		return result, errAIJournalPrivate
	}
	archive, err := snapshotPath(c.archive, c.op == "archive")
	if err != nil {
		return result, errAIJournalPrivate
	}
	var source *decoyjournal.Stopped
	if c.state != "" {
		state, err := storage.CanonicalDirectory(c.state)
		if err != nil || !separateUpdateRoot(state) || !outsideFleetLayout(state) || snapshotUnder(state, key) || snapshotUnder(state, archive) {
			return result, errAIJournalPrivate
		}
		if _, err := os.Lstat(filepath.Join(state, "site.json")); !errors.Is(err, os.ErrNotExist) {
			return result, errAIJournalPrivate
		}
		release, err := holdSiteAccess("", state)
		if err != nil {
			return result, errAIJournalPrivate
		}
		defer release()
		source, err = decoyjournal.OpenStopped(filepath.Join(state, "ai-events.db"), evidence)
		if err != nil {
			return result, err
		}
		defer source.Close()
	}
	if c.op == "archive" {
		stage, err := privatefile.MkdirTemp(filepath.Dir(archive), ".ai-seal-")
		if err != nil {
			return result, errAIJournalPrivate
		}
		defer os.Remove(stage)
		file := filepath.Join(stage, "sealed"+aiArchiveSuffix)
		defer os.Remove(file)
		original, err := writeAIJournal(ctx, source, file, pass)
		if err != nil {
			return result, err
		}
		checked, digest, err := checkAIJournal(ctx, file, "", evidence, pass, source)
		if err != nil || original != checked {
			return result, errAIJournalTransfer
		}
		if ctx.Err() != nil || privatefile.Publish(file, archive) != nil || os.Remove(file) != nil {
			return result, errAIJournalPublish
		}
		return aiJournalResult("archived", original, digest, true, original.Capacity), nil
	}
	if c.op == "verify" {
		info, _, err := checkAIJournal(ctx, archive, c.digest, evidence, pass, source)
		if err != nil {
			return result, err
		}
		capacity := info.Capacity
		if source != nil {
			capacity, err = source.Capacity(ctx)
			if err != nil {
				return result, err
			}
		}
		return aiJournalResult("verified", info, c.digest, source != nil, capacity), nil
	}
	dest, err := snapshotPath(c.target, true)
	if err != nil || !separateUpdateRoot(dest) || !outsideFleetLayout(dest) {
		return result, errAIJournalPrivate
	}
	return restoreAIJournal(ctx, archive, dest, c.digest, evidence, pass, c.capacity)
}

func aiJournalResult(status string, info decoyjournal.Inventory, digest string, compared bool, effective int) aiJournalReport {
	return aiJournalReport{Inventory: info, Status: status, SHA256: digest, Compared: compared, EffectiveCapacity: effective, Remaining: effective - info.Events}
}

func writeAIJournal(ctx context.Context, source *decoyjournal.Stopped, path, pass string) (decoyjournal.Inventory, error) {
	var empty decoyjournal.Inventory
	free, err := storage.Available(filepath.Dir(path))
	if err != nil || free <= aiJournalReserve {
		return empty, errAIJournalTransfer
	}
	f, err := privatefile.CreateExclusive(path)
	if err != nil {
		return empty, errAIJournalPrivate
	}
	defer f.Close()
	r, err := age.NewScryptRecipient(pass)
	if err != nil {
		return empty, errAIJournalPrivate
	}
	r.SetWorkFactor(snapshotWorkFactor)
	info, err := source.Seal(ctx, &aiJournalWriter{writer: f, remaining: free - aiJournalReserve}, r)
	if err != nil {
		return empty, err
	}
	if f.Sync() != nil || f.Close() != nil {
		return empty, errAIJournalTransfer
	}
	return info, nil
}

type aiJournalWriter struct {
	writer    io.Writer
	remaining int64
}

func (w *aiJournalWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.remaining {
		return 0, errAIJournalTransfer
	}
	n, err := w.writer.Write(p)
	w.remaining -= int64(n)
	return n, err
}

type aiJournalReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r aiJournalReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

func aiJournalIdentity(pass string) (*age.ScryptIdentity, error) {
	identity, err := age.NewScryptIdentity(pass)
	if err != nil {
		return nil, errAIJournalPrivate
	}
	identity.SetMaxWorkFactor(snapshotWorkFactor)
	return identity, nil
}

func aiJournalUnchanged(path string, original os.FileInfo) bool {
	current, err := storage.OpenPrivate(path)
	if err != nil {
		return false
	}
	info, err := current.Stat()
	return current.Close() == nil && err == nil && os.SameFile(original, info) &&
		original.Size() == info.Size() && original.ModTime().Equal(info.ModTime())
}

// Hash the exact ciphertext consumed by age. Neither a valid key nor a valid
// envelope establishes which historical checkpoint was selected.
func checkAIJournal(ctx context.Context, path, expected, evidence, pass string, source *decoyjournal.Stopped) (decoyjournal.Inventory, string, error) {
	var empty decoyjournal.Inventory
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return empty, "", errAIJournalPrivate
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || before.Size() <= 0 {
		return empty, "", errAIJournalPrivate
	}
	identity, err := aiJournalIdentity(pass)
	if err != nil {
		return empty, "", err
	}
	sum := sha256.New()
	reader := io.TeeReader(aiJournalReader{ctx, f}, sum)
	snapshot, err := decoyjournal.VerifyTransfer(ctx, reader, evidence, identity, source)
	if err != nil {
		return empty, "", err
	}
	if n, err := f.Seek(0, io.SeekCurrent); err != nil || n != before.Size() || !aiJournalUnchanged(path, before) {
		return empty, "", errAIJournalTransfer
	}
	digest := hex.EncodeToString(sum.Sum(nil))
	if expected != "" && expected != digest {
		return empty, "", errAIJournalDigest
	}
	return snapshot, digest, nil
}

func restoreAIJournal(ctx context.Context, archive, dest, expected, evidence, pass string, capacity int) (aiJournalReport, error) {
	var empty aiJournalReport
	parent := filepath.Dir(dest)
	source, err := storage.OpenPrivate(archive)
	if err != nil {
		return empty, errAIJournalPrivate
	}
	defer source.Close()
	stat, err := source.Stat()
	if err != nil || stat.Size() <= 0 {
		return empty, errAIJournalPrivate
	}
	free, err := storage.Available(parent)
	if err != nil || stat.Size() > (free-aiJournalReserve)/3 {
		return empty, errAIJournalTransfer
	}
	identity, err := aiJournalIdentity(pass)
	if err != nil {
		return empty, err
	}
	// Check the external checkpoint before opening a destination database.
	sum := sha256.New()
	if n, err := io.Copy(sum, aiJournalReader{ctx, source}); err != nil || n != stat.Size() || hex.EncodeToString(sum.Sum(nil)) != expected || !aiJournalUnchanged(archive, stat) {
		return empty, errAIJournalDigest
	}
	if _, err = source.Seek(0, io.SeekStart); err != nil {
		return empty, errAIJournalTransfer
	}
	stage, err := privatefile.MkdirTemp(parent, ".ai-restore-")
	if err != nil {
		return empty, errAIJournalPrivate
	}
	db := filepath.Join(stage, "ai-events.db")
	defer func() {
		for _, suffix := range []string{"-shm", "-wal", "-journal", ""} {
			_ = os.Remove(db + suffix)
		}
		_ = os.Remove(stage)
	}()
	sum.Reset()
	info, err := decoyjournal.RestoreTransfer(ctx, io.TeeReader(aiJournalReader{ctx, source}, sum), evidence, identity, db, capacity)
	if err != nil {
		return empty, err
	}
	if hex.EncodeToString(sum.Sum(nil)) != expected {
		return empty, errAIJournalDigest
	}
	if capacity == 0 {
		capacity = info.Capacity
	}
	// Reopen freshly checkpointed SQLite and compare every original field,
	// including the original sequence, index, receipt time and ciphertext.
	candidate, err := decoyjournal.OpenStopped(db, evidence)
	if err != nil {
		return empty, err
	}
	checked, _, err := checkAIJournal(ctx, archive, expected, evidence, pass, candidate)
	effective, capErr := candidate.Capacity(ctx)
	closeErr := candidate.Close()
	if err != nil || capErr != nil || closeErr != nil || checked != info || effective != capacity {
		return empty, errAIJournalTransfer
	}
	if err = ctx.Err(); err != nil {
		return empty, err
	}
	if !separateUpdateRoot(dest) || !outsideFleetLayout(dest) {
		return empty, errAIJournalPrivate
	}
	if privatefile.Mkdir(dest) != nil || privatefile.CheckDirectory(dest) != nil {
		return empty, errAIJournalPrivate
	}
	if privatefile.Publish(db, filepath.Join(dest, "ai-events.db")) != nil || os.Remove(db) != nil || syncUpdateDir(parent) != nil {
		return empty, errAIJournalPublish
	}
	return aiJournalResult("restored", info, expected, true, capacity), nil
}
