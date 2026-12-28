package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
	"golang.org/x/term"
)

var (
	errUpgradeTerminal = errors.New("升级向导需要本机交互终端，不能重定向输入或输出。自动化请使用 site-upgrade。")
	errUpgradeScope    = errors.New("原站未通过整站检查。请用原版 doctor 核对停机状态、账户、配置、队列、私有权限和数据库。只支持单节点、未配对的 22 版整站。请勿删除数据库附属文件。")
	errUpgradeCapacity = errors.New("无法确认可用空间。请检查备份、升级目标和系统临时目录的剩余空间，预留整站副本、归档及数据库写入余量。")
	errUpgradeReview   = errors.New("升级副本或归档未通过最终核对。请保持副本隔离，核对原站是否变化、权限、时钟、证据审批、队列和备份。")
)

type upgradeWizard struct {
	backupWizard
	dirs    []backupFolder
	target  string
	writing bool
}

func runUpgradeWizard(ctx context.Context, args []string, stdout io.Writer) error {
	var root string
	if len(args) == 1 && args[0] == "--help" {
		_, err := fmt.Fprintln(stdout, "sahara upgrade-wizard [--site ABS_DIR]\n仅在交互终端把停机的 22 版三角色站点迁移到新目录。保留原站和加密备份，不启动服务。")
		return err
	}
	if len(args) != 0 {
		if len(args) != 2 || args[0] != "--site" || !filepath.IsAbs(args[1]) {
			return errors.New("请使用 upgrade-wizard 或 upgrade-wizard --site 已有站点绝对路径。")
		}
		root = args[1]
	}
	return upgradeConsole(ctx, bufio.NewReader(os.Stdin), stdout, root)
}

// RunUpgradeWizardMenu keeps any input already buffered by the Windows menu.
func RunUpgradeWizardMenu(ctx context.Context, in *bufio.Reader, out io.Writer) error {
	return upgradeConsole(ctx, in, out, "")
}

func upgradeConsole(ctx context.Context, in *bufio.Reader, out io.Writer, root string) error {
	output, ok := out.(*os.File)
	if !ok || !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(output.Fd())) {
		return errUpgradeTerminal
	}
	w := upgradeWizard{backupWizard: backupWizard{ctx: ctx, in: in, out: out}}
	return w.run(root)
}

func (w *upgradeWizard) run(root string) error {
	err := w.chooseUpgrade(root)
	if errors.Is(err, errBackupCancel) {
		return w.say("已取消升级。没有创建备份、密钥或新站点。")
	}
	if err == nil {
		return nil
	}
	if w.ctx.Err() != nil {
		err = errors.New("升级已中断。请确认原站仍停机。")
	}
	if w.writing {
		return errors.Join(err, errors.New("请保护上面列出的路径中已生成的文件，不要补齐、覆盖或启动副本。用备份向导选 2 核验已有归档。排查后从原站重新进入升级向导，新一轮会另取名称。"))
	}
	return err
}

