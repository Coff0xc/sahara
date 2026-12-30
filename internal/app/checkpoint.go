package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/backup"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

// Open the source without initialization or migrations. A wrong state
// directory must never turn an empty database into a successful backup.
func snapshotControl(ctx context.Context, cfg config.Config, target string) error {
	path := filepath.Join(cfg.StateDir, "control.db")
	if _, err := privatefile.StatRegular(path); err != nil {
		return fmt.Errorf("existing private control database required: %w", err)
	}
	if err := privatefile.CheckDatabase(path); err != nil {
		return err
	}
	quiet, err := guardQuietPrevious(ctx, path)
	if err != nil {
		return err
	}
	options := url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(5000)", "trusted_schema(OFF)"}}
	if quiet != nil {
		defer quiet.release()
		options.Set("immutable", "1")
	}
	dsn, err := sqliteutil.DSN(path, options)
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version < 1 || version > store.SchemaVersion {
		return errors.New("unreadable or unsupported control schema")
	}
	source := store.Store{DB: db}
	if quiet != nil {
		return quiet.backup(ctx, &source, target)
	}
	return source.Backup(ctx, target)
}

type checkpointReport struct {
	Name       string          `json:"name"`
	VerifiedAt time.Time       `json:"verified_at"`
	Recovery   controlRecovery `json:"recovery"`
	Pruned     int             `json:"pruned"`
	Unverified int             `json:"unverified_retained"`
}

