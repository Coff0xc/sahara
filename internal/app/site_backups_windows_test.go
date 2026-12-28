package app

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"golang.org/x/sys/windows"
)

func TestSiteBackupsWindowsPrivateACL(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal("test SID unavailable")
	}
	desc, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")(A;;FR;;;WD)")
	if err != nil {
		t.Fatal("test descriptor unavailable")
	}
	attrs := windows.SecurityAttributes{SecurityDescriptor: desc}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	shared := filepath.Join(testPrivateParent(t), "shared")
	name, err := windows.UTF16PtrFromString(shared)
	if err != nil || windows.CreateDirectory(name, &attrs) != nil {
		t.Fatal("cannot initialize test ACL")
	}
	vault := testPrivateParent(t)
	catalogFile(t, filepath.Join(vault, "fixture-secret.tar.age"), []byte("synthetic"))
	r := catalogCommand(t, errCatalogReview, "--directory", shared, "--directory", vault)
	if len(r.Items) != 1 || r.Dirs[0].Status != "directory_unavailable" || r.Items[0].Ref != "D2-001" {
		t.Fatal("broad archive directory accepted or unrelated inventory lost")
	}
	r = catalogCommand(t, errCatalogReview, "--directory", vault, "--check", "full", "--key-dir", shared)
	if len(r.Items) != 1 || r.Items[0].Status != "key_directory_unavailable" || r.Items[0].Decryption != "not_run" {
		t.Fatal("broad key directory accepted")
	}
	if entries, err := os.ReadDir(shared); err != nil || len(entries) != 0 || privatefile.CheckDirectory(shared) == nil {
		t.Fatal("changed existing directory or ACL")
	}
}