func (w *upgradeWizard) chooseUpgrade(root string) error {
	if err := w.say("Sahara · 本机整站升级  22 → 23\n请先停止三个角色、登录启动和所有写入任务，保留旧版程序，用旧版 doctor 检查原站。\n仅本机迁移，不替换原站、不切换默认目录、不启动服务。直接回车取消。"); err != nil {
		return err
	}
	if root == "" {
		choice, err := w.ask("1  默认个人站点\n2  指定已有站点\n请选择原站。")
		if err != nil {
			return err
		}
		switch choice {
		case "1":
			root, err = personalSitePath()
		case "2":
			root, err = w.path("输入含 site.json 的原站目录完整路径。")
		default:
			return errBackupChoice
		}
		if err != nil {
			return err
		}
	}
	var err error
	w.site, err = selectExistingSite(root)
	if err != nil {
		return err
	}
	if err = w.say("原站  %s\n正在检查版本、停机状态和归档范围…", w.site.root); err != nil {
		return err
	}
	if err = w.offlineUpgrade(nil); err != nil {
		return err
	}
	var logical int64
	for _, e := range w.before.Files {
		if e.Size < 0 || e.Size > math.MaxInt64-logical {
			return errUpgradeCapacity
		}
		logical += e.Size
	}
	if err = w.say("原站检查通过。控制库 22，整站 %d 个文件，共 %d 字节。\n请分别选择备份、密钥、升级后站点的存放目录。新站点会放在第三个目录内的全新子目录。", len(w.before.Files), logical); err != nil {
		return err
	}
	w.dirs, err = w.folders("Backups", "Keys", "Upgrades")
	if err != nil {
		return err
	}
	base := backupName()
	w.archive = filepath.Join(w.dirs[0].path, base+".tar.age")
	w.key = filepath.Join(w.dirs[1].path, base+".key")
	w.target = filepath.Join(w.dirs[2].path, base)
	if err = w.checkFolders(logical); err != nil {
		return err
	}
	if err = w.say("保留原站  %s\n22 版加密备份  %s\n独立新密钥  %s\n23 版新站  %s\n备份和密钥须分开保管。新站保留原身份与端口，SIEM 将换流。切换后新数据不会回写到旧站。", w.site.root, w.archive, w.key, w.target); err != nil {
		return err
	}
	if err = w.confirm("确认有整站权限、原站检查通过、服务和自启已停且上述位置无误，输入 UPGRADE 迁移。", "UPGRADE"); err != nil {
		return err
	}
	if err = w.say("正在复核停机状态和路径，请勿改动材料…"); err != nil {
		return err
	}
	if err = w.offlineUpgrade(func(src accessSite) error { return w.migrate(src, logical) }); err != nil {
		return err
	}
	return w.say("升级完成，本机已核范围一致。未启动、替换或切换站点。\n保留旧站  %s\n备份原件  %s\n独立密钥  %s\n新站目录  %s\n请独立保存备份时间和密文摘要。切换前必须复核外部授权、最新撤销和轮换、队列及 SIEM 换流。\n确认旧站自启已停，使用新版 doctor --site 检查新站。Windows 请选菜单 8 指定新站，勿用菜单 1 切换。\n请勿并行运行两个站点。新版写入后，回退前须另行备份并对账。", w.site.root, w.archive, w.key, w.target)
}

// Never wait for human input while holding locks. Repeat the complete
// source and placement checks after confirmation and before key creation.
func (w *upgradeWizard) offlineUpgrade(action func(accessSite) error) error {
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
	ports, err := reserveSite(w.site.site)
	if err != nil {
		return errBackupStopped
	}
	defer ports()
	if w.site.check() != nil {
		return errBackupChanged
	}
	m, err := inventorySite(w.ctx, w.site.root)
	if err != nil {
		return errUpgradeScope
	}
	if w.before != nil && !w.before.unchanged(m) {
		return errBackupChanged
	}
	if m.Schema == store.SchemaVersion {
		return errors.New("原站已是当前控制库版本，无需迁移。停机备份或核验请使用 backup-wizard。")
	}
	if m.Schema != previousSiteSchema || store.SchemaVersion != 23 {
		return errUpgradeScope
	}
	src := accessSite{root: w.site.root, manifest: m, dbPath: filepath.Join(w.site.root, "control", "control.db")}
	if src.hash("control/operators.db") != "" && !rollbackRegistry(filepath.Join(w.site.root, "control", "operators.db")) {
		return errUpgradeScope
	}
	src.cfg, err = w.site.site.roleConfig(w.site.root, "control")
	if err != nil || validateSnapshotSite(w.ctx, w.site.root, m) != nil {
		return errUpgradeScope
	}
	// A comparison through the restored audit head cannot establish
	// lineage when the old site has no audit checkpoint at all.
	db, err := snapshotDatabase(src.dbPath)
	if err != nil {
		return errUpgradeScope
	}
	var head bool
	err = db.QueryRowContext(w.ctx, "SELECT EXISTS(SELECT 1 FROM audit WHERE id>0)").Scan(&head)
	if db.Close() != nil || err != nil || !head {
		return errors.New("无法确认原站审计历史。请保留原站，使用原版工具独立核验后再试。")
	}
	if action == nil {
		w.before = &m
		return nil
	}
	return action(src)
}

