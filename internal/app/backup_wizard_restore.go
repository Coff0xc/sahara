package app

import (
	"context"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

type backupFolder struct {
	path   string
	info   os.FileInfo
	create bool
}

// Capture an existing target or, for one missing component, its parent.
// Recheck identity after the human has reviewed the proposed locations.
func planBackupFolder(path string) (backupFolder, error) {
	var folder backupFolder
	if code := privateDirLocation(path); code != "" {
		return folder, errors.New(privateDirHints[code])
	}
	info, code := inspectPrivateDirChain(path, false)
	create := code == "missing"
	selected := path
	if create {
		selected = filepath.Dir(path)
		info, code = inspectPrivateDirChain(selected, true)
	}
	if code != "" {
		return folder, errors.New(privateDirHints[code])
	}
	// Windows may defer loading the identity of an Lstat result until
	// SameFile. Capture the original directory from a handle at planning time.
	opened, err := os.Open(selected)
	if err != nil {
		return folder, errBackupLocation
	}
	pinned, err := opened.Stat()
	if closeErr := opened.Close(); err != nil || closeErr != nil || !pinned.IsDir() || !os.SameFile(info, pinned) {
		return folder, errBackupChanged
	}
	return backupFolder{path: path, info: pinned, create: create}, nil
}

func (f backupFolder) check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	now, err := planBackupFolder(f.path)
	if err != nil || now.create != f.create || !os.SameFile(now.info, f.info) {
		return errBackupChanged
	}
	return ctx.Err()
}

func (f backupFolder) prepare(ctx context.Context) error {
	_, err := f.prepared(ctx)
	return err
}

func (f backupFolder) prepared(ctx context.Context) (backupFolder, error) {
	if err := f.check(ctx); err != nil {
		return backupFolder{}, err
	}
	if !f.create {
		return f, nil
	}
	parent, name := filepath.Dir(f.path), filepath.Base(f.path)
	root, err := os.OpenRoot(parent)
	if err != nil {
		return backupFolder{}, errBackupChanged
	}
	defer root.Close()
	if current, err := root.Stat("."); err != nil || !os.SameFile(current, f.info) {
		return backupFolder{}, errBackupChanged
	}
	if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		return backupFolder{}, errBackupChanged
	}
	if free, err := storage.Available(parent); err != nil || free == 0 {
		return backupFolder{}, errBackupLocation
	}
	if err := ctx.Err(); err != nil {
		return backupFolder{}, err
	}
	if err := makePrivateDir(root, f.path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return backupFolder{}, errBackupChanged
		}
		return backupFolder{}, errBackupLocation
	}
	// The exclusive create succeeded. Retain the new directory even if a
	// later check fails, and carry its identity through the remaining work.
	created, err := root.Open(name)
	if err != nil {
		return backupFolder{}, errBackupChanged
	}
	defer created.Close()
	info, err := created.Stat()
	verified, verifyErr := planBackupFolder(f.path)
	parentInfo, parentReason := inspectPrivateDirChain(parent, true)
	if err != nil || verifyErr != nil || verified.create || !os.SameFile(info, verified.info) || parentReason != "" || !os.SameFile(parentInfo, f.info) {
		return backupFolder{}, errBackupChanged
	}
	if _, err := created.ReadDir(1); !errors.Is(err, io.EOF) {
		return backupFolder{}, errBackupChanged
	}
	if free, err := storage.Available(f.path); err != nil || free == 0 {
		return backupFolder{}, errBackupLocation
	}
	return verified, ctx.Err()
}

func checkBackupFolders(ctx context.Context, folders ...backupFolder) error {
	for _, folder := range folders {
		if err := folder.check(ctx); err != nil {
			return err
		}
	}
	return nil
}

func separateBackupPaths(paths ...string) bool {
	for i, a := range paths {
		if a == "" {
			continue
		}
		for _, b := range paths[:i] {
			if b == "" {
				continue
			}
			if snapshotUnder(a, b) || snapshotUnder(b, a) || strings.EqualFold(a, b) {
				return false
			}
			left, leftErr := os.Lstat(a)
			right, rightErr := os.Lstat(b)
			if leftErr == nil && rightErr == nil && os.SameFile(left, right) {
				return false
			}
		}
	}
	return true
}

