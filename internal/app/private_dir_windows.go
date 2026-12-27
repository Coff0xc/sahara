package app

import (
	"os"
	"path/filepath"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"golang.org/x/sys/windows"
)

func privateDirSystemPath(path string) bool {
	for _, name := range []string{"SystemRoot", "WINDIR", "ProgramFiles", "ProgramFiles(x86)", "ProgramData", "PUBLIC", "OneDrive", "OneDriveCommercial", "OneDriveConsumer"} {
		if base := os.Getenv(name); filepath.IsAbs(base) && snapshotUnder(base, path) {
			return true
		}
	}
	root := filepath.VolumeName(path) + `\`
	for _, name := range []string{"Windows", "Program Files", "Program Files (x86)", "ProgramData", "System Volume Information", "$Recycle.Bin", "Users\\Public"} {
		if snapshotUnder(filepath.Join(root, name), path) {
			return true
		}
	}
	return false
}

func privateDirRedirected(path string) bool {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return true
	}
	attrs, err := windows.GetFileAttributes(p)
	return err != nil || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func privateDirVolume(path string) bool {
	root, err := windows.UTF16PtrFromString(filepath.VolumeName(path) + `\`)
	var flags uint32
	const required = windows.FILE_PERSISTENT_ACLS | windows.FILE_SUPPORTS_HARD_LINKS
	return err == nil && windows.GetVolumeInformation(root, nil, 0, nil, nil, &flags, nil, 0) == nil &&
		flags&required == required && flags&windows.FILE_READ_ONLY_VOLUME == 0
}

func privateDirAccess(path string, _ os.FileInfo, parent bool) bool {
	if parent && privatefile.CheckDirectory(path) != nil {
		return false
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	// On directories WRITE_DATA and APPEND_DATA request the right to add a
	// file and a subdirectory. OPEN_EXISTING performs no test write.
	handle, err := windows.CreateFile(name, windows.FILE_LIST_DIRECTORY|windows.FILE_WRITE_DATA|windows.FILE_APPEND_DATA,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return false
	}
	return windows.CloseHandle(handle) == nil
}

func makePrivateDir(_ *os.Root, path string) error {
	// The open parent prevents renaming on Windows. Set the protected
	// descriptor as part of CreateDirectory, never fix permissions later.
	return privatefile.Mkdir(path)
}
