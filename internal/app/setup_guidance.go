package app

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"
)

const setupLocationNotice = "此站点位于程序目录内，无法登记登录启动。需要登录启动时请改选程序目录外、仅本人可访问的本机位置。"

func portableProgram(windows bool) string {
	if windows {
		return `.\sahara.exe`
	}
	return "./sahara"
}

// Display only. No shell is launched and no caller-controlled path is
// returned to the setup web page. Escape apostrophes for the named shell.
func setupCommand(windows bool, op, root string) string {
	if !utf8.ValidString(root) || strings.IndexFunc(root, unicode.IsControl) >= 0 {
		return ""
	}
	if windows {
		root = strings.ReplaceAll(root, "'", "''")
	} else {
		root = strings.ReplaceAll(root, "'", `'"'"'`)
	}
	return portableProgram(windows) + " " + op + " --site '" + root + "'"
}

func setupInsideProgram(root string) bool {
	program, err := os.Executable()
	if err != nil {
		return false
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(root))
	if err == nil {
		root = filepath.Join(parent, filepath.Base(root))
	}
	if resolved, err := filepath.EvalSymlinks(program); err == nil {
		program = resolved
	}
	return snapshotUnder(filepath.Dir(program), root)
}

func showSetupNext(out io.Writer, root string, passed bool) error {
	windows := runtime.GOOS == "windows"
	terminal := "终端"
	if windows {
		terminal = "PowerShell"
	}
	next := func(op string) string { return setupCommand(windows, op, root) }
	if next("doctor") == "" {
		return fmt.Errorf("choose a printable site path")
	}
	if _, err := fmt.Fprintf(out, "请在程序所在目录打开%s。下面的命令使用解压后的程序名，若已改名，请替换程序名。\n", terminal); err != nil {
		return err
	}
	if !passed {
		if _, err := fmt.Fprintln(out, "先做停机检查，检查通过后再启动。"); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(out, next("doctor")); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(out, "启动整站并保持窗口打开，按 Ctrl+C 正常停止。\n%s\n在程序目录打开另一个%s查看运行状态。\n%s\n", next("start"), terminal, next("status"))
	return err
}
