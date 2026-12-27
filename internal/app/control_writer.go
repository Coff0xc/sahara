package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

var (
	errWriterUpgrade = errors.New("standalone control schema 22 cannot start in place. 请停止全部写入。独立未配对中心请先预检 control-upgrade 并迁移到新目录。旧配对中心请用原版主库备份 restore 到空目录，再执行 control-recovery-verify")
	errWriterLegacy  = errors.New("control schema is incompatible. 请用匹配版本取得一致主库备份，按 recovery-operations 说明 restore 到空目录后执行 control-recovery-verify。不要原地改写版本")
	errWriterUnknown = errors.New("cannot confirm control schema. 请停止写入，保留数据库及 WAL、SHM 等附属文件，检查私有权限并用匹配版本核验后重试")
	errWriterWAL     = errors.New("cannot confirm control schema with WAL. 请保留主库和全部附属日志，停止其他写入，使用匹配的原程序核对、备份或恢复后重试。不要手动删除日志")
)

// HoldGatewayControl protects both gateway executables. Acquire the managed
// leases first and the optional standalone profile second, in the same
// order as serve control. Keep them until after the SQLite writer closes.
func HoldGatewayControl(ctx context.Context, state string) (func(), error) {
	release, err := holdStandaloneServeAccess(state)
	if err != nil {
		return nil, err
	}
	dir, managed, err := controlWriterDirectory(state)
	if err != nil {
		release()
		return nil, err
	}
	// A managed control process holds its role profile exclusively for
	// identity checks. The shared site manifest already fences maintenance.
	done := release
	if !managed {
		profile, err := controlProfileLease(dir, false)
		if err != nil {
			release()
			return nil, err
		}
		done = func() { profile(); release() }
	}
	if err := checkControlWriterDirectory(ctx, dir, managed); err != nil {
		done()
		return nil, err
	}
	return done, nil
}

func checkWriterSchema(ctx context.Context, state string) error {
	dir, managed, err := controlWriterDirectory(state)
	if err != nil {
		return err
	}
	return checkControlWriterDirectory(ctx, dir, managed)
}

func controlWriterDirectory(state string) (string, bool, error) {
	dir, err := filepath.Abs(state)
	if err != nil {
		return "", false, errWriterUnknown
	}
	if actual, err := filepath.EvalSymlinks(dir); err == nil {
		dir = actual
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", false, errWriterUnknown
	}
	if _, err := os.Lstat(filepath.Join(dir, "site.json")); !errors.Is(err, os.ErrNotExist) {
		return "", false, errors.New("managed site root cannot be used as standalone control state. 请为控制中心指定 --site，旧站点用 site-upgrade 升级")
	}
	switch strings.ToLower(filepath.Base(dir)) {
	case "control", "sensor", "terminal":
		parent := filepath.Dir(dir)
		if _, err := os.Lstat(filepath.Join(parent, "site.json")); !errors.Is(err, os.ErrNotExist) {
			if err != nil || !strings.EqualFold(filepath.Base(dir), "control") {
				return "", false, errWriterUnknown
			}
			if err := requireSiteActive(parent); err != nil {
				return "", false, err
			}
			return dir, true, nil
		}
	}
	return dir, false, nil
}

func checkControlWriterDirectory(ctx context.Context, dir string, managed bool) error {
	path := filepath.Join(dir, "control.db")
	info, err := privatefile.StatRegular(path)
	if !managed && errors.Is(err, os.ErrNotExist) {
		if !standaloneQuiet(path) {
			return errWriterWAL
		}
		// First launch. EnsureStateDatabase still enforces exclusive creation,
		// private permissions and absence of orphaned SQLite companions.
		return ctx.Err()
	}
	if err != nil || privatefile.CheckDatabase(path) != nil {
		return errWriterUnknown
	}
	if _, err := os.Lstat(path + "-journal"); !errors.Is(err, os.ErrNotExist) {
		return errWriterWAL
	}
	wal, err := privatefile.StatRegular(path + "-wal")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return errWriterWAL
	}
	if _, err := privatefile.StatRegular(path + "-shm"); !errors.Is(err, os.ErrNotExist) && (err != nil || wal == nil) {
		return errWriterWAL
	}
	if !managed && info.Size() == 0 && wal == nil {
		return ctx.Err()
	}
	// Read the baseline without creating or rebuilding the source SHM.
	version, err := controlBaseVersion(ctx, path)
	if err != nil {
		return errWriterUnknown
	}
	if !managed && version == 0 && wal != nil && wal.Size() > 0 {
		// A new standalone center can have committed its entire first
		// initialization solely to WAL. Only SQLite replay on an isolated
		// bounded copy may promote such an indeterminate main-file header.
		version, err = firstControlVersion(ctx, path, info, wal)
		if err != nil {
			return errWriterWAL
		}
	} else if version == store.SchemaVersion && wal != nil {
		// A completed checkpoint can leave earlier initialization frames
		// in the WAL. Let SQLite resolve the committed version under its own
		// read lock. Only an already-current baseline takes this live path.
		db, err := openVerificationDatabase(path)
		if err != nil {
			return errWriterWAL
		}
		err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version)
		if errors.Join(err, db.Close()) != nil || version != store.SchemaVersion {
			return errWriterWAL
		}
	}
	if managed {
		return managedVersionError(version)
	}
	switch {
	case version == store.SchemaVersion:
		return ctx.Err()
	case version == previousSiteSchema && store.SchemaVersion == 23:
		return errWriterUpgrade
	case version > 0 && version < store.SchemaVersion:
		return errWriterLegacy
	default:
		return errWriterUnknown
	}
}

func firstControlVersion(ctx context.Context, path string, main, wal os.FileInfo) (version int, err error) {
	const limit = 64 << 20
	if main.Size() <= 0 || wal.Size() > limit || main.Size() > limit-wal.Size() {
		return 0, errWriterWAL
	}
	dir := filepath.Dir(path)
	temp, err := selfTestParent(os.TempDir())
	if err != nil || snapshotUnder(dir, temp) {
		return 0, errWriterWAL
	}
	free, err := storage.Available(temp)
	if err != nil || free < main.Size()+2*wal.Size()+(64<<20) {
		return 0, errWriterWAL
	}
	stage, err := privatefile.MkdirTemp(temp, "sahara-first-schema-")
	if err != nil {
		return 0, errWriterWAL
	}
	defer func() {
		if os.RemoveAll(stage) != nil {
			err = errWriterWAL
		}
	}()
	var inputs []retentionInput
	for i, p := range []string{path, path + "-wal"} {
		initial := []os.FileInfo{main, wal}[i]
		input, err := readRetentionInput(ctx, p, initial.Size())
		if err != nil || !os.SameFile(input.info, initial) || input.info.Size() != initial.Size() || !input.info.ModTime().Equal(initial.ModTime()) {
			return 0, errWriterWAL
		}
		inputs = append(inputs, input)
		entry := siteEntry{Name: filepath.Base(p), Size: input.info.Size(), Hash: input.hash}
		if copyRecoveryInput(ctx, dir, stage, entry) != nil {
			return 0, errWriterWAL
		}
	}
	copyPath := filepath.Join(stage, "control.db")
	frames, err := inspectSiteWAL(ctx, copyPath+"-wal")
	if err != nil || applySiteWAL(ctx, stage, siteWAL{name: "control.db", frames: frames}) != nil {
		return 0, errWriterWAL
	}
	version, err = controlBaseVersion(ctx, copyPath)
	if err != nil || !inputs[0].unchanged(ctx) || !inputs[1].unchanged(ctx) {
		return 0, errWriterWAL
	}
	return version, nil
}