func runCheckpoint(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("checkpoint", flag.ContinueOnError)
	flags.SetOutput(stderr)
	site := flags.String("site", "", "isolated local site created by setup")
	state := flags.String("state-dir", "", "control state directory")
	dir := flags.String("directory", "", "dedicated private checkpoint directory")
	verify := flags.String("verify", "", "verify and rehearse a managed checkpoint without publishing")
	restore := flags.String("restore-to", "", "with --verify, install the verified control database in a new directory")
	record := flags.Bool("record-status", false, "report completed backup rehearsal time to the control health page")
	interval := flags.Duration("interval", 0, "repeat after this duration, minimum 1 minute (default once)")
	keep := flags.Int("keep", 0, "retain this many verified checkpoints from this key (default retain all)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || (*site != "" && *state != "") || (*dir == "") == (*verify == "") || (*restore != "" && *verify == "") || *keep < 0 || *keep > 1000 ||
		(*interval != 0 && (*interval < time.Minute || *keep == 0)) || (*verify != "" && (*keep != 0 || *interval != 0 || *record)) {
		return errors.New("choose --directory or --verify FILE, use only one source, and specify --keep 1..1000 with a repeating interval of at least 1m")
	}
	release, err := holdSiteAccess(*site, *state)
	if err != nil {
		return err
	}
	defer release()
	cfg, err := controlConfig(*site, *state)
	if err != nil {
		return err
	}
	if len(cfg.AuditKey) < 32 {
		return errors.New("checkpoint requires the original control audit key")
	}
	for _, out := range []string{*dir, *restore} {
		if out != "" {
			if err := outsideControl(cfg.StateDir, out); err != nil {
				return err
			}
		}
	}
	encoder := json.NewEncoder(stdout)
	if *verify != "" {
		parent := ""
		if *restore != "" {
			parent = filepath.Dir(*restore)
		}
		stage, err := privatefile.MkdirTemp(parent, "sahara-verify-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(stage)
		source, err := freezeCheckpoint(ctx, *verify, stage, cfg.AuditKey)
		if err != nil {
			return err
		}
		report, err := rehearseCheckpoint(ctx, source, stage, cfg.AuditKey)
		if err != nil {
			return err
		}
		if *restore != "" {
			checked := filepath.Join(stage, "restore", "control.db")
			if !cleanLocalDatabase(checked) || ctx.Err() != nil {
				return errors.New("restored database is not ready for publication")
			}
			if err := privatefile.Mkdir(*restore); err != nil {
				return fmt.Errorf("restore requires a new directory: %w", err)
			}
			if err := privatefile.Publish(checked, filepath.Join(*restore, "control.db")); err != nil {
				_ = os.Remove(*restore) // only if still empty
				return err
			}
		}
		return encoder.Encode(checkpointReport{Name: filepath.Base(*verify), VerifiedAt: time.Now().UTC(), Recovery: report})
	}
	for {
		report, err := createCheckpoint(ctx, cfg, *dir, *keep, *record)
		if err != nil {
			return err
		}
		if err := encoder.Encode(report); err != nil {
			return err
		}
		if *interval == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(*interval):
		}
	}
}

// Authenticate the private copy SQLite will actually read. No sidecars
// from the supplied directory participate in a verified restoration.
func freezeCheckpoint(ctx context.Context, path, stage, key string) (string, error) {
	info, err := privatefile.StatRegular(path)
	if err != nil || info.Size() <= 0 || info.Size() > 8<<30 {
		return "", errors.New("invalid checkpoint file")
	}
	in, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer in.Close()
	if opened, err := in.Stat(); err != nil || !os.SameFile(info, opened) {
		return "", errors.New("checkpoint changed before verification")
	}
	destination := filepath.Join(stage, "snapshot.db")
	out, err := privatefile.CreateExclusive(destination)
	if err != nil {
		return "", err
	}
	stamp, _, _ := strings.Cut(strings.TrimPrefix(filepath.Base(path), "control-"), "-")
	name, copyErr := streamCheckpoint(ctx, in, info.Size(), stamp, key, out)
	if err := errors.Join(copyErr, out.Close()); err != nil {
		return "", err
	}
	if !hmac.Equal([]byte(name), []byte(filepath.Base(path))) {
		return "", errors.New("checkpoint name, content or key does not verify")
	}
	return destination, nil
}

func rehearseCheckpoint(ctx context.Context, source, stage, key string) (controlRecovery, error) {
	path, err := backup.Restore(ctx, source, filepath.Join(stage, "restore"), key)
	if err != nil {
		return controlRecovery{}, fmt.Errorf("checkpoint restore rehearsal: %w", err)
	}
	db, err := openVerificationDatabase(path)
	if err != nil {
		return controlRecovery{}, err
	}
	report, verifyErr := verifyRestoredControl(ctx, db, key)
	if err := errors.Join(verifyErr, db.Close()); err != nil {
		return controlRecovery{}, err
	}
	if !report.AuditKeyExercised {
		return controlRecovery{}, errors.New("checkpoint needs at least one authenticated audit entry or node key")
	}
	return report, nil
}

const checkpointLayout = "20060102T150405.000000000Z"

// Bind both the sortable creation time and the entire SQLite snapshot to the
// site's audit key. Rotation never selects files by a name pattern alone.
func checkpointName(ctx context.Context, path, stamp, key string) (string, error) {
	info, err := privatefile.StatRegular(path)
	if err != nil || info.Size() <= 0 || info.Size() > 8<<30 {
		return "", errors.New("invalid checkpoint file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return "", errors.New("checkpoint changed during verification")
	}
	return streamCheckpoint(ctx, f, info.Size(), stamp, key, io.Discard)
}

func streamCheckpoint(ctx context.Context, f io.Reader, size int64, stamp, key string, dst io.Writer) (string, error) {
	if _, err := time.Parse(checkpointLayout, stamp); err != nil {
		return "", errors.New("invalid checkpoint timestamp")
	}
	mac := hmac.New(sha256.New, []byte(key))
	io.WriteString(mac, "sahara-control-checkpoint-v1/"+stamp+"/")
	writer := io.MultiWriter(mac, dst)
	buf := make([]byte, 128<<10)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := f.Read(buf)
		total += int64(n)
		if total > size {
			return "", errors.New("checkpoint size changed")
		}
		if _, err := writer.Write(buf[:n]); err != nil {
			return "", err
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	if total != size {
		return "", errors.New("checkpoint truncated")
	}
	return "control-" + stamp + "-" + hex.EncodeToString(mac.Sum(nil)) + ".db", nil
}

func validCheckpoint(ctx context.Context, path, key string) bool {
	name := filepath.Base(path)
	stamp, tag, found := strings.Cut(strings.TrimPrefix(name, "control-"), "-")
	if !found || len(tag) != sha256.Size*2+3 || !strings.HasSuffix(tag, ".db") {
		return false
	}
	if _, err := time.Parse(checkpointLayout, stamp); err != nil {
		return false
	}
	expected, err := checkpointName(ctx, path, stamp, key)
	return err == nil && hmac.Equal([]byte(name), []byte(expected))
}

const checkpointLockName = ".checkpoint.lock"

var errCheckpointBusy = errors.New("checkpoint directory is busy or its private lease has changed; retry without concurrent maintenance")

// Use an independent, permanent lock file in the output directory. The
// pathname must continue to name the locked file throughout publication and
// rotation; removing the marker on release could let a second writer open
// a different file and take an unrelated lock.
func lockCheckpointDirectory(dir string, directory os.FileInfo) (func() bool, func(), error) {
	path := filepath.Join(dir, checkpointLockName)
	if _, err := privatefile.StatRegular(path); errors.Is(err, os.ErrNotExist) {
		file, err := privatefile.CreateExclusive(path)
		if err != nil && !errors.Is(err, os.ErrExist) {
			return nil, nil, errCheckpointBusy
		}
		if file != nil && file.Close() != nil {
			return nil, nil, errCheckpointBusy
		}
	} else if err != nil {
		return nil, nil, errCheckpointBusy
	}
	file, err := storage.OpenPrivate(path)
	if err != nil {
		return nil, nil, errCheckpointBusy
	}
	if err := lockSiteFile(file, true); err != nil {
		_ = file.Close()
		return nil, nil, errCheckpointBusy
	}
	release := func() { unlockSiteFile(file); _ = file.Close() }
	owned, err := file.Stat()
	if err != nil {
		release()
		return nil, nil, errCheckpointBusy
	}
	guard := func() bool {
		current, err := privatefile.StatRegular(path)
		currentDir, dirErr := os.Stat(dir)
		return err == nil && os.SameFile(current, owned) && dirErr == nil && os.SameFile(currentDir, directory) && privatefile.CheckDirectory(dir) == nil
	}
	if !guard() {
		release()
		return nil, nil, errCheckpointBusy
	}
	return guard, release, nil
}

func checkpointFileUnchanged(path string, expected os.FileInfo) bool {
	current, err := privatefile.StatRegular(path)
	return err == nil && os.SameFile(current, expected) && current.Size() == expected.Size() && current.ModTime().Equal(expected.ModTime())
}

func createCheckpoint(ctx context.Context, cfg config.Config, dir string, keep int, record bool) (checkpointReport, error) {
	var result checkpointReport
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if err := privatefile.MkdirAll(dir); err != nil {
		return result, err
	}
	if err := privatefile.CheckDirectory(dir); err != nil {
		return result, err
	}
	stateInfo, err := os.Stat(cfg.StateDir)
	if err != nil {
		return result, err
	}
	dirInfo, err := os.Stat(dir)
	if err != nil || os.SameFile(stateInfo, dirInfo) {
		return result, errors.New("use a dedicated directory outside control state")
	}
	guard, release, err := lockCheckpointDirectory(dir, dirInfo)
	if err != nil {
		return result, err
	}
	defer release()
	stage, err := privatefile.MkdirTemp(dir, ".checkpoint-")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(stage)
	snapshot := filepath.Join(stage, "control.db")
	stamp := time.Now().UTC().Format(checkpointLayout)
	if err := snapshotControl(ctx, cfg, snapshot); err != nil {
		return result, err
	}
	result.Recovery, err = rehearseCheckpoint(ctx, snapshot, stage, cfg.AuditKey)
	if err != nil {
		return result, err
	}
	result.VerifiedAt = time.Now().UTC()
	result.Name, err = checkpointName(ctx, snapshot, stamp, cfg.AuditKey)
	if err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if !guard() {
		return result, errCheckpointBusy
	}
	verified, err := privatefile.StatRegular(snapshot)
	if err != nil {
		return result, err
	}
	published := filepath.Join(dir, result.Name)
	if err := privatefile.Publish(snapshot, published); err != nil {
		return result, err
	}
	// Remove only our staging link. The newly published checkpoint must be
	// independently readable before any previous verified copy is rotated.
	if err := os.Remove(snapshot); err != nil {
		return result, fmt.Errorf("checkpoint published but staging cleanup failed: %w", err)
	}
	if !guard() || !checkpointFileUnchanged(published, verified) {
		return result, errCheckpointBusy
	}
	if keep > 0 {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return result, err
		}
		// ReadDir sorts oldest first. Never rotate a newer file or one without
		// a matching MAC, including files from a different key generation.
		retained := 1
		for i := len(entries) - 1; i >= 0; i-- {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			entry := entries[i]
			name := entry.Name()
			if name >= result.Name || !strings.HasPrefix(name, "control-") || !strings.HasSuffix(name, ".db") || !entry.Type().IsRegular() {
				continue
			}
			path := filepath.Join(dir, name)
			original, statErr := privatefile.StatRegular(path)
			if statErr != nil || !validCheckpoint(ctx, path, cfg.AuditKey) || !checkpointFileUnchanged(path, original) {
				if err := ctx.Err(); err != nil {
					return result, err
				}
				result.Unverified++
				continue
			}
			if retained < keep {
				retained++
				continue
			}
			if !guard() {
				return result, errCheckpointBusy
			}
			if !checkpointFileUnchanged(path, original) {
				result.Unverified++
				continue
			}
			if err := os.Remove(path); err != nil {
				return result, fmt.Errorf("checkpoint published but rotation failed: %w", err)
			}
			result.Pruned++
		}
	}
	if !guard() {
		return result, errCheckpointBusy
	}
	if record {
		if err := backup.RecordRehearsal(cfg.StateDir, cfg.AuditKey, result.VerifiedAt); err != nil {
			return result, fmt.Errorf("checkpoint published but rehearsal status was not recorded: %w", err)
		}
	}
	return result, nil
}
