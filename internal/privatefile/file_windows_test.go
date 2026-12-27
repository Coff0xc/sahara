package privatefile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// Only an empty, isolated test fixture is given a non-private ACL.
func allowOtherReaders(t *testing.T, path string) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	setFixtureDACL(t, path, "D:P(A;;FA;;;"+user.User.Sid.String()+")(A;;FR;;;WD)")
}

func setFixtureDACL(t *testing.T, path, descriptor string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(descriptor)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

func TestOwnerRightsInPrivatePythonState(t *testing.T) {
	root, err := MkdirTemp(t.TempDir(), "owner-")
	if err != nil {
		t.Fatal(err)
	}
	const owner = "D:P(A;OICI;FA;;;S-1-3-4)(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	setFixtureDACL(t, root, owner)
	path := filepath.Join(root, "synthetic.db")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := CheckDatabase(path); err != nil {
		t.Fatal(err)
	}
	setFixtureDACL(t, root, owner+"(A;;FR;;;WD)")
	if err := CheckDatabase(path); !errors.Is(err, errNotPrivate) {
		t.Fatalf("OWNER RIGHTS must not hide a separate public grant: %v", err)
	}
}

func TestRefusePublicDatabaseOrCompanions(t *testing.T) {
	for _, affected := range []string{"directory", "db", "db-shm", "db-wal", "db-journal"} {
		t.Run(affected, func(t *testing.T) {
			root, err := MkdirTemp(t.TempDir(), "private-")
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "db")
			if err := PrepareDatabase(path); err != nil {
				t.Fatal(err)
			}
			name := root
			if affected != "directory" {
				name = filepath.Join(root, affected)
				if err := WriteExclusive(name, nil); err != nil {
					t.Fatal(err)
				}
			}
			allowOtherReaders(t, name)
			if err := PrepareDatabase(path); !errors.Is(err, errNotPrivate) {
				t.Fatalf("non-private %s accepted: %v", affected, err)
			}
			if affected == "directory" {
				// Even within an existing broad directory an exclusive file
				// must have its own protected DACL.
				config := filepath.Join(root, ".env")
				if err := WriteExclusive(config, nil); err != nil {
					t.Fatal(err)
				}
				if _, err := StatRegular(config); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("database created despite directory refusal")
				}
			}
		})
	}
}
