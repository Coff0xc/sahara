package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/storage"
)

var errExistingSitePath = errors.New("请选择已有站点的本机绝对路径。请确认目录和 site.json 存在、权限私有，并使用原始路径，不要使用共享目录、链接或上级目录符号。")

// RunExistingSiteMenu handles only an explicit console choice. No default
// path, configuration, startup registration or activation record is written.
func RunExistingSiteMenu(ctx context.Context, in *bufio.Reader, out, stderr io.Writer) error {
	return existingSiteMenu(ctx, in, out, stderr, runStartSite)
}

type existingSite struct {
	root           string
	info, manifest os.FileInfo
	site           localSite
}

func selectExistingSite(path string) (existingSite, error) {
	var chosen existingSite
	// Explorer's Copy as path may surround the full name with quotes.
	if len(path) >= 2 && path[0] == '"' && path[len(path)-1] == '"' {
		path = path[1 : len(path)-1]
	}
	if !utf8.ValidString(path) || strings.IndexFunc(path, unicode.IsControl) >= 0 || strings.Contains(path, `"`) ||
		!filepath.IsAbs(path) || filepath.Clean(path) != path || strings.HasPrefix(filepath.ToSlash(path), "//") || !localSelfTestVolume(path) {
		return chosen, errExistingSitePath
	}
	root, err := storage.CanonicalDirectory(path)
	if err != nil || root != path && !(runtime.GOOS == "windows" && strings.EqualFold(path, root)) {
		return chosen, errExistingSitePath
	}
	info, err := os.Lstat(root)
	if err != nil {
		return chosen, errExistingSitePath
	}
	file, err := storage.OpenPrivate(filepath.Join(root, "site.json"))
	if err != nil {
		return chosen, errExistingSitePath
	}
	defer file.Close()
	manifest, err := file.Stat()
	if err != nil || manifest.Size() > 4096 {
		return chosen, errExistingSitePath
	}
	site, err := readLocalSite(root)
	if err != nil {
		return chosen, errExistingSitePath
	}
	if err := requireSiteActive(root); err != nil {
		return chosen, errors.Join(errors.New("站点已停用或标记异常。请保留原目录，按退役与恢复手册核验。本菜单不会重新启用站点。"), err)
	}
	return existingSite{root, info, manifest, site}, nil
}

func (s existingSite) check() error {
	current, err := selectExistingSite(s.root)
	if err != nil {
		return err
	}
	if current.site != s.site || !os.SameFile(s.info, current.info) || !os.SameFile(s.manifest, current.manifest) {
		return errors.New("站点目录或清单发生变化，请核对后重新选择。")
	}
	return nil
}

func existingSiteMenu(ctx context.Context, in *bufio.Reader, out, stderr io.Writer, launch func(context.Context, []string, io.Writer, io.Writer) error) error {
	read := func() (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		line, err := in.ReadSlice('\n')
		if err != nil {
			return "", errors.New("输入未完成或路径过长，操作已取消。")
		}
		return strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r"), ctx.Err()
	}
	if _, err := fmt.Fprintln(out, "本次使用指定的已有站点，不更改默认目录。请输入包含 site.json 的文件夹完整路径，直接回车取消。"); err != nil {
		return err
	}
	path, err := read()
	if err != nil || path == "" {
		return err
	}
	selection, err := selectExistingSite(path)
	if err != nil {
		return err
	}
	root := selection.root
	if _, err := fmt.Fprintf(out, "本次站点  %s\n节点  %s    控制台端口  %d\n1  查看运行状态\n2  停机检查\n3  确认后启动此站点\n直接回车取消。升级或恢复后请选择核验过的新目录。旧站点与其副本不能同时运行。\n", root, selection.site.NodeID, selection.site.Control); err != nil {
		return err
	}
	op, err := read()
	if err != nil || op == "" {
		return err
	}
	switch op {
	case "1", "2":
		if err := selection.check(); err != nil {
			return err
		}
		return inspectPersonal(ctx, root, op == "2", out, stderr)
	case "3":
	default:
		return errors.New("请输入 1、2 或 3。未启动服务。")
	}
	if _, err := fmt.Fprintf(out, "请先核对站点版本、备份、身份与登录启动项。切换前请先移除旧站点登录启动并停止旧进程。本次不改变登录启动或默认站点。\n确认启动  %s\n输入 yes 启动，直接回车取消。\n", root); err != nil {
		return err
	}
	answer, err := read()
	if err != nil {
		return err
	}
	if !strings.EqualFold(answer, "yes") {
		_, err = fmt.Fprintln(out, "已取消，未启动服务。")
		return err
	}
	if err := selection.check(); err != nil {
		return err
	}
	if err := checkLocalEnvironment(); err != nil {
		return err
	}
	if err := checkLocalControlSchema(ctx, filepath.Join(root, "control")); err != nil {
		return errors.Join(errors.New("未通过版本检查。旧控制库 22 请用原版程序停机检查，再选菜单 10 或用 site-upgrade 迁移到新目录。"), err)
	}
	if err := inspectPersonal(ctx, root, true, out, stderr); err != nil {
		return err
	}
	cfg, err := selection.site.roleConfig(root, "control")
	if err != nil {
		return err
	}
	if err := selection.check(); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(out, "准备启动指定站点。请在终端显示“站点已启动”后再登录。按 Ctrl+C 正常停止。"); err != nil {
		return err
	}
	if err := personalConsole(out, root, cfg.ControlURL); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return launch(ctx, []string{"--site", root}, out, stderr)
}