func (w *backupWizard) tempOK() bool {
	dir, err := selfTestParent(os.TempDir())
	if err != nil || !privateDirVolume(dir) || !separateUpdateRoot(filepath.Join(dir, "temporary")) || w.site.root != "" && snapshotUnder(w.site.root, dir) {
		return false
	}
	for _, name := range []string{w.archive, w.key} {
		if name != "" && snapshotUnder(filepath.Dir(name), dir) {
			return false
		}
	}
	return true
}

// Use exactly the same stop lease order and port checks as strict access
// reconciliation. Never leave a service or a lock running at a prompt.
func (w *backupWizard) offline(action func() error) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	if !w.tempOK() {
		return errBackupTemp
	}
	if w.site.check() != nil {
		return errBackupChanged
	}
	release, err := holdAccessLease(w.site.root)
	if err != nil {
		return errBackupStopped
	}
	defer release()
	closePorts, err := reserveSite(w.site.site)
	if err != nil {
		return errBackupStopped
	}
	defer closePorts()
	if w.site.check() != nil {
		return errBackupChanged
	}
	m, err := inventorySite(w.ctx, w.site.root)
	if err != nil || m.Schema != store.SchemaVersion || validateSnapshotSite(w.ctx, w.site.root, m) != nil {
		return errors.New("当前站点不符合整站快照范围。请用 doctor 做停机检查，并核对版本、私有文件和注册节点。旧库 22 请按升级手册处理。")
	}
	if w.before != nil && !w.before.unchanged(m) {
		return errBackupChanged
	}
	w.before = &m
	if action != nil {
		return action()
	}
	return nil
}

type checkedBackup struct {
	manifest     siteManifest
	archive, key retentionInput
	folders      []backupFolder
}

func (b checkedBackup) unchanged(ctx context.Context) bool {
	return ctx.Err() == nil && checkBackupFolders(ctx, b.folders...) == nil && b.key.unchanged(ctx) && b.archive.unchanged(ctx) && checkBackupFolders(ctx, b.folders...) == nil
}

func (b checkedBackup) matches(m siteManifest) bool {
	return b.manifest.equal(m) && b.manifest.Created.Equal(m.Created)
}

func (w *backupWizard) verify() (checkedBackup, error) {
	var files checkedBackup
	if !w.tempOK() {
		return files, errBackupTemp
	}
	if !strings.HasSuffix(w.archive, ".tar.age") || !strings.HasSuffix(w.key, ".key") ||
		!separateBackupPaths(w.site.root, filepath.Dir(w.archive), filepath.Dir(w.key)) {
		return files, errBackupLocation
	}
	for _, name := range []string{w.archive, w.key} {
		dir, err := planBackupFolder(filepath.Dir(name))
		if err != nil || dir.create || privateDirLocation(name) != "" {
			return files, errBackupLocation
		}
		files.folders = append(files.folders, dir)
	}
	if err := w.say("在独立临时目录解密和检验备份，请稍候…"); err != nil {
		return files, err
	}
	if checkBackupFolders(w.ctx, files.folders...) != nil {
		return files, errBackupVerify
	}
	var err error
	files.key, err = readRetentionInput(w.ctx, w.key, 44)
	if err != nil || files.key.info.Size() != 44 {
		return files, errBackupVerify
	}
	files.archive, err = readRetentionInput(w.ctx, w.archive, math.MaxInt64)
	if err != nil {
		return files, errBackupVerify
	}
	pass, err := snapshotPassphrase(w.key)
	if err != nil {
		return files, errBackupVerify
	}
	files.manifest, err = checkSiteSnapshot(w.ctx, w.archive, "", pass)
	if err != nil || !files.unchanged(w.ctx) {
		return files, errBackupVerify
	}
	m := files.manifest
	var size int64
	for _, file := range m.Files {
		if file.Size < 0 || file.Size > math.MaxInt64-size {
			return files, errBackupVerify
		}
		size += file.Size
	}
	err = w.say("归档核验通过  %s\n控制库 %d，文件 %d 个，共 %d 字节\n密文 SHA-256\n%s", m.Created.UTC().Format(time.RFC3339), m.Schema, len(m.Files), size, files.archive.hash)
	return files, err
}

