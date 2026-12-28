package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
	"golang.org/x/term"
)

var (
	errBackupTerminal = errors.New("备份向导需要交互终端，不能重定向输入或输出。自动化请使用 site-snapshot。")
	errBackupChoice   = errors.New("选项无效，已停止。请重新进入向导并按提示输入。")
	errBackupCancel   = errors.New("已取消。")
	errBackupStopped  = errors.New("无法确认当前站点已正常停机。请停止三个角色、登录启动和维护任务，先用 doctor 检查版本及站点状态。")
	errBackupTemp     = errors.New("系统临时目录不适合独立核验。请使用站点之外可写的本机临时目录，并预留整站恢复空间。")
	errBackupLocation = errors.New("请使用站点和程序之外不同的本机私有目录，路径须完整且互不包含。可用 private-dir check 核对权限。")
	errBackupChanged  = errors.New("材料或目录已变化。请停止其他写入，保留已有材料，重新核对后再试。")
	errBackupVerify   = errors.New("无法核验备份。请核对对应的归档与密钥、版本、临时目录和剩余空间。不要使用未核验副本。")
	errBackupAccess   = errors.New("未能确认恢复前后的授权一致。请保持隔离，核对原站、审计历史及最新撤销记录，不要启动副本。")
)

type backupWizard struct {
	ctx          context.Context
	in           *bufio.Reader
	out          io.Writer
	site         existingSite
	before       *siteManifest
	archive, key string
}

func runBackupWizard(ctx context.Context, args []string, stdout io.Writer) error {
	var site string
	if len(args) != 0 {
		if len(args) != 2 || args[0] != "--site" || !filepath.IsAbs(args[1]) {
			return errors.New("请使用 backup-wizard 或 backup-wizard --site 已有站点绝对路径。")
		}
		site = args[1]
	}
	return backupConsole(ctx, bufio.NewReader(os.Stdin), stdout, site)
}

// RunBackupWizardMenu preserves any terminal input buffered by the Windows menu.
func RunBackupWizardMenu(ctx context.Context, in *bufio.Reader, stdout io.Writer) error {
	return backupConsole(ctx, in, stdout, "")
}

func backupConsole(ctx context.Context, in *bufio.Reader, out io.Writer, site string) error {
	output, ok := out.(*os.File)
	if !ok || !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(output.Fd())) {
		return errBackupTerminal
	}
	w := backupWizard{ctx: ctx, in: in, out: out}
	return w.run(site)
}

func (w *backupWizard) say(format string, args ...any) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w.out, format+"\n", args...)
	return err
}

func (w *backupWizard) ask(prompt string) (string, error) {
	if err := w.say("%s", prompt); err != nil {
		return "", err
	}
	// Signal cancellation must work even while a cooked terminal waits for
	// Enter. No further prompt is issued after the context is cancelled.
	line := make(chan string, 1)
	go func() {
		raw, err := w.in.ReadSlice('\n')
		if err != nil {
			close(line)
			return
		}
		line <- strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	}()
	select {
	case <-w.ctx.Done():
		return "", w.ctx.Err()
	case value, ok := <-line:
		if err := w.ctx.Err(); err != nil {
			return "", err
		}
		if !ok || !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return "", errors.New("输入不完整或过长，操作已停止。请使用单行完整路径。")
		}
		if value == "" {
			return "", errBackupCancel
		}
		return value, nil
	}
}

func (w *backupWizard) path(prompt string) (string, error) {
	value, err := w.ask(prompt)
	if err != nil {
		return "", err
	}
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		value = value[1 : len(value)-1]
	}
	if !filepath.IsAbs(value) || filepath.Clean(value) != value || !localSelfTestVolume(value) || strings.Contains(value, `"`) {
		return "", errBackupLocation
	}
	return value, nil
}

func (w *backupWizard) confirm(prompt, word string) error {
	value, err := w.ask(prompt)
	if err != nil {
		return err
	}
	if value != word {
		return errBackupCancel
	}
	return nil
}

func (w *backupWizard) run(site string) error {
	err := w.choose(site)
	if errors.Is(err, errBackupCancel) {
		return w.say("已取消。没有启动或替换站点。")
	}
	if w.ctx.Err() != nil {
		return errors.New("已中断。保留已生成的材料和临时目录，重新核验前请勿使用副本。")
	}
	return err
}

