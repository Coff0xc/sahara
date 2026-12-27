package privatefile

import (
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// CheckDatabase verifies any previously created sidecars as well as the
// directory in which SQLite may create additional ones.
func CheckDatabase(path string) error {
	if err := CheckDatabaseDirectory(path); err != nil {
		return err
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if _, err := StatRegular(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func privateAttributes(directory bool) (*windows.SecurityAttributes, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	flags := ""
	if directory {
		flags = "OICI"
	}
	// A protected DACL prevents new files from inheriting broad permissions
	// from a caller-selected directory. Windows administrators and SYSTEM
	// are trusted local operating-system principals.
	sddl := "D:P(A;" + flags + ";FA;;;" + user.User.Sid.String() + ")(A;" + flags + ";FA;;;SY)(A;" + flags + ";FA;;;BA)"
	descriptor, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, err
	}
	attributes := &windows.SecurityAttributes{SecurityDescriptor: descriptor}
	attributes.Length = uint32(unsafe.Sizeof(*attributes))
	return attributes, nil
}

func CreateExclusive(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &os.PathError{Op: "create private file", Path: path, Err: err}
	}
	attributes, err := privateAttributes(false)
	if err != nil {
		return nil, &os.PathError{Op: "create private file", Path: path, Err: err}
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		attributes, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "create private file", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

func Mkdir(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return &os.PathError{Op: "create private directory", Path: path, Err: err}
	}
	attributes, err := privateAttributes(true)
	if err == nil {
		err = windows.CreateDirectory(name, attributes)
	}
	if err != nil {
		return &os.PathError{Op: "create private directory", Path: path, Err: err}
	}
	return nil
}

func trustedPrincipal(sid, user *windows.SID) bool {
	return sid != nil && sid.IsValid() && (sid.Equals(user) ||
		sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid))
}

// checkAccess inspects the security descriptor of the same open object whose
// identity the caller receives. Missing, unrestricted and unsupported ACLs
// are rejected. Deny ACEs never grant another principal access.
func checkAccess(handle windows.Handle) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	descriptor, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := descriptor.Owner()
	if err != nil {
		return err
	}
	if !trustedPrincipal(owner, user.User.Sid) {
		return errNotPrivate
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	if dacl == nil || dacl.AceCount == 0 {
		return errNotPrivate
	}
	for index := uint32(0); index < uint32(dacl.AceCount); index++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, index, &ace); err != nil {
			return err
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			// S-1-3-4 (OWNER RIGHTS) represents this object's owner.
			// Python's private directories use this inheritable SID. It is
			// acceptable only as an ACE after validating the actual owner.
			if !trustedPrincipal(sid, user.User.Sid) && !(sid.IsValid() && sid.IsWellKnown(windows.WinCreatorOwnerRightsSid)) {
				return errNotPrivate
			}
		default:
			return errNotPrivate
		}
	}
	return nil
}

func statPrivate(path string, directory bool) (os.FileInfo, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(handle), path)
	defer file.Close()
	var actual windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &actual); err != nil {
		return nil, err
	}
	if actual.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(actual.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory {
		return nil, errNotPrivate
	}
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if (!directory && !info.Mode().IsRegular()) || (directory && !info.IsDir()) {
		return nil, errNotPrivate
	}
	if err := checkAccess(handle); err != nil {
		return nil, err
	}
	return info, nil
}

func StatRegular(path string) (os.FileInfo, error) {
	info, err := statPrivate(path, false)
	if err != nil {
		return nil, &os.PathError{Op: "check private file", Path: path, Err: err}
	}
	return info, nil
}

func CheckDatabaseDirectory(path string) error {
	// SQLite's Windows WAL and shared-memory files inherit their directory's
	// DACL. Restrict the directory as well as the individual database file.
	return CheckDirectory(filepath.Dir(path))
}

func CheckDirectory(directory string) error {
	if _, err := statPrivate(directory, true); err != nil {
		return &os.PathError{Op: "check private database directory", Path: directory, Err: err}
	}
	return nil
}
