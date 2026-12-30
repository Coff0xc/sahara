package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

const maxRetentionDatabase int64 = 8 << 30

var (
	errRetentionBusy     = errors.New("stop control and all database clients before retention; resolve any SQLite sidecars through normal clean shutdown")
	errRetentionScope    = errors.New("require standalone private control state with a local .env, no setup or fleet parent and no recovery pair")
	errRetentionSpace    = errors.New("insufficient or unverifiable free space for retention, private recovery rehearsal and control journal")
	errRetentionEvidence = errors.New("control integrity, evidence, audit key or recovery coverage could not be verified")
)

// Acquire this lease after any setup-site locks. Legacy environment-only
// servers remain supported. Standalone retention always requires the file
// and also rejects open SQLite sidecars, including a zero-length WAL.
func controlProfileLease(state string, exclusive bool) (func(), error) {
	path := filepath.Join(state, ".env")
	var file *os.File
	var err error
	if exclusive {
		file, err = storage.OpenPrivate(path)
	} else {
		file, err = os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			return func() {}, nil
		}
	}
	if err != nil {
		return nil, errRetentionScope
	}
	if lockSiteFile(file, exclusive) != nil {
		file.Close()
		return nil, errRetentionBusy
	}
	release := func() { unlockSiteFile(file); _ = file.Close() }
	opened, openErr := file.Stat()
	info, statErr := os.Stat(path)
	if openErr != nil || statErr != nil || !info.Mode().IsRegular() || !os.SameFile(opened, info) ||
		exclusive && (info.Size() == 0 || info.Size() > 64<<10) {
		release()
		return nil, errRetentionScope
	}
	return release, nil
}

type controlRetention struct {
	root, archive, keyFile, pin, export string
	apply, verify                       bool
	cfg                                 config.Config
	pass                                string
	profile, source                     retentionInput
}

type retentionInput struct {
	path, hash string
	info       os.FileInfo
}

func readRetentionInput(ctx context.Context, path string, limit int64) (retentionInput, error) {
	info, err := privatefile.StatRegular(path)
	if err != nil || info.Size() <= 0 || info.Size() > limit {
		return retentionInput{}, errSnapshotPath
	}
	hash, err := retentionDigest(ctx, path)
	if err != nil {
		return retentionInput{}, err
	}
	return retentionInput{path: path, hash: hash, info: info}, nil
}

func (r retentionInput) unchanged(ctx context.Context) bool {
	info, err := privatefile.StatRegular(r.path)
	if err != nil || !os.SameFile(info, r.info) || info.Size() != r.info.Size() || !info.ModTime().Equal(r.info.ModTime()) {
		return false
	}
	hash, err := retentionDigest(ctx, r.path)
	return err == nil && hash == r.hash
}

func (o *controlRetention) paths() error {
	var err error
	o.root, err = storage.CanonicalDirectory(o.root)
	if err != nil {
		return errRetentionScope
	}
	for dir := o.root; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		for _, name := range []string{"site.json", fleetNodeManifest} {
			if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
				return errRetentionScope
			}
		}
	}
	o.archive, err = snapshotPath(o.archive, !o.verify)
	if err != nil || snapshotUnder(o.root, o.archive) {
		return errSnapshotPath
	}
	o.keyFile, err = snapshotPath(o.keyFile, false)
	if err != nil || snapshotUnder(o.root, o.keyFile) {
		return errSnapshotPath
	}
	if o.export != "" {
		o.export, err = snapshotPath(o.export, true)
		if err != nil || snapshotUnder(o.root, o.export) || !separateUpdateRoot(o.export) {
			return errSnapshotPath
		}
	}
	o.pass, err = snapshotPassphrase(o.keyFile)
	return err
}

func (o *controlRetention) run(ctx context.Context, stdout io.Writer) error {
	if err := o.paths(); err != nil {
		return err
	}
	release, err := controlProfileLease(o.root, true)
	if err != nil {
		return err
	}
	defer release()
	o.profile, err = readRetentionInput(ctx, filepath.Join(o.root, ".env"), 64<<10)
	if err != nil {
		return errRetentionScope
	}
	o.cfg, err = config.LoadDirectory(o.root)
	if err != nil || len(o.cfg.AuditKey) < 32 || o.cfg.RecoveryReplica != "" || !o.profile.unchanged(ctx) {
		return errRetentionScope
	}
	report := retentionReport{Scope: "standalone_control"}
	if o.verify {
		// An isolated recovery directory need only contain the audit key.
		// Never require a surviving production database for disaster recovery.
		snapshot, err := o.rehearse(ctx)
		if err != nil {
			return err
		}
		report.Action, report.Verified, report.Selected, report.Digest = "verified", true, snapshot.created, o.pin
		report.Recovery = &snapshot.recovery
		if o.export != "" {
			report.Checkpoint = snapshot.name
		}
	} else if err := o.retain(ctx, &report); err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(report)
}