func (w *backupWizard) restore(input checkedBackup) error {
	if input.manifest.Schema != store.SchemaVersion {
		return errors.New("旧版归档已核验。请按对应版本的恢复手册处理，当前向导仅试恢复本版本。")
	}
	dirs, err := w.folders("Copies")
	if err != nil {
		return err
	}
	folder := dirs[0]
	if !separateBackupPaths(w.site.root, folder.path, filepath.Dir(w.archive), filepath.Dir(w.key)) {
		return errBackupLocation
	}
	if tmp, err := selfTestParent(os.TempDir()); err != nil || snapshotUnder(folder.path, tmp) {
		return errBackupLocation
	}
	target := filepath.Join(folder.path, backupName())
	if err := w.say("当前参照  %s\n新隔离副本  %s\n备份后撤销的访问可能重新生效。须有整站恢复权限，且参照站点确为最新。\n请核对独立记录中的备份时间与摘要。无法确认请直接回车退出。", w.site.root, target); err != nil {
		return err
	}
	if err := w.confirm("确认接受副本内身份回退风险，输入 RESTORE 试恢复。", "RESTORE"); err != nil {
		return err
	}
	restoreStart := time.Now()
	if err := w.installCheckedCopy(input, &folder, target); err != nil {
		return err
	}

	if err := w.say("已写入隔离副本（预检及写入 / Restore preflight and write %d ms），正在执行停机检查和严格授权核对…", time.Since(restoreStart).Milliseconds()); err != nil {
		return err
	}
	if folder.check(w.ctx) != nil || w.site.check() != nil || runDoctor(w.ctx, []string{"--site", target, "--json"}, io.Discard, io.Discard) != nil ||
		!input.unchanged(w.ctx) {
		return errBackupAccess
	}
	err = runSiteAccessCheck(w.ctx, []string{"--current", w.site.root, "--restored", target, "--archive", w.archive, "--key", w.key, "--strict"}, w.out, io.Discard)
	verified := err == nil && input.unchanged(w.ctx) && folder.check(w.ctx) == nil
	if err := w.say("从确认恢复到停机及差异核对 / Restore through offline verification %d ms", time.Since(restoreStart).Milliseconds()); err != nil {
		return err
	}
	if !verified {
		return errBackupAccess
	}
	return w.say("试恢复完成，已核范围一致。未启动、替换或切换站点。\n仍须独立确认最新授权、待发队列和 SIEM 换流。请勿同时运行两份站点。")
}

func (w *backupWizard) installCheckedCopy(input checkedBackup, folder *backupFolder, target string) error {
	if w.site.check() != nil || !w.tempOK() || !input.unchanged(w.ctx) {
		return errBackupChanged
	}
	release, err := holdAccessLease(w.site.root)
	if err != nil {
		return errBackupStopped
	}
	defer release()
	// Check lineage, audit prefix and current access against an independent
	// temporary restore before creating any persistent copy. Keep the source
	// lease through publication. Restore itself reserves the same ports.
	ports, err := reserveSite(w.site.site)
	if err != nil {
		return errBackupStopped
	}
	if w.site.check() != nil {
		ports()
		return errBackupChanged
	}
	current, err := loadAccessSite(w.ctx, w.site.root, true)
	if err != nil || !w.before.unchanged(current.manifest) {
		ports()
		return errBackupChanged
	}
	params := accessInput{archive: w.archive, key: w.key}
	now := time.Now().UTC()
	preflight := params.withArchive(w.ctx, now, []string{w.site.root}, func(a accessArchive) accessReport {
		if a.digest != input.archive.hash || !a.matchesCurrent(w.ctx, current) {
			return unknownAccessReport(now, "lineage_mismatch")
		}
		return compareAccessState(w.ctx, current, a.site, now, a.created)
	})
	ports()
	if preflight.Status != "matched" {
		_ = preflight.write(w.out)
		return errBackupAccess
	}
	if !current.unchanged(w.ctx) || !input.unchanged(w.ctx) {
		return errBackupChanged
	}
	prepared, err := folder.prepared(w.ctx)
	if err != nil {
		return err
	}
	*folder = prepared
	if folder.check(w.ctx) != nil || !input.unchanged(w.ctx) {
		return errBackupChanged
	}
	r, err := w.snapshot("restore", "--input", w.archive, "--key", w.key, "--restore-to", target, "--accept-identity-rollback")
	if err != nil || !r.StreamRenewed || !r.IdentityRollback || r.Schema != store.SchemaVersion || !r.Created.Equal(input.manifest.Created) ||
		!current.unchanged(w.ctx) || !input.unchanged(w.ctx) || folder.check(w.ctx) != nil {
		return errors.New("试恢复未能完成。保持隔离，勿启动或手工补齐残留目录。请核对权限、空间、端口及原始材料。")
	}
	return nil
}
