//go:build !windows

package lureproto

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func statusLocalVolume(path string) (string, bool) {
	if runtime.GOOS == "darwin" {
		// The standard Darwin aliases point into /private. Accept only
		// these exact system aliases, and open the direct path afterwards.
		for _, alias := range []string{"/var", "/tmp", "/etc"} {
			if strings.HasPrefix(path, alias+"/") {
				direct := "/private" + alias
				target, err := os.Readlink(alias)
				if err == nil && (target == direct || target == strings.TrimPrefix(direct, "/")) {
					path = direct + strings.TrimPrefix(path, alias)
				}
				break
			}
		}
	}
	return path, !strings.HasPrefix(path, "//")
}

func statusDirectDirectory(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().Type() == os.ModeDir
}
