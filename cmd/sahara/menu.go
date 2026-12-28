package main

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

const existingSiteMenu = "existing-site-menu"

// A double click can start in any directory. Select only fixed actions
// and never interpret a menu entry as a command or as a filesystem path.
func chooseWindowsCommand(in *bufio.Reader, out io.Writer) []string {
	fmt.Fprintln(out, `Sahara · 个人站点

1  首次配置或启动本机站点
2  查看个人站点路径
3  查看全部命令

4  设备自检（临时站点，无需浏览器）
5  查看运行状态和控制台地址
6  停机检查（请先停止个人站点）
7  示例访问（写入默认站点，计入统计）
8  指定已有站点（查看状态、停机检查或确认启动）
9  停机备份、核验或试恢复（不启动）
10 停机升级旧站点（控制库 22 到 23，保留原站）

初次使用建议先选 4。设备重启后，如未启用登录启动，请选 1。
输入数字后按回车，直接回车退出。`)
	line, err := in.ReadString('\n')
	if err != nil {
		return nil
	}
	switch strings.TrimSpace(line) {
	case "1":
		return []string{"local"}
	case "2":
		return []string{"local", "--show-path"}
	case "3":
		return []string{"help"}
	case "4":
		return []string{"self-test"}
	case "5":
		return []string{"local", "--status"}
	case "6":
		return []string{"local", "--doctor"}
	case "7":
		return []string{"local", "--sample"}
	case "8":
		return []string{existingSiteMenu}
	case "9":
		return []string{"backup-wizard"}
	case "10":
		return []string{"upgrade-wizard"}
	default:
		return nil
	}
}

func waitForReturn(in *bufio.Reader, out io.Writer) {
	fmt.Fprintln(out, "\n按回车退出。")
	_, _ = in.ReadString('\n')
}
