package main

import (
	"bytes"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

func gatewayControlFixture(t *testing.T) string {
	t.Helper()
	// The gateway loads process configuration before its writer preflight.
	// Exercise only the synthetic state and restore inherited settings after
	// the test, rather than accidentally consulting a user's configuration.
	for _, entry := range os.Environ() {
		name, _, ok := strings.Cut(entry, "=")
		if ok && strings.HasPrefix(strings.ToUpper(name), "TRAP_") {
			t.Setenv(name, "")
			if err := os.Unsetenv(name); err != nil {
				t.Fatal("cannot isolate gateway configuration")
			}
		}
	}
	work := t.TempDir()
	t.Chdir(work)
	root := filepath.Join(work, "data")
	if err := privatefile.Mkdir(root); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRAP_STATE_DIR", "")
	t.Setenv("TRAP_AUDIT_KEY", strings.Repeat("k", 48))
	t.Setenv("TRAP_PRIVACY_KEY", strings.Repeat("p", 48))
	return root
}

func assertGatewayRejectsControl(t *testing.T, root, hint string) {
	t.Helper()
	path := filepath.Join(root, "control.db")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	port, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer port.Close()
	old := os.Args
	defer func() { os.Args = old }()
	os.Args = []string{"sahara-gateway", "--render", "--state-dir", root}
	if err := run(); err != nil {
		t.Fatal("render should not open a control writer", err)
	}
	for _, flags := range [][]string{{"--state-dir", root}, nil} {
		os.Args = append([]string{"sahara-gateway", "--listen", port.Addr().String()}, flags...)
		if err := run(); err == nil || !strings.Contains(err.Error(), hint) {
			t.Fatal("wrong gateway startup result", err)
		}
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("gateway modified the old database")
		}
		now, err := os.Stat(path)
		if err != nil || !os.SameFile(info, now) || !info.ModTime().Equal(now.ModTime()) {
			t.Fatal("gateway replaced or touched the original")
		}
		if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 {
			t.Fatal("gateway created new state")
		}
	}
}

func TestGatewayRejectsPreviousControlWithoutWriting(t *testing.T) {
	for _, test := range []struct {
		name, hint string
		version    int
	}{
		{"previous", "control-upgrade", 22},
		{"legacy", "control schema is incompatible", 21},
		{"future", "cannot confirm control schema", store.SchemaVersion + 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := gatewayControlFixture(t)
			path := filepath.Join(root, "control.db")
			db, err := store.Open(t.Context(), path, strings.Repeat("k", 48))
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.DB.ExecContext(t.Context(), "PRAGMA user_version="+strconv.Itoa(test.version))
			if err = errors.Join(err, db.Close()); err != nil {
				t.Fatal(err)
			}
			assertGatewayRejectsControl(t, root, test.hint)
		})
	}
}

func TestGatewayRejectsUnconfirmedControlWithoutWriting(t *testing.T) {
	root := gatewayControlFixture(t)
	if err := privatefile.WriteExclusive(filepath.Join(root, "control.db"), []byte("synthetic invalid SQLite data")); err != nil {
		t.Fatal(err)
	}
	assertGatewayRejectsControl(t, root, "cannot confirm control schema")
}
