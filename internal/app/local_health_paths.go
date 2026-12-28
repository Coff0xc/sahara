package app

import (
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

func supportLocalName(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != filepath.Dir(path) &&
		!strings.HasPrefix(filepath.ToSlash(path), "//") && localSelfTestVolume(path) && strings.IndexFunc(path, unicode.IsControl) < 0
}

// Probe only a known managed installation. Check each component in order:
// do not follow an alias while looking for a later directory or TLS file.
func supportLocalPath(path string) bool {
	if !supportLocalName(path) {
		return false
	}
	var chain []string
	for p := path; p != filepath.Dir(p); p = filepath.Dir(p) {
		chain = append(chain, p)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		fi, err := os.Lstat(chain[i])
		if err != nil || fi.Mode()&os.ModeSymlink != 0 || privateDirRedirected(chain[i]) {
			return false
		}
	}
	return true
}
