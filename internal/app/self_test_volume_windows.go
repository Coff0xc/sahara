package app

import (
	"golang.org/x/sys/windows"
	"path/filepath"
)

func localSelfTestVolume(path string) bool {
	volume := filepath.VolumeName(path)
	if len(volume) != 2 || volume[1] != ':' {
		return false
	}
	ptr, err := windows.UTF16PtrFromString(volume + `\`)
	return err == nil && windows.GetDriveType(ptr) == windows.DRIVE_FIXED
}
