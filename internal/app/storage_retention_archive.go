package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/updates"
)

type retentionCheckpoint struct {
	created    time.Time
	hash, name string
	recovery   controlRecovery
}

// A stopped standalone control archive contains the exact original
// database, plus the HMAC checkpoint name for its bytes and selection
// timestamp. Keep plaintext exclusively in a new, private local stage.
func (o *controlRetention) publish(ctx context.Context, at time.Time) (err error) {
	return o.publishVersion(ctx, at, store.SchemaVersion)
}

// A pre-upgrade archive retains the actual, independently verified source
// schema. It must never be advertised as a current-version retention archive.
func (o *controlRetention) publishVersion(ctx context.Context, at time.Time, schema int) (err error) {
	stage, err := privatefile.MkdirTemp("", ".sahara-retain-")
	if err != nil {
		return errSnapshotIO
	}
	defer func() {
		if os.RemoveAll(stage) != nil {
			err = errSnapshotIO
		}
	}()
	source, err := storage.OpenPrivate(o.source.path)
	if err != nil {
		return errSnapshotPath
	}
	defer source.Close()
	path := filepath.Join(stage, "control.db")
	copy, err := privatefile.CreateExclusive(path)
	if err != nil {
		return errSnapshotIO
	}
	name, copyErr := streamCheckpoint(ctx, source, o.source.info.Size(), at.Format(checkpointLayout), o.cfg.AuditKey, copy)
	if errors.Join(copyErr, copy.Sync(), copy.Close()) != nil {
		return errSnapshotIO
	}
	if !o.source.unchanged(ctx) || !standaloneQuiet(o.source.path) {
		return errSnapshotChanged
	}
	body := []byte(name)
	if privatefile.WriteExclusive(filepath.Join(stage, "checkpoint.name"), body) != nil {
		return errSnapshotIO
	}
	manifest := siteManifest{Format: snapshotFormat, Schema: schema, Created: at, Files: []siteEntry{
		{Name: "checkpoint.name", Size: int64(len(body)), Hash: updates.Digest(body)},
		{Name: "control.db", Size: o.source.info.Size(), Hash: o.source.hash},
	}}
	cipher, err := privatefile.MkdirTemp(filepath.Dir(o.archive), ".sahara-retain-cipher-")
	if err != nil {
		return errSnapshotIO
	}
	defer func() {
		if os.RemoveAll(cipher) != nil {
			err = errSnapshotIO
		}
	}()
	temp := filepath.Join(cipher, "archive.tar.age")
	if err := encodeSiteArchive(ctx, stage, temp, o.pass, manifest); err != nil {
		return err
	}
	checked, err := decodeSiteArchive(ctx, temp, "", o.pass)
	if err != nil || !manifest.equal(checked) || !manifest.Created.Equal(checked.Created) {
		return errSnapshotVerify
	}
	pin, err := retentionDigest(ctx, temp)
	if err != nil || ctx.Err() != nil || !o.source.unchanged(ctx) || !o.sameCredentials(ctx) {
		return errSnapshotChanged
	}
	if privatefile.Publish(temp, o.archive) != nil {
		return errSnapshotIO
	}
	o.pin = pin
	return nil
}

// Verify the published bytes independently of the encoder and the live
// database. No SQLite connection is opened until the exact two-file shape,
// HMAC, pinned archive digest, control version and file hashes all match.
func (o *controlRetention) rehearse(ctx context.Context) (result retentionCheckpoint, err error) {
	cipher, err := readRetentionInput(ctx, o.archive, maxRetentionDatabase+(64<<20))
	if err != nil || cipher.hash != o.pin {
		return result, errSnapshotVerify
	}
	if !retentionSpace(os.TempDir(), cipher.info.Size()*3, 64<<20) {
		return result, errRetentionSpace
	}
	stage, err := privatefile.MkdirTemp("", ".sahara-retention-check-")
	if err != nil {
		return result, errSnapshotIO
	}
	defer func() {
		if os.RemoveAll(stage) != nil {
			err = errSnapshotIO
		}
	}()
	m, err := decodeSiteArchive(ctx, o.archive, stage, o.pass)
	if err != nil || m.Schema != store.SchemaVersion || len(m.Files) != 2 || m.Files[0].Name != "checkpoint.name" ||
		m.Files[0].Size > 256 || m.Files[1].Name != "control.db" || m.Files[1].Size < 1 || m.Files[1].Size > maxRetentionDatabase {
		return result, errSnapshotVerify
	}
	marker, err := readUpdateFile(filepath.Join(stage, "checkpoint.name"), 256)
	if err != nil {
		return result, errSnapshotVerify
	}
	source := filepath.Join(stage, "control.db")
	stamp := m.Created.UTC().Format(checkpointLayout)
	name, err := checkpointName(ctx, source, stamp, o.cfg.AuditKey)
	if err != nil || name != string(marker) {
		return result, errSnapshotVerify
	}
	// A restore would normally detach a pair. Do not accept paired data
	// under this standalone contract, even during an isolated rehearsal.
	db, err := snapshotDatabase(source)
	if err != nil {
		return result, errSnapshotVerify
	}
	var paired, version int
	err = db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM recovery_pair),(SELECT user_version FROM pragma_user_version)").Scan(&paired, &version)
	if errors.Join(err, db.Close()) != nil || paired != 0 || version != m.Schema {
		return result, errRetentionScope
	}
	recovery, err := rehearseCheckpoint(ctx, source, stage, o.cfg.AuditKey)
	if err != nil || !recovery.AuditKeyExercised {
		return result, errRetentionEvidence
	}
	if !cipher.unchanged(ctx) || !o.sameCredentials(ctx) || ctx.Err() != nil {
		return result, errSnapshotChanged
	}
	if o.export != "" {
		if err := o.exportCheckpoint(ctx, source, stamp, name, m.Files[1].Size); err != nil {
			return result, err
		}
	}
	return retentionCheckpoint{created: m.Created, hash: m.Files[1].Hash, name: name, recovery: recovery}, nil
}

func (o *controlRetention) exportCheckpoint(ctx context.Context, source, stamp, name string, size int64) (err error) {
	parent := filepath.Dir(o.export)
	if !retentionSpace(parent, size, 64<<20) {
		return errRetentionSpace
	}
	stage, err := privatefile.MkdirTemp(parent, ".sahara-export-")
	if err != nil {
		return errSnapshotIO
	}
	defer func() {
		if os.RemoveAll(stage) != nil {
			err = errSnapshotIO
		}
	}()
	path := filepath.Join(stage, name)
	in, err := storage.OpenPrivate(source)
	if err != nil {
		return errSnapshotPath
	}
	defer in.Close()
	out, err := privatefile.CreateExclusive(path)
	if err != nil {
		return errSnapshotIO
	}
	actual, copyErr := streamCheckpoint(ctx, in, size, stamp, o.cfg.AuditKey, out)
	if errors.Join(copyErr, out.Sync(), out.Close()) != nil || actual != name || !validCheckpoint(ctx, path, o.cfg.AuditKey) {
		return errSnapshotVerify
	}
	if ctx.Err() != nil || privatefile.Mkdir(o.export) != nil || privatefile.Publish(path, filepath.Join(o.export, name)) != nil {
		return errSnapshotIO
	}
	return nil
}
