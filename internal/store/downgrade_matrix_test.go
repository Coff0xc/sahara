package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
)

// Exercise independently pinned historical programs. These do not substitute
// for the separately requested schema 7 executable in source_rules_test.go.
func TestControlSchemaDowngradeMatrix(t *testing.T) {
	if os.Getenv("SAHARA_TEST_SCHEMA_MATRIX") != "1" {
		t.Skip("opt in with SAHARA_TEST_SCHEMA_MATRIX=1 and pinned test binaries")
	}
	labels := []string{"11", "15", "22"}
	if os.Getenv("SAHARA_TEST_SCHEMA_HISTORY") == "1" {
		labels = []string{"11", "12", "13", "14", "15", "16", "17", "18", "19", "19_alt", "20", "21", "22"}
	}
	for _, label := range labels {
		t.Run("schema"+label, func(t *testing.T) {
			version, _ := strconv.Atoi(strings.TrimSuffix(label, "_alt"))
			prefix := "SAHARA_V" + strings.ToUpper(label) + "_"
			path, pin := os.Getenv(prefix+"BINARY"), os.Getenv(prefix+"SHA256")
			if version == 22 {
				pin = "f83258866ff6e46b11601a2c608add57062fc311b2fea1ca88ecc810e33a59a4"
			}
			if !filepath.IsAbs(path) || strings.HasPrefix(filepath.ToSlash(path), "//") || len(pin) != 64 {
				t.Fatalf("provide a pinned local program using %sBINARY and its independently verified digest", prefix)
			}
			binary := previousReleaseCopy(t, path, pin)
			work := previousReleaseDirectory(t)
			if version == 22 {
				result, err := previousReleaseCommand(t, binary, work, "version", "--json")
				var reply struct {
					Schema int `json:"control_schema"`
				}
				if err != nil || json.Unmarshal(result, &reply) != nil || reply.Schema != version {
					t.Fatal("previous preview schema mismatch")
				}
				// verify-audit in this preview is read-only. Exercise its own
				// setup on private loopback addresses, without starting a site.
				site := filepath.Join(work, "site")
				args := []string{"setup", "--site", site, "--json"}
				for _, flag := range []string{"--control-port", "--http-port", "--ssh-port"} {
					listener, err := net.Listen("tcp4", "127.0.0.1:0")
					if err != nil {
						t.Fatal("cannot reserve isolated setup port")
					}
					defer listener.Close()
					args = append(args, flag, strconv.Itoa(listener.Addr().(*net.TCPAddr).Port))
				}
				if _, err := previousReleaseCommand(t, binary, work, args...); err != nil {
					t.Fatal("preview could not create its isolated database")
				}
				checkDatabaseVersion(t, filepath.Join(site, "control", "control.db"), version, false)
			} else {
				// The historical verify-audit command initialized a real
				// empty control.db on first open.
				if _, err := previousReleaseCommand(t, binary, work, "verify-audit", "--state-dir", work); err != nil {
					t.Fatal("failed legacy control initialization")
				}
				checkDatabaseVersion(t, filepath.Join(work, "control.db"), version, label == "19_alt")
			}
			t.Logf("confirmed original schema %d binary_sha256=%s", version, pin)
			checkOlderReleaseRefusal(t, binary, version)
		})
	}
}

func previousReleaseDirectory(t *testing.T) string {
	t.Helper()
	work := filepath.Join(t.TempDir(), "isolated")
	if privatefile.Mkdir(work) != nil {
		t.Fatal("cannot create isolated historical test directory")
	}
	return work
}

