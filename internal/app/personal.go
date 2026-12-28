package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

// A product update may replace the entire program directory. The personal
// site always lives in a separate, user-owned, persistent state directory.
func personalSitePath() (string, error) {
	var base string
	var err error
	switch runtime.GOOS {
	case "windows":
		base = os.Getenv("LOCALAPPDATA")
	case "darwin":
		base, err = os.UserConfigDir()
	default:
		base = os.Getenv("XDG_STATE_HOME")
		if base == "" {
			base, err = os.UserHomeDir()
			base = filepath.Join(base, ".local", "state")
		}
	}
	if err != nil || !filepath.IsAbs(base) || strings.HasPrefix(filepath.FromSlash(base), `\\`) {
		return "", errors.New("cannot determine a private local profile; specify local --site DIR")
	}
	return filepath.Join(base, "Sahara", "personal"), nil
}

func runPersonal(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return personal(ctx, args, stdout, stderr, runStartSite)
}

func personal(ctx context.Context, args []string, stdout, stderr io.Writer, launch func(context.Context, []string, io.Writer, io.Writer) error) error {
	fs := flag.NewFlagSet("local", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("site", "", "new or existing local site")
	show := fs.Bool("show-path", false, "print the site directory without creating or starting anything")
	status := fs.Bool("status", false, "inspect the existing personal site without starting it")
	doctor := fs.Bool("doctor", false, "check the stopped personal site without changing it")
	sample := fs.Bool("sample", false, "record one synthetic GET on the running personal site and verify its event reference")
	if err := fs.Parse(args); err != nil {
		return err
	}
	actions := 0
	fs.Visit(func(f *flag.Flag) {
		if f.Name != "site" {
			actions++
		}
	})
	if fs.NArg() != 0 || actions > 1 || actions == 1 && !(*show || *status || *doctor || *sample) {
		return errors.New("usage: sahara local [--site DIR] [--show-path | --status | --doctor | --sample]")
	}
	defaultPath := true
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "site" {
			defaultPath = false
		}
	})
	var err error
	root := *path
	if defaultPath {
		root, err = personalSitePath()
		if err != nil {
			return err
		}
	}
	if strings.TrimSpace(root) == "" || strings.IndexFunc(root, unicode.IsControl) >= 0 || strings.HasPrefix(filepath.FromSlash(root), `\\`) {
		return errors.New("choose a local site directory")
	}
	root, err = filepath.Abs(root)
	if err != nil || root == filepath.Dir(root) {
		return errors.New("choose a site directory below a local parent")
	}
	if *show {
		_, err := fmt.Fprintln(stdout, root)
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if *status || *doctor {
		return inspectPersonal(ctx, root, *doctor, stdout, stderr)
	}
	if *sample {
		return recordPersonalSample(ctx, root, stdout)
	}
	if err := checkLocalEnvironment(); err != nil {
		return err
	}
	if defaultPath {
		parent := filepath.Dir(root)
		if privatefile.MkdirAll(parent) != nil || privatefile.CheckDirectory(parent) != nil {
			return errors.New("cannot use the personal profile directory; select a new private location with local --site DIR")
		}
	}
	if _, err := fmt.Fprintf(stdout, "Sahara · 个人站点\n站点目录  %s\n", root); err != nil {
		return err
	}
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		if _, err := fmt.Fprintln(stdout, "首次使用。只有在向导中确认创建后才会启动服务。"); err != nil {
			return err
		}
		if err := runWizardMode(ctx, []string{"--site", root}, stdout, stderr, true); err != nil {
			return err
		}
	} else if err != nil {
		return errors.New("cannot inspect this site, keep the existing directory and check permissions")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err = storage.CanonicalDirectory(root)
	if err != nil {
		return errors.New("cannot verify the existing site directory, choose a new location or check private permissions")
	}
	site, err := readLocalSite(root)
	if err != nil {
		return errors.New("existing directory is not a valid personal site, nothing was overwritten; choose a new --site or inspect it with doctor")
	}
	if err := requireSiteActive(root); err != nil {
		return err
	}
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		return err
	}
	if err := checkLocalControlSchema(ctx, cfg.StateDir); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(stdout, "预检与启动中。请等到显示“站点已启动”后再登录。保持此窗口打开，按 Ctrl+C 正常停止。"); err != nil {
		return err
	}
	if err := personalConsole(stdout, root, cfg.ControlURL); err != nil {
		return err
	}
	return launch(ctx, []string{"--site", root}, stdout, stderr)
}

func personalConsole(out io.Writer, root, url string) error {
	_, err := fmt.Fprintf(out, "本机控制台  %s/\n站点所有者首次登录，请在本机用文本编辑器打开以下文件\n%s\n只复制 TRAP_ADMIN_TOKEN= 等号右侧的值，粘贴到控制台的“个人密钥或管理令牌”，点击“连接控制台”。\n请勿将令牌填入 HTTP 采集页面，勿分享令牌、文件或截图。\n", url, filepath.Join(root, "control", ".env"))
	return err
}

// Read-only menu actions never create the profile parent or enter the
// setup path, even when the profile is absent, corrupt, or inaccessible.
func inspectPersonal(ctx context.Context, root string, offline bool, out, stderr io.Writer) error {
	dir, err := storage.CanonicalDirectory(root)
	if err != nil {
		return errors.New("未找到可核验的个人站点。请核对当前账号、站点目录和私有权限。首次创建请使用个人站点启动入口。")
	}
	if err := requireSiteActive(dir); err != nil {
		return errors.Join(errors.New("站点停用标记需要检查，请保留原目录和备份。"), err)
	}
	if !offline {
		if err := runSiteStatus(ctx, []string{"--site", dir}, out, stderr); err != nil {
			return errors.Join(errors.New("未确认三个角色全部就绪，无法据此判断站点已停止。请先核对启动窗口和运行状态。"), err)
		}
		site, err := readLocalSite(dir)
		if err != nil {
			return err
		}
		cfg, err := site.roleConfig(dir, "control")
		if err != nil {
			return err
		}
		return personalConsole(out, dir, cfg.ControlURL)
	}
	busy := errors.New("无法独占站点。请先确认服务和维护任务均已停止，再检查目录权限。")
	release, err := lockSupervisor(dir, true)
	if err != nil {
		return busy
	}
	defer release()
	unlock, err := lockSiteManifest(dir, true)
	if err != nil {
		return busy
	}
	defer unlock()
	r := doctorReport{ControlSchema: store.SchemaVersion, Passed: true}
	r.inspect(ctx, dir)
	if err := ctx.Err(); err != nil {
		return err
	}
	ok := 0
	for _, check := range r.Checks {
		switch check.Status {
		case "pass":
			ok++
		case "warn", "fail":
			label := "提醒"
			if check.Status == "fail" {
				label = "未通过"
			}
			if _, err := fmt.Fprintf(out, "%s  %s  %s\n", label, check.Name, check.Detail); err != nil {
				return err
			}
		}
	}
	if !r.Passed {
		return errors.New("停机检查未通过。请核对端口、权限和备份，保留数据库及附属文件，不要重复初始化。")
	}
	_, err = fmt.Fprintf(out, "停机检查通过，共 %d 项正常。本次检查未启动服务。\n", ok)
	return err
}
