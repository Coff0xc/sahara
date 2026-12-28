package app

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func runtimeStatusTest(t *testing.T, root string, ready bool) siteRuntimeStatus {
	t.Helper()
	var out bytes.Buffer
	err := runSiteStatus(t.Context(), []string{"--site", root, "--json"}, &out, io.Discard)
	var status siteRuntimeStatus
	if (err == nil) != ready || json.Unmarshal(out.Bytes(), &status) != nil || status.Ready != ready || len(status.Roles) != 3 {
		t.Fatal("unexpected runtime status", out.String(), err)
	}
	for _, s := range []string{"offline-1", "synthetic-hidden", t.Name(), root} {
		if strings.Contains(out.String(), s) {
			t.Fatal("status exposed private details")
		}
	}
	return status
}

func runtimeTLSFixture(t *testing.T, root string) {
	t.Helper()
	s := httptest.NewTLSServer(http.NotFoundHandler())
	pair := s.TLS.Certificates[0]
	s.Close()
	raw, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := privatefile.WriteExclusive(filepath.Join(root, "control", "tls.key"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})); err != nil {
		t.Fatal(err)
	}
	for _, role := range localRoles {
		dir := filepath.Join(root, role)
		if err := privatefile.WriteExclusive(filepath.Join(dir, "cert.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, ".env")
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.ReplaceAll(body, []byte("http://127.0.0.1:"), []byte("https://127.0.0.1:"))
		extra := "TRAP_CONTROL_CA=cert.pem\n"
		if role == "control" {
			extra = "TRAP_CONTROL_TLS_CERT=cert.pem\nTRAP_CONTROL_TLS_KEY=tls.key\n"
		}
		if err := os.WriteFile(path, append(body, extra...), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

type startedSiteWriter struct{ ready chan struct{} }

func (w *startedSiteWriter) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte("Ctrl+C")) {
		close(w.ready)
	}
	return len(b), nil
}

func waitSiteStopped(t *testing.T, root string, site localSite) {
	t.Helper()
	deadline := time.Now().Add(35 * time.Second)
	for time.Now().Before(deadline) {
		allFree := true
		for _, role := range localRoles {
			if roleOwnership(root, role) != "unmanaged_or_stopped" {
				allFree = false
			}
		}
		if allFree {
			unlock, err := lockSiteManifest(root, true)
			if err == nil {
				release, err := reserveSite(site)
				unlock()
				if err == nil {
					release()
					return
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("child process, managed lock or listener remained after supervisor exit")
}

func testSiteExecutable(t *testing.T) string {
	t.Helper()
	binary := os.Getenv("SAHARA_TEST_SITE_EXECUTABLE")
	if binary != "" {
		// Exercise the supplied candidate in a test guest with no Go toolchain.
		// Pin its bytes, not just a version name shared by multiple previews.
		info, err := os.Lstat(binary)
		if err != nil || !filepath.IsAbs(binary) || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 128<<20 {
			t.Fatal("invalid site test program")
		}
		raw, err := os.ReadFile(binary)
		sum := sha256.Sum256(raw)
		pin := os.Getenv("SAHARA_TEST_SITE_SHA256")
		if err != nil || hex.EncodeToString(sum[:]) != pin {
			t.Fatal("site test program digest mismatch")
		}
		// A pinned executable directly in TEMP would make every synthetic
		// home a program subdirectory. Mirror only the checked bytes into a
		// private sibling of the fixtures. Normal guest installs stay in place.
		programDir, dirErr := filepath.EvalSymlinks(filepath.Dir(binary))
		tempDir, tempErr := filepath.EvalSymlinks(os.TempDir())
		if dirErr != nil || tempErr != nil {
			t.Fatal("cannot verify test installation layout")
		}
		if snapshotUnder(programDir, tempDir) {
			binary = filepath.Join(siteSnapshotFolder(t), "sahara")
			if runtime.GOOS == "windows" {
				binary += ".exe"
			}
			if err := privatefile.WriteExclusive(binary, raw); err != nil {
				t.Fatal("cannot stage private test installation")
			}
			if runtime.GOOS != "windows" {
				if err := os.Chmod(binary, 0700); err != nil {
					t.Fatal("cannot make isolated test program executable")
				}
			}
			if hash, err := retentionDigest(t.Context(), binary); err != nil || hash != pin {
				t.Fatal("installed test program digest mismatch")
			}
			t.Log("isolated installation verified")
		}
	} else {
		binary = filepath.Join(siteSnapshotFolder(t), "sahara")
		if runtime.GOOS == "windows" {
			binary += ".exe"
		}
		build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "../../cmd/sahara")
		build.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
		configureSiteCommand(build)
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build local executable: %v %s", err, out)
		}
	}
	return binary
}
