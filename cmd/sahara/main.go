package main

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/Coff0xc/sahara/internal/app"
	"golang.org/x/term"
)

func main() {
	handler := slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})
	slog.SetDefault(slog.New(handler))
	args := os.Args[1:]
	interactive := len(args) == 0 && runtime.GOOS == "windows" && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
	var console *bufio.Reader
	if interactive {
		console = bufio.NewReader(os.Stdin)
		args = chooseWindowsCommand(console, os.Stdout)
		if len(args) == 0 {
			return
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	if interactive && args[0] == existingSiteMenu {
		err = app.RunExistingSiteMenu(ctx, console, os.Stdout, os.Stderr)
	} else if interactive && args[0] == "backup-wizard" {
		err = app.RunBackupWizardMenu(ctx, console, os.Stdout)
	} else if interactive && args[0] == "upgrade-wizard" {
		err = app.RunUpgradeWizardMenu(ctx, console, os.Stdout)
	} else {
		err = app.Run(ctx, args, os.Stdout, os.Stderr)
	}
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		if interactive && ctx.Err() == nil {
			if args[0] == "local" && len(args) == 1 {
				fmt.Fprintln(os.Stdout, "请保留已有站点目录。再打开菜单，选 5 查看运行状态，确认站点停止后选 6 检查配置。旧控制库 22 先用旧版检查，再选 10 迁移。已迁移或恢复到新目录时，请选 8 指定站点。")
			}
			waitForReturn(console, os.Stdout)
		}
		os.Exit(1)
	}
	if interactive && ctx.Err() == nil {
		if args[0] == "self-test" {
			fmt.Fprintln(os.Stdout, "自检使用临时数据。下次打开菜单选 1，即可创建或启动自己的站点。")
		}
		waitForReturn(console, os.Stdout)
	}
}
