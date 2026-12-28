package lureproto

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func statusLocalVolume(path string) (string, bool) {
	volume := filepath.VolumeName(path)
	if len(volume) != 2 || volume[1] != ':' {
		return "", false
	}
	root, err := windows.UTF16PtrFromString(volume + `\`)
	if err != nil {
		return "", false
	}
	kind := windows.GetDriveType(root)
	return path, kind == windows.DRIVE_FIXED || kind == windows.DRIVE_REMOVABLE
}

func statusDirectDirectory(path string) bool {
	base := filepath.Base(path)
	if filepath.Dir(path) != path && (!filepath.IsLocal(base) || strings.TrimRight(base, " .") != base) {
		return false
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(name)
	if err != nil || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().Type() == os.ModeDir
}
