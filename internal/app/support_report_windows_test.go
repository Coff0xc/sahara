package app

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"golang.org/x/sys/windows"
)

func TestSupportReportRejectsWindowsSharedOutput(t *testing.T) {
	dir := filepath.Join(testPrivateParent(t), "shared")
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	d, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + u.User.Sid.String() + ")(A;;FR;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	a := windows.SecurityAttributes{SecurityDescriptor: d}
	a.Length = uint32(unsafe.Sizeof(a))
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.CreateDirectory(name, &a); err != nil {
		t.Fatal(err)
	}
	root, _ := backupTestSite(t)
	args := []string{"support-report", "--site", root, "--html", filepath.Join(dir, "test.support.html")}
	if err := Run(t.Context(), args, io.Discard, io.Discard); !errors.Is(err, errSupportOutput) {
		t.Fatal("accepted nonprivate destination")
	}
	expectSupport(t, readSupportReport(t, "unknown", "unknown", "--site", dir), "site", "site_unavailable")
	if items, err := os.ReadDir(dir); err != nil || len(items) != 0 || privatefile.CheckDirectory(dir) == nil {
		t.Fatal("changed an existing insecure directory")
	}
}