func standaloneQuiet(path string) bool {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

func retentionSpace(dir string, bytes, reserve int64) bool {
	free, err := storage.Available(dir)
	return err == nil && free >= bytes && free-bytes >= reserve
}

func (o *controlRetention) reserve() int64 {
	return max(64<<20, int64(o.cfg.MinimumDiskMB)<<20)
}

func (o *controlRetention) inspect(ctx context.Context, report *retentionReport) (controlRecovery, error) {
	var coverage controlRecovery
	path := filepath.Join(o.root, "control.db")
	if !standaloneQuiet(path) {
		return coverage, errRetentionBusy
	}
	db, err := snapshotDatabase(path)
	if err != nil {
		return coverage, errRetentionEvidence
	}
	defer db.Close()
	var paired int
	if db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM recovery_pair)").Scan(&paired) != nil || paired != 0 {
		return coverage, errRetentionScope
	}
	coverage, err = verifyRestoredControl(ctx, db, o.cfg.AuditKey)
	if err != nil || !coverage.AuditKeyExercised {
		return coverage, errRetentionEvidence
	}
	if report != nil {
		report.Planned, err = store.VerifiedRetentionPlan(ctx, db, o.cfg.AuditKey, report.Selected, report.Days)
		if err != nil {
			return coverage, errRetentionApply
		}
	}
	return coverage, nil
}

func (o *controlRetention) sameCredentials(ctx context.Context) bool {
	pass, err := snapshotPassphrase(o.keyFile)
	return err == nil && pass == o.pass && o.profile.unchanged(ctx)
}

func (o *controlRetention) retain(ctx context.Context, report *retentionReport) error {
	if o.cfg.RequireSecrets("control") != nil {
		return errRetentionScope
	}
	if !o.cfg.RetentionArchiveRequired {
		return errRetentionPolicy
	}
	path := filepath.Join(o.root, "control.db")
	if !standaloneQuiet(path) {
		return errRetentionBusy
	}
	var err error
	o.source, err = readRetentionInput(ctx, path, maxRetentionDatabase)
	if err != nil {
		return err
	}
	report.Action, report.Selected, report.Days = "preview", time.Now().UTC(), o.cfg.RetentionDays
	before, err := o.inspect(ctx, report)
	if err != nil {
		return err
	}
	size := o.source.info.Size()
	if !retentionSpace(o.root, size, o.reserve()) || !retentionSpace(filepath.Dir(o.archive), size+(1<<20), 64<<20) || !retentionSpace(os.TempDir(), size*3, 64<<20) {
		return errRetentionSpace
	}
	if !o.source.unchanged(ctx) || !standaloneQuiet(o.source.path) || !o.sameCredentials(ctx) {
		return errSnapshotChanged
	}
	if !o.apply {
		return nil
	}
	if err := o.publish(ctx, report.Selected); err != nil {
		return err
	}
	return o.applyPublished(ctx, before, report)
}

func (o *controlRetention) applyPublished(ctx context.Context, before controlRecovery, report *retentionReport) error {
	snapshot, err := o.rehearse(ctx)
	if err != nil {
		return err
	}
	if snapshot.hash != o.source.hash || snapshot.recovery != before || !snapshot.created.Equal(report.Selected) ||
		!o.source.unchanged(ctx) || !standaloneQuiet(o.source.path) || !o.sameCredentials(ctx) {
		return errSnapshotChanged
	}
	if !retentionSpace(o.root, o.source.info.Size(), o.reserve()) {
		return errRetentionSpace
	}
	guard := func() bool {
		current, err := privatefile.StatRegular(o.source.path)
		return err == nil && os.SameFile(current, o.source.info) && o.sameCredentials(ctx)
	}
	if err := commitRetention(ctx, o.cfg, o.archive, o.pin, o.source.hash, report, guard); err != nil {
		return err
	}
	after, err := o.inspect(ctx, nil)
	if err != nil || after.AuditEntries != before.AuditEntries+1 ||
		int64(before.RetainedEvents-after.RetainedEvents) != report.Removed["events"] ||
		int64(before.EncryptedEvidence-after.EncryptedEvidence) != report.Removed["event_evidence"] ||
		int64(before.SSHLifecycleEvidence-after.SSHLifecycleEvidence) != report.Removed["ssh_lifecycle"] ||
		int64(before.AgentEvidence-after.AgentEvidence) != report.Removed["agent_events"] {
		return errRetentionCommitted
	}
	report.Recovery = &snapshot.recovery
	return nil
}
