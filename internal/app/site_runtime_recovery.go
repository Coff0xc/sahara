package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

var (
	errSiteWAL            = errors.New("cannot verify a complete committed WAL; keep the original database and all sidecars together for offline recovery")
	errRecoveryIncomplete = errors.New("SQLite recovery did not complete all checks; keep services stopped, preserve remaining sidecars and review recovery material")
)

func recoverableWAL(name string) bool {
	switch name {
	case "control/control.db-wal", "sensor/outbox.db-wal", "terminal/terminal-outbox.db-wal":
		return true
	}
	return false
}

type siteWAL struct {
	name   string
	frames int64
}

// Count the current salt generation only. SQLite itself verifies the
// rolling checksums and must subsequently confirm this same committed
// frame count. A partial frame or uncommitted tail gets no automatic repair.
func inspectSiteWAL(ctx context.Context, path string) (int64, error) {
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return 0, errSiteWAL
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, errSiteWAL
	}
	var header [32]byte
	if _, err := io.ReadFull(f, header[:]); err != nil {
		return 0, errSiteWAL
	}
	word := binary.BigEndian.Uint32
	magic, page := word(header[:4]), int64(word(header[8:12]))
	if magic&^1 != 0x377f0682 || word(header[4:8]) != 3007000 || page < 512 || page > 65536 || page&(page-1) != 0 || (info.Size()-32)%(page+24) != 0 {
		return 0, errSiteWAL
	}
	var active int64
	var stale, commit bool
	var frame [24]byte
	for offset := int64(32); offset < info.Size(); offset += page + 24 {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if _, err := f.ReadAt(frame[:], offset); err != nil {
			return 0, errSiteWAL
		}
		if !bytes.Equal(frame[8:16], header[16:24]) {
			// WAL recycling leaves old frames in the tail. A frame with
			// only one altered salt word is ambiguous, so refuse it.
			if bytes.Equal(frame[8:12], header[16:20]) || bytes.Equal(frame[12:16], header[20:24]) {
				return 0, errSiteWAL
			}
			stale = true
			continue
		}
		if stale || word(frame[:4]) == 0 {
			return 0, errSiteWAL
		}
		active++
		commit = word(frame[4:8]) != 0
	}
	if active == 0 || !commit {
		return 0, errSiteWAL
	}
	return active, nil
}

func applySiteWAL(ctx context.Context, dir string, w siteWAL) error {
	path := filepath.Join(dir, filepath.FromSlash(w.name))
	dsn, err := sqliteutil.DSN(path, url.Values{"mode": {"rw"}, "_pragma": {"trusted_schema(OFF)", "busy_timeout(1000)", "synchronous(FULL)"}})
	if err != nil {
		return errSiteWAL
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return errSiteWAL
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	var mode string
	var busy, frames, applied int64
	if db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode) != nil || mode != "wal" ||
		db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(FULL)").Scan(&busy, &frames, &applied) != nil || busy != 0 || frames != w.frames || applied != frames {
		return errSiteWAL
	}
	if db.Close() != nil || !cleanLocalDatabase(path) {
		return errSiteWAL
	}
	return nil
}

func copyRecoveryInput(ctx context.Context, root, stage string, e siteEntry) error {
	src, err := storage.OpenPrivate(filepath.Join(root, filepath.FromSlash(e.Name)))
	if err != nil {
		return errSnapshotPath
	}
	defer src.Close()
	dst := filepath.Join(stage, filepath.FromSlash(e.Name))
	if privatefile.MkdirAll(filepath.Dir(dst)) != nil {
		return errSnapshotIO
	}
	f, err := privatefile.CreateExclusive(dst)
	if err != nil {
		return errSnapshotIO
	}
	digest, err := copySiteBytes(ctx, f, src, e.Size)
	if errors.Join(err, f.Close()) != nil {
		return errSnapshotIO
	}
	if digest != e.Hash {
		return errSnapshotChanged
	}
	return nil
}

func runRecoverSite(ctx context.Context, args []string, stdout, stderr io.Writer) (err error) {
	root, err := siteRuntimeFlags("site-recover", args, stderr, nil)
	if err != nil {
		return err
	}
	release, err := stopGuard(root)
	if err != nil {
		return err
	}
	defer release()
	return recoverStoppedSite(ctx, root, stdout)
}

