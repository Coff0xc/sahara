package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/updates"
)

const wizardInstallStaging = ".sahara.installing"

// Only fixed messages may be shown in the local browser. An underlying OS
// error can contain a source directory or sensitive details of a profile.
var (
	errWizardInstallUsage     = errors.New("请单独使用 wizard --install-dir NEW_ABS_DIR --program-sha256 HEX，不能同时指定站点。请从独立可信来源取得当前程序的 SHA-256。")
	errWizardInstallPath      = errors.New("请在自己管理的本机目录下指定全新子目录的绝对路径。避开程序、站点、数据、系统目录及链接。")
	errWizardInstallParent    = errors.New("上级目录不存在、权限不足或已变化。请使用已有的个人目录，检查权限并避开链接、共享卷和受管数据。")
	errWizardInstallExists    = errors.New("安装目标已存在或不可确认。请保留原内容，另选一个尚不存在的目录。")
	errWizardInstallPin       = errors.New("当前程序无法核验或与独立批准的 SHA-256 不符。请先核实来源、平台和程序文件摘要。")
	errWizardInstallPolicy    = errors.New("无法确认系统允许复制此程序或在目标卷运行。请按设备策略核实来源标记和本地卷权限。")
	errWizardInstallSpace     = errors.New("无法确认磁盘空间足够。请至少预留程序大小加 1 MiB。")
	errWizardInstallCancelled = errors.New("已取消安装，本次未创建目录。")
	errWizardInstallPartial   = errors.New("安装未完成。已保留本次新目录，可能包含临时文件或未完成复核的程序。请勿运行其中的文件，检查权限及磁盘空间后另选新目录重试。")
)

// The CLI always supplies os.Executable(), never a source entered by the
// operator. Keep the identities from the first check across the whole wizard.
type wizardInstall struct {
	dir, source, digest string
	parent, image       os.FileInfo
}

func wizardProgramName() string {
	return filepath.Base(portableProgram(runtime.GOOS == "windows"))
}

func prepareWizardInstall(ctx context.Context, dir, source, pin string) (*wizardInstall, error) {
	if len(pin) != 2*sha256.Size {
		return nil, errWizardInstallUsage
	}
	if _, err := hex.DecodeString(pin); err != nil {
		return nil, errWizardInstallUsage
	}
	if privateDirLocation(dir) != "" || strings.ContainsFunc(dir, func(r rune) bool {
		return unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
	}) || strings.EqualFold(filepath.Ext(dir), ".db") || snapshotUnder(filepath.Dir(source), dir) {
		return nil, errWizardInstallPath
	}
	// An absent parent of the default site must not become a program
	// directory either. Otherwise the first personal launch would nest data.
	if personal, err := personalSitePath(); err == nil && snapshotUnder(dir, personal) {
		return nil, errWizardInstallPath
	}
	if !filepath.IsAbs(source) || !localSelfTestVolume(source) || !privateDirVolume(filepath.Dir(source)) {
		return nil, errWizardInstallPin
	}
	info, err := os.Lstat(source)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > updates.MaxBinaryBytes {
		return nil, errWizardInstallPin
	}
	parent, reason := inspectPrivateDirChain(filepath.Dir(dir), true)
	if reason != "" {
		return nil, errWizardInstallParent
	}
	p := &wizardInstall{dir: dir, source: source, digest: strings.ToLower(pin), parent: parent, image: info}
	if err := p.inspect(ctx); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *wizardInstall) parentOK() bool {
	current, reason := inspectPrivateDirChain(filepath.Dir(p.dir), true)
	if reason != "" || !os.SameFile(current, p.parent) {
		return false
	}
	// A role directory can contain configuration before it has a database.
	for dir := filepath.Dir(p.dir); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".env")); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

func (p *wizardInstall) inspect(ctx context.Context) error {
	if ctx.Err() != nil {
		return errWizardInstallCancelled
	}
	if !p.parentOK() {
		return errWizardInstallParent
	}
	if _, err := os.Lstat(p.dir); !errors.Is(err, os.ErrNotExist) {
		return errWizardInstallExists
	}
	if free, err := storage.Available(filepath.Dir(p.dir)); err != nil || free < p.image.Size()+(1<<20) {
		return errWizardInstallSpace
	}
	if !wizardCopyAllowed(p.source, filepath.Dir(p.dir)) {
		return errWizardInstallPolicy
	}
	return p.copyImage(ctx, io.Discard)
}

func (p *wizardInstall) sourceOK() bool {
	info, err := os.Lstat(p.source)
	if err != nil || !info.Mode().IsRegular() || info.Size() != p.image.Size() ||
		!info.ModTime().Equal(p.image.ModTime()) || !os.SameFile(p.image, info) || privateDirRedirected(p.source) {
		return false
	}
	resolved, err := filepath.EvalSymlinks(p.source)
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(resolved, p.source)
	}
	return resolved == p.source
}

