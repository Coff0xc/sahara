package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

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
