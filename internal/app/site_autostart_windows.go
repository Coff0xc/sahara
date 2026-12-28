package app

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// One visible current-user startup entry. No RunOnce, machine-wide key,
// elevated helper, startup approval override or background shell.
const loginKey = `Software\Microsoft\Windows\CurrentVersion\Run`

func platformLoginManager() loginManager {
	return loginManager{kind: loginWindows, read: readLoginValue, change: changeLoginValue, checkProgram: checkWindowsLogin}
}

func checkWindowsLogin(program, root string) error {
	if windows.GetCurrentProcessToken().IsElevated() {
		return errLoginScope
	}
	for _, path := range []string{root, program} {
		volume := filepath.VolumeName(path)
		if len(volume) != 2 || volume[1] != ':' {
			return errLoginPath
		}
		ptr, err := windows.UTF16PtrFromString(volume + `\`)
		if err != nil || windows.GetDriveType(ptr) != windows.DRIVE_FIXED {
			return errLoginPath
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || !strings.EqualFold(resolved, path) {
			return errLoginPath
		}
	}
	if snapshotUnder(os.TempDir(), program) || snapshotUnder(os.TempDir(), root) || privatefile.CheckDirectory(filepath.Dir(program)) != nil {
		return errLoginScope
	}
	file, err := storage.OpenPrivate(program)
	if err != nil {
		return errLoginScope
	}
	return file.Close()
}

func readLoginValue(name string) (loginEntry, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, loginKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return loginEntry{}, nil
	}
	if err != nil {
		return loginEntry{}, errLoginIO
	}
	defer k.Close()
	return readLoginKey(k, name)
}

type windowsLoginKey interface {
	GetValue(string, []byte) (int, uint32, error)
	SetStringValue(string, string) error
	DeleteValue(string) error
}

func readLoginKey(k windowsLoginKey, name string) (loginEntry, error) {
	var b [2 * (260 + 1)]byte
	n, kind, err := k.GetValue(name, b[:])
	if errors.Is(err, registry.ErrNotExist) {
		return loginEntry{}, nil
	}
	if errors.Is(err, registry.ErrShortBuffer) {
		return loginEntry{}, errLoginConflict
	}
	if err != nil || n < 0 || n > len(b) {
		return loginEntry{}, errLoginIO
	}
	return decodeLoginValue(kind, b[:n])
}

// GetStringValue accepts malformed trailing data. Reject any non-canonical
// value so that another program's item can never be removed as a prefix.
func decodeLoginValue(kind uint32, b []byte) (loginEntry, error) {
	if kind != registry.SZ || len(b) < 4 || len(b) > 522 || len(b)%2 != 0 || binary.LittleEndian.Uint16(b[len(b)-2:]) != 0 {
		return loginEntry{}, errLoginConflict
	}
	units := make([]uint16, len(b)/2-1)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(b[2*i:])
		if units[i] == 0 {
			return loginEntry{}, errLoginConflict
		}
	}
	r := utf16.Decode(units)
	if !slices.Equal(utf16.Encode(r), units) {
		return loginEntry{}, errLoginConflict
	}
	return loginEntry{body: string(r), linked: true}, nil
}

func changeLoginValue(name string, old, next loginEntry) error {
	const access = registry.QUERY_VALUE | registry.SET_VALUE
	var k registry.Key
	var err error
	if next.linked {
		k, _, err = registry.CreateKey(registry.CURRENT_USER, loginKey, access)
	} else {
		k, err = registry.OpenKey(registry.CURRENT_USER, loginKey, access)
	}
	if err != nil {
		return errLoginIO
	}
	defer k.Close()
	return changeLoginKey(k, name, old, next)
}

func changeLoginKey(k windowsLoginKey, name string, old, next loginEntry) error {
	if before, err := readLoginKey(k, name); err != nil || before != old {
		return errLoginConflict
	}
	var err error
	switch {
	case old == (loginEntry{}) && next.linked:
		err = k.SetStringValue(name, next.body)
	case old.linked && next == (loginEntry{}):
		err = k.DeleteValue(name)
	default:
		return errLoginConflict
	}
	if err != nil {
		return errLoginIO
	}
	if actual, err := readLoginKey(k, name); err != nil || actual != next {
		return errLoginIO
	}
	return nil
}
