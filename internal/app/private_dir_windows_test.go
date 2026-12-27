package app

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"golang.org/x/sys/windows"
)

// Construct a brand-new empty fixture with an intentionally overbroad DACL.
// Do not change permissions on an existing directory, even in a test.
func TestPrivateDirWindowsPermissions(t *testing.T) {
	parent := testPrivateParent(t)
	path := filepath.Join(parent, "shared-fixture")
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")(A;;FR;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	a := windows.SecurityAttributes{SecurityDescriptor: descriptor}
	a.Length = uint32(unsafe.Sizeof(a))
	dir, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.CreateDirectory(dir, &a); err != nil {
		t.Fatal(err)
	}
	testPrivateDir(t, "check", path, "permissions")
	testPrivateDir(t, "create", path, "exists")
	testPrivateDir(t, "create", filepath.Join(path, "private"), "parent")
	if items, err := os.ReadDir(path); err != nil || len(items) > 0 || privatefile.CheckDirectory(path) == nil {
		t.Fatal("existing shared directory changed")
	}

	for _, bad := range []string{"CON", "NUL", "AUX.txt"} {
		testPrivateDir(t, "create", filepath.Join(parent, bad), "path")
	}
	t.Setenv("LOCALAPPDATA", parent)
	testPrivateDir(t, "check", parent, "reserved")
	testPrivateDir(t, "create", filepath.Join(parent, "Sahara-Backups"), "created")
	t.Setenv("OneDrive", path)
	testPrivateDir(t, "check", path, "reserved")
}
