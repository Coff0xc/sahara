//go:build !windows

package app

import (
	"os/exec"
	"syscall"
)

// Child roles follow their private parent pipe instead of receiving the
// terminal's Ctrl+C concurrently with the supervisor.
func configureSiteCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