func (w *upgradeWizard) checkFolders(logical int64) error {
	if !separateBackupPaths(w.site.root, w.dirs[0].path, w.dirs[1].path, w.dirs[2].path) {
		return errBackupLocation
	}
	tmp, err := selfTestParent(os.TempDir())
	if err != nil || !retentionSpace(tmp, logical, 64<<20) {
		return errUpgradeCapacity
	}
	for i, d := range w.dirs {
		if err := d.check(w.ctx); err != nil {
			return err
		}
		if snapshotUnder(d.path, tmp) {
			return errBackupLocation
		}
		parent := d.path
		if d.create {
			parent = filepath.Dir(parent)
		}
		if i == 1 && !retentionSpace(parent, 44, 0) || i != 1 && !retentionSpace(parent, logical, 64<<20) {
			return errUpgradeCapacity
		}
	}
	for _, p := range []string{w.archive, w.key, w.target} {
		if privateDirLocation(p) != "" {
			return errBackupLocation
		}
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			return errBackupChanged
		}
	}
	return nil
}

func (w *upgradeWizard) migrate(src accessSite, logical int64) error {
	if err := w.checkFolders(logical); err != nil {
		return err
	}
	w.writing = true
	for i, d := range w.dirs {
		prepared, err := d.prepared(w.ctx)
		if err != nil {
			return err
		}
		w.dirs[i] = prepared
	}
	for _, p := range []string{w.archive, w.key, w.target} {
		if canonical, err := snapshotPath(p, true); err != nil || canonical != p && !(runtime.GOOS == "windows" && strings.EqualFold(canonical, p)) {
			return errBackupLocation
		}
	}
	if !src.unchanged(w.ctx) {
		return errBackupChanged
	}
	if err := w.say("正在生成独立密钥、加密备份并迁移到新站，过程可能需要几分钟…"); err != nil {
		return err
	}
	if err := w.checkFolders(logical); err != nil {
		return err
	}
	if runSiteSnapshot(w.ctx, []string{"keygen", "--key", w.key}, io.Discard, io.Discard) != nil {
		return errors.New("未能确认密钥生成。请检查密钥目录权限和名称冲突。")
	}
	key, err := readRetentionInput(w.ctx, w.key, 44)
	if err != nil {
		return errBackupVerify
	}
	pass, err := snapshotPassphrase(w.key)
	if err != nil {
		return errBackupVerify
	}
	if checkBackupFolders(w.ctx, w.dirs...) != nil || !key.unchanged(w.ctx) {
		return errBackupChanged
	}
	created, err := upgradeStoppedSite(w.ctx, w.site.root, w.target, w.archive, pass, w.before)
	if err != nil {
		if errors.Is(err, errSnapshotChanged) {
			return errBackupChanged
		}
		if created.Schema == previousSiteSchema {
			return errors.New("原站已留存加密备份，但新版站点未能完成迁移。请检查目标权限、可用空间和文件系统硬链接支持。")
		}
		return errors.New("未能确认完整备份。请检查权限、空间、归档范围和原站状态。")
	}
	if checkBackupFolders(w.ctx, w.dirs...) != nil || !key.unchanged(w.ctx) {
		return errBackupChanged
	}
	if err = w.say("已写入升级副本。正在独立核验归档、新站和迁移前后的本机授权…"); err != nil {
		return err
	}
	release, err := holdAccessLease(w.target)
	if err != nil {
		return errUpgradeReview
	}
	defer release()
	// Bind the independently rebuilt archive to the *entire* old-site
	// manifest that produced the upgraded installation, not just its date.
	if !w.tempOK() {
		return errBackupTemp
	}
	archive, err := readRetentionInput(w.ctx, w.archive, math.MaxInt64)
	if err != nil || !key.unchanged(w.ctx) {
		return errBackupChanged
	}
	verified := checkedBackup{key: key, archive: archive, folders: w.dirs[:2]}
	checked, err := checkSiteSnapshot(w.ctx, w.archive, "", pass)
	if err != nil {
		return errBackupVerify
	}
	if !checked.equal(created) || !checked.Created.Equal(created.Created) || !verified.unchanged(w.ctx) {
		return errBackupChanged
	}
	if err := checkBackupFolders(w.ctx, w.dirs...); err != nil {
		return err
	}
	if err = w.reviewUpgrade(src, verified); err != nil {
		return err
	}
	if checkBackupFolders(w.ctx, w.dirs...) != nil || !verified.unchanged(w.ctx) {
		return errBackupChanged
	}
	return w.say("22 版归档独立核验通过  %s\n密文 SHA-256\n%s", checked.Created.UTC().Format(time.RFC3339Nano), archive.hash)
}