// The caller must hold the exclusive active-site lease and all three
// loopback port reservations throughout rehearsal and application.
func recoverStoppedSite(ctx context.Context, root string, stdout io.Writer) (err error) {
	source, err := inspectSiteFiles(ctx, root, true)
	if err != nil {
		return err
	}
	if source.Schema != store.SchemaVersion {
		return errSiteVersion
	}
	if _, err := checkSiteFiles(root, source, true); err != nil {
		return err
	}
	var logs []siteWAL
	var total int64
	for _, f := range source.Files {
		if recoverableWAL(f.Name) && f.Size > 0 {
			frames, err := inspectSiteWAL(ctx, filepath.Join(root, filepath.FromSlash(f.Name)))
			if err != nil {
				return err
			}
			logs = append(logs, siteWAL{name: strings.TrimSuffix(f.Name, "-wal"), frames: frames})
			total += frames
		}
	}
	if len(logs) == 0 {
		return errors.New("no nonempty WAL found; use doctor --site DIR")
	}
	temp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil || !filepath.IsAbs(temp) || snapshotUnder(root, temp) {
		return errSnapshotPath
	}
	stage, err := privatefile.MkdirTemp(temp, "sahara-recovery-")
	if err != nil {
		return errSnapshotIO
	}
	defer func() {
		if os.RemoveAll(stage) != nil {
			err = errors.Join(err, errSnapshotIO)
		}
	}()
	free, err := storage.Available(stage)
	if err != nil {
		return errSnapshotIO
	}
	for _, e := range source.Files {
		free -= e.Size
		if recoverableWAL(e.Name) {
			free -= e.Size
		}
		if free < 64<<20 {
			return errSnapshotIO
		}
	}
	for _, e := range source.Files {
		// Let SQLite rebuild its temporary WAL index in the private rehearsal.
		if strings.HasSuffix(e.Name, "-shm") {
			continue
		}
		if err := copyRecoveryInput(ctx, root, stage, e); err != nil {
			return err
		}
	}
	for _, w := range logs {
		if err := applySiteWAL(ctx, stage, w); err != nil {
			return err
		}
	}
	rehearsal, err := inventorySite(ctx, stage)
	if err != nil || rehearsal.Schema != store.SchemaVersion {
		return errSiteWAL
	}
	if err := validateSnapshotSite(ctx, stage, rehearsal); err != nil {
		return err
	}
	current, err := inspectSiteFiles(ctx, root, true)
	if err != nil || !source.unchanged(current) {
		return errSnapshotChanged
	}
	for _, w := range logs {
		dir := filepath.Dir(filepath.Join(root, filepath.FromSlash(w.name)))
		free, err := storage.Available(dir)
		if err != nil || free-source.source[w.name+"-wal"].Size() < 64<<20 {
			return errSnapshotIO
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// No manual deletion, truncation or journal-mode change. Each verified
	// database is checkpointed and closed by SQLite. Multi-file recovery
	// cannot be atomic across a power failure.
	for _, w := range logs {
		if err := applySiteWAL(ctx, root, w); err != nil {
			return errRecoveryIncomplete
		}
	}
	final, err := inventorySite(ctx, root)
	if err != nil || !sameRecoveredFiles(rehearsal, final) || validateSnapshotSite(ctx, root, final) != nil {
		return errRecoveryIncomplete
	}
	return json.NewEncoder(stdout).Encode(struct {
		Databases int   `json:"recovered_databases"`
		Frames    int64 `json:"committed_frames"`
		Verified  bool  `json:"verified"`
		Started   bool  `json:"services_started"`
	}{len(logs), total, true, false})
}

func sameRecoveredFiles(a, b siteManifest) bool {
	data := func(m siteManifest) []siteEntry {
		var kept []siteEntry
		for _, entry := range m.Files {
			if !strings.HasSuffix(entry.Name, "-shm") && !strings.HasSuffix(entry.Name, "-wal") {
				kept = append(kept, entry)
			}
		}
		return kept
	}
	x, y := data(a), data(b)
	if a.Schema != b.Schema || len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}