func (w *backupWizard) choose(site string) error {
	op, err := w.ask("Sahara · 整站备份\n1  停机备份并核验\n2  独立核验已有备份\n3  试恢复到新目录并核对授权\n请选择 1、2 或 3。直接回车取消。\n需要文件时请只输入路径，不要粘贴密钥内容。")
	if err != nil {
		return err
	}
	if op != "1" && op != "2" && op != "3" {
		return errBackupChoice
	}
	if op != "2" {
		if site == "" {
			choice, err := w.ask("1  默认个人站点\n2  指定已有站点\n请先停止全部服务、登录启动及其他写入。")
			if err != nil {
				return err
			}
			switch choice {
			case "1":
				site, err = personalSitePath()
			case "2":
				site, err = w.path("输入包含 site.json 的站点目录完整路径。")
			default:
				return errBackupChoice
			}
			if err != nil {
				return err
			}
		}
		w.site, err = selectExistingSite(site)
		if err != nil {
			return err
		}
		if err = w.say("已选站点  %s\n检查停机状态和归档范围…", w.site.root); err != nil {
			return err
		}
		if err = w.offline(nil); err != nil {
			return err
		}
	}
	if op == "1" {
		return w.create()
	}

	w.archive, err = w.path("输入备份文件完整路径，后缀 .tar.age。")
	if err != nil {
		return err
	}
	w.key, err = w.path("输入独立保管的密钥文件完整路径，后缀 .key。")
	if err != nil {
		return err
	}
	input, err := w.verify()
	if err != nil {
		return err
	}
	if op == "2" {
		return w.say("独立核验只证明本次备份可解密并通过站内检查。\n原站丢失时，请独立核对最新授权变更记录和 site-access-proof 见证。\n旧见证只覆盖登记时点，无法证明当前授权。不要直接启动副本。")
	}
	return w.restore(input)
}

func backupSuggestedDir(label string) string {
	home, err := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		home, err = os.Getenv("LOCALAPPDATA"), nil
	}
	if err != nil || !filepath.IsAbs(home) || strings.IndexFunc(home, unicode.IsControl) >= 0 {
		return ""
	}
	return filepath.Join(home, "Sahara-"+label)
}

// Never offer defaults the location policy would reject. Planning is
// read-only. Each directory is still checked again after confirmation.
func (w *backupWizard) suggestedFolders(labels []string) ([]backupFolder, error) {
	paths := []string{w.site.root}
	for _, file := range []string{w.archive, w.key} {
		if file != "" {
			paths = append(paths, filepath.Dir(file))
		}
	}
	var folders []backupFolder
	for _, label := range labels {
		dir := backupSuggestedDir(label)
		if dir == "" {
			return nil, errBackupLocation
		}
		folder, err := planBackupFolder(dir)
		if err != nil {
			return nil, err
		}
		folders = append(folders, folder)
		paths = append(paths, dir)
	}
	if !separateBackupPaths(paths...) {
		return nil, errBackupLocation
	}
	return folders, nil
}