// Hash the exact bytes copied to an exclusive file, then verify the installed
// copy before execution. Keep memory usage bounded across many old programs.
func previousReleaseCopy(t *testing.T, path, pin string) string {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > 128<<20 {
		t.Fatal("invalid legacy test executable")
	}
	binary := filepath.Join(previousReleaseDirectory(t), "previous")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal("cannot read historical test program")
	}
	copyFile, err := privatefile.CreateExclusive(binary)
	if err != nil {
		file.Close()
		t.Fatal("cannot stage historical test program")
	}
	digest := sha256.New()
	n, err := io.Copy(io.MultiWriter(copyFile, digest), io.LimitReader(file, fi.Size()+1))
	if errors.Join(err, file.Close(), copyFile.Close()) != nil || n != fi.Size() || hex.EncodeToString(digest.Sum(nil)) != pin {
		t.Fatal("legacy program does not match expected digest")
	}
	if runtime.GOOS != "windows" && os.Chmod(binary, 0700) != nil {
		t.Fatal("isolated program unavailable")
	}
	file, err = os.Open(binary)
	if err != nil {
		t.Fatal("cannot check isolated program")
	}
	digest.Reset()
	n, err = io.Copy(digest, io.LimitReader(file, fi.Size()+1))
	if errors.Join(err, file.Close()) != nil || n != fi.Size() || hex.EncodeToString(digest.Sum(nil)) != pin {
		t.Fatal("isolated program digest mismatch")
	}
	return binary
}

func previousReleaseCommand(t *testing.T, executable, work string, args ...string) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = work
	cmd.Env = []string{"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "WINDIR=" + os.Getenv("WINDIR"),
		"TEMP=" + work, "TMP=" + work, "TMPDIR=" + work, "HOME=" + work, "USERPROFILE=" + work, "LOCALAPPDATA=" + work}
	if args[0] != "setup" {
		cmd.Env = append(cmd.Env,
			"TRAP_ADMIN_TOKEN="+strings.Repeat("a", 48), "TRAP_SENSOR_TOKEN="+strings.Repeat("s", 48),
			"TRAP_PRIVACY_KEY="+strings.Repeat("p", 48), "TRAP_AUDIT_KEY="+strings.Repeat("u", 48))
	}
	raw, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatal("previous release check timed out")
	}
	return raw, err
}

func checkDatabaseVersion(t *testing.T, path string, expected int, alternate bool) {
	t.Helper()
	for _, suffix := range []string{"-wal", "-journal"} {
		if info, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) && (err != nil || !info.Mode().IsRegular() || info.Size() != 0) {
			t.Fatal("cannot inspect control schema with outstanding journal")
		}
	}
	dsn, err := sqliteutil.DSN(path, url.Values{"mode": {"ro"}, "immutable": {"1"}, "_pragma": {"query_only(ON)", "trusted_schema(OFF)"}})
	if err != nil {
		t.Fatal("invalid test database location")
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal("cannot open test database")
	}
	defer db.Close()
	var version int
	if err := db.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&version); err != nil || version != expected {
		t.Fatalf("expected schema %d, found %d", expected, version)
	}
	if expected < 22 {
		var empty bool
		if db.QueryRowContext(t.Context(), "SELECT NOT EXISTS(SELECT 1 FROM events) AND NOT EXISTS(SELECT 1 FROM audit)").Scan(&empty) != nil || !empty {
			t.Fatal("historical control fixture was not empty")
		}
	}
	if expected == 19 {
		// e84fa18 introduced revocations. 9bf8c0f independently added
		// recovery pairing under the same user_version.
		var revocations, pairs bool
		if db.QueryRowContext(t.Context(), `SELECT
			EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='workflow_handoff_revocations'),
			EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='recovery_pair')`).Scan(&revocations, &pairs) != nil ||
			revocations == alternate || pairs != alternate {
			t.Fatal("wrong historical schema 19 branch")
		}
	}
}

func checkOlderDatabase(t *testing.T, binary, path string, version int) {
	t.Helper()
	checkDatabaseVersion(t, path, SchemaVersion, false)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal("could not record current control before refusal")
	}
	args := []string{"verify-audit", "--state-dir", filepath.Dir(path)}
	marker := "unsupported database schema"
	if version == 22 {
		// This preview switched verify-audit to read-only. Use its restore
		// preflight, which rejects an unsupported version before any write.
		args = []string{"control-recovery-verify", "--database", path}
		marker = "schema"
	}
	output, err := previousReleaseCommand(t, binary, previousReleaseDirectory(t), args...)
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 1 || !strings.Contains(string(output), marker) {
		t.Fatalf("schema %d did not reject schema %d for the expected reason", version, SchemaVersion)
	}
	checkDatabaseVersion(t, path, SchemaVersion, false)
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, data) {
		t.Fatal("previous release changed the main database")
	}
}