func (p *wizardInstall) copyImage(ctx context.Context, out io.Writer) error {
	if !p.sourceOK() {
		return errWizardInstallPin
	}
	src, err := os.Open(p.source)
	if err != nil {
		return errWizardInstallPin
	}
	defer src.Close()
	if actual, err := src.Stat(); err != nil || !os.SameFile(actual, p.image) {
		return errWizardInstallPin
	}
	sum, err := copySiteBytes(ctx, out, src, p.image.Size())
	if ctx.Err() != nil {
		return errWizardInstallCancelled
	}
	if err != nil || sum != p.digest || !p.sourceOK() {
		return errWizardInstallPin
	}
	return nil
}

func (p *wizardInstall) install(ctx context.Context) error {
	if err := p.inspect(ctx); err != nil {
		return err
	}
	parent, err := os.OpenRoot(filepath.Dir(p.dir))
	if err != nil {
		return errWizardInstallParent
	}
	defer parent.Close()
	if id, err := parent.Stat("."); err != nil || !os.SameFile(id, p.parent) || !p.parentOK() {
		return errWizardInstallParent
	}
	if ctx.Err() != nil {
		return errWizardInstallCancelled
	}
	// The exclusive mkdir decides races across independent wizard processes.
	// After this point nothing is rolled back or reused on a retry.
	if err := makePrivateDir(parent, p.dir); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errWizardInstallExists
		}
		return errWizardInstallParent
	}
	dir, err := parent.OpenRoot(filepath.Base(p.dir))
	if err != nil {
		return errWizardInstallPartial
	}
	defer dir.Close()
	if !p.directoryOK(dir, "") || syncUpdateDir(filepath.Dir(p.dir)) != nil || ctx.Err() != nil {
		return errWizardInstallPartial
	}
	// The protected directory passes its private ACL to the new file on Windows.
	stage, err := dir.OpenFile(wizardInstallStaging, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return errWizardInstallPartial
	}
	id, statErr := stage.Stat()
	if statErr != nil || !p.samePrivateFile(dir, wizardInstallStaging, id) || p.copyImage(ctx, stage) != nil || stage.Sync() != nil {
		_ = stage.Close()
		return errWizardInstallPartial
	}
	if stage.Close() != nil {
		return errWizardInstallPartial
	}
	return p.publish(ctx, dir, id)
}

// Check for other writers without listing or reading arbitrary user data.
func (p *wizardInstall) directoryOK(dir *os.Root, only string) bool {
	id, err := dir.Stat(".")
	actual, reason := inspectPrivateDirChain(p.dir, false)
	if err != nil || reason != "" || !os.SameFile(actual, id) || !p.parentOK() {
		return false
	}
	handle, err := dir.Open(".")
	if err != nil {
		return false
	}
	defer handle.Close()
	entries, err := handle.ReadDir(2)
	if only == "" {
		return errors.Is(err, io.EOF) && len(entries) == 0
	}
	return err == nil && len(entries) == 1 && entries[0].Name() == only
}

func (p *wizardInstall) samePrivateFile(dir *os.Root, name string, pinned os.FileInfo) bool {
	actual, err := dir.Lstat(name)
	if err != nil || !actual.Mode().IsRegular() || !os.SameFile(pinned, actual) {
		return false
	}
	priv, err := privatefile.StatRegular(filepath.Join(p.dir, name))
	return err == nil && os.SameFile(priv, pinned)
}

func (p *wizardInstall) publish(ctx context.Context, dir *os.Root, id os.FileInfo) error {
	if !p.directoryOK(dir, wizardInstallStaging) || !p.samePrivateFile(dir, wizardInstallStaging, id) {
		return errWizardInstallPartial
	}
	// Read back the staged bytes, independently of the streaming copy hash.
	path := filepath.Join(p.dir, wizardInstallStaging)
	var check restartPolicy
	if check.verifyProgram(ctx, path) != nil || !os.SameFile(check.program, id) || check.program.Size() != p.image.Size() ||
		check.programHash != p.digest || !p.sourceOK() || !wizardCopyAllowed(p.source, p.dir) ||
		!p.directoryOK(dir, wizardInstallStaging) || !p.samePrivateFile(dir, wizardInstallStaging, id) || ctx.Err() != nil {
		return errWizardInstallPartial
	}
	name := wizardProgramName()
	// A hard link publishes without overwriting any name created concurrently.
	// Finish checking this committed file even if the browser has disconnected.
	if dir.Link(wizardInstallStaging, name) != nil || !p.samePrivateFile(dir, name, id) ||
		!p.samePrivateFile(dir, wizardInstallStaging, id) || dir.Remove(wizardInstallStaging) != nil {
		return errWizardInstallPartial
	}
	if runtime.GOOS != "windows" {
		file, err := dir.Open(name)
		if err != nil {
			return errWizardInstallPartial
		}
		if info, err := file.Stat(); err != nil || !os.SameFile(info, id) || file.Chmod(0700) != nil || file.Sync() != nil {
			_ = file.Close()
			return errWizardInstallPartial
		}
		if file.Close() != nil {
			return errWizardInstallPartial
		}
	}
	if syncUpdateDir(p.dir) != nil || !p.samePrivateFile(dir, name, id) ||
		check.verifyProgram(context.WithoutCancel(ctx), filepath.Join(p.dir, name)) != nil ||
		!p.directoryOK(dir, name) || !p.samePrivateFile(dir, name, id) {
		return errWizardInstallPartial
	}
	return nil
}
