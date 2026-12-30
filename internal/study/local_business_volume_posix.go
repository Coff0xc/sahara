//go:build !windows

package study

import (
	"path/filepath"
	"strings"
)

func localBusinessFixedVolume(path string) bool {
	return filepath.IsAbs(path) && !strings.HasPrefix(path, "//")
}