func (w *backupWizard) folders(labels ...string) ([]backupFolder, error) {
	var hint strings.Builder
	defaults, err := w.suggestedFolders(labels)
	if err == nil {
		hint.WriteString("1  使用以下建议目录\n")
		for _, folder := range defaults {
			fmt.Fprintf(&hint, "   %s\n", folder.path)
		}
	} else {
		fmt.Fprintf(&hint, "建议目录不可用。%s\n", err)
		hint.WriteString("可选 2，在自己管理的本机文件夹下另取新名称，避开程序、站点和已有备份。\n如果程序直接放在个人主目录，请先回车取消，将程序解压到独立子目录后重试。\n")
	}
	hint.WriteString("2  自选目录\n缺少的目录只在确认后新建一层，已有目录必须私有。")
	choice, err := w.ask(hint.String())
	if err != nil {
		return nil, err
	}
	if choice == "1" && defaults != nil {
		return defaults, nil
	}
	if choice != "2" {
		return nil, errBackupChoice
	}
	result := make([]backupFolder, len(labels))
	for i, label := range labels {
		title := map[string]string{"Backups": "备份", "Keys": "密钥", "Copies": "试恢复副本", "Upgrades": "升级后站点"}[label]
		dir, err := w.path("输入存放" + title + "的文件夹完整路径。")
		if err != nil {
			return nil, err
		}
		result[i], err = planBackupFolder(dir)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

func backupName() string {
	return "sahara-" + time.Now().UTC().Format("20060102-150405") + "-" + rand.Text()[:8]
}

func (w *backupWizard) create() error {
	dirs, err := w.folders("Backups", "Keys")
	if err != nil {
		return err
	}
	if !separateBackupPaths(w.site.root, dirs[0].path, dirs[1].path) {
		return errBackupLocation
	}
	base := backupName()
	w.archive = filepath.Join(dirs[0].path, base+".tar.age")
	w.key = filepath.Join(dirs[1].path, base+".key")
	if err = w.say("本次新备份  %s\n本次新密钥  %s\n密钥遗失无法找回。两者须分开保管，并另存受保护的离线副本。", w.archive, w.key); err != nil {
		return err
	}
	if err = w.confirm("核对站点和路径后，输入 BACKUP 创建并核验。", "BACKUP"); err != nil {
		return err
	}
	var created siteManifest
	var createdKey retentionInput
	var createdArchive os.FileInfo
	err = w.offline(func() error {
		if err := checkBackupFolders(w.ctx, dirs...); err != nil {
			return err
		}
		for i, dir := range dirs {
			prepared, err := dir.prepared(w.ctx)
			if err != nil {
				return err
			}
			dirs[i] = prepared
		}
		if err := checkBackupFolders(w.ctx, dirs...); err != nil {
			return err
		}
		if _, err := snapshotPath(w.archive, true); err != nil {
			return errBackupLocation
		}
		if err := runSiteSnapshot(w.ctx, []string{"keygen", "--key", w.key}, io.Discard, io.Discard); err != nil {
			return errors.New("密钥生成失败。请保留已有文件，检查权限和空间，重新选择新路径。")
		}
		createdKey, err = readRetentionInput(w.ctx, w.key, 44)
		if err != nil {
			return errBackupChanged
		}
		if err := w.say("密钥已单独创建。正在加密并读回归档…"); err != nil {
			return err
		}
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if err := checkBackupFolders(w.ctx, dirs...); err != nil {
			return err
		}
		if !createdKey.unchanged(w.ctx) {
			return errBackupChanged
		}
		pass, err := snapshotPassphrase(w.key)
		if err != nil {
			return errBackupChanged
		}
		// The source lease and port reservations are held across key
		// generation and publication. Reuse site-snapshot create's writer.
		created, err = writeStoppedSnapshot(w.ctx, w.site.root, w.archive, pass, store.SchemaVersion)
		if err != nil {
			return errors.New("备份未完成。请保护已生成的密钥，检查来源、空间和权限，重试将使用全新文件名。")
		}
		createdArchive, err = privatefile.StatRegular(w.archive)
		if err != nil || !createdKey.unchanged(w.ctx) || !w.before.unchanged(created) {
			return errBackupChanged
		}
		return checkBackupFolders(w.ctx, dirs...)
	})
	if err != nil {
		return err
	}
	if checkBackupFolders(w.ctx, dirs...) != nil || !createdKey.unchanged(w.ctx) {
		return errBackupChanged
	}
	files, err := w.verify()
	if err != nil {
		return err
	}
	if !files.matches(created) || !os.SameFile(createdArchive, files.archive.info) || !createdKey.unchanged(w.ctx) || !files.unchanged(w.ctx) || checkBackupFolders(w.ctx, dirs...) != nil {
		return errBackupChanged
	}
	return w.say("备份和独立核验完成。请单独留存本次时间与摘要。\n原站未启动。恢复前须核对最新授权、撤销和队列状态。")
}

func (w *backupWizard) snapshot(args ...string) (snapshotSummary, error) {
	var b bytes.Buffer
	var r snapshotSummary
	if err := runSiteSnapshot(w.ctx, args, &b, io.Discard); err != nil || json.Unmarshal(b.Bytes(), &r) != nil || r.Format != snapshotFormat || r.Action != args[0] {
		return r, errBackupVerify
	}
	return r, nil
}
