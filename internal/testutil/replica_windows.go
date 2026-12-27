// Package testutil provides platform-specific fixtures for integration tests.
package testutil

import "golang.org/x/sys/windows"

// InterruptReplica tests a loss of ACL integrity. Windows does not allow
// moving a database opened by SQLite. Add an untrusted FILE_READ_ATTRIBUTES
// entry for the null SID, which gives no other user access to the fixture.
func InterruptReplica(path string) (func() error, error) {
	original, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, err
	}
	changed, err := windows.SecurityDescriptorFromString(original.String() + "(A;;0x80;;;S-1-0-0)")
	if err != nil {
		return nil, err
	}
	apply := func(sd *windows.SECURITY_DESCRIPTOR) error {
		acl, _, err := sd.DACL()
		if err != nil {
			return err
		}
		return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
	}
	if err := apply(changed); err != nil {
		return nil, err
	}
	return func() error { return apply(original) }, nil
}
