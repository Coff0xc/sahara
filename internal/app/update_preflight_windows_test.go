package app

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"golang.org/x/sys/windows"
)

func TestUpdatePreflightPermissions(t *testing.T) {
	root, _ := backupTestSite(t)
	dir := filepath.Join(testPrivateParent(t), "public-fixture")
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	dacl, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")(A;;FR;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	a := windows.SecurityAttributes{SecurityDescriptor: dacl}
	a.Length = uint32(unsafe.Sizeof(a))
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.CreateDirectory(p, &a); err != nil {
		t.Fatal(err)
	}
	f := newUpdateFixture(t)
	preflightTest(t, preflightLogin(t), "material_paths", "--site", root, "--trust", f.trust, "--trust-sha256", f.pin, "--cache", filepath.Join(dir, "cache"))
	if items, err := os.ReadDir(dir); err != nil || len(items) > 0 || privatefile.CheckDirectory(dir) == nil {
		t.Fatal("inspection changed broad ACL folder")
	}
}
