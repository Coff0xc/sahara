package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

// The child creates a private loopback profile but never starts it. No
// ambient profile, site secret or inherited proxy is passed to the process.
func TestSiteBackupsExecutable(t *testing.T) {
	if testing.Short() {
		t.Skip("real local executable")
	}
	if (os.Getenv("SAHARA_TEST_SITE_EXECUTABLE") == "") != (os.Getenv("SAHARA_TEST_SITE_SHA256") == "") {
		t.Fatal("provide a pinned program together with its digest")
	}
	exe := testSiteExecutable(t)
	home, work := testPrivateParent(t), testPrivateParent(t)
	root := filepath.Join(home, "synthetic site")
	vault, keys := filepath.Join(home, "Sahara-Backups"), filepath.Join(home, "Sahara-Keys")
	for _, d := range []string{vault, keys} {
		if err := privatefile.Mkdir(d); err != nil {
			t.Fatal("private console fixture unavailable")
		}
	}
	archive, key := filepath.Join(vault, "fixture-secret.tar.age"), filepath.Join(keys, "fixture-secret.key")
	env := []string{"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "WINDIR=" + os.Getenv("WINDIR"),
		"TMPDIR=" + work, "TEMP=" + work, "TMP=" + work, "USERPROFILE=" + home, "HOME=" + home, "LOCALAPPDATA=" + home}
	call := func(ok bool, args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, args...)
		configureSiteCommand(cmd)
		cmd.Env, cmd.Dir = env, work
		var diag bytes.Buffer
		cmd.Stderr = &diag
		raw, err := cmd.Output()
		if ctx.Err() != nil || cmd.ProcessState == nil || (err == nil) != ok || !ok && cmd.ProcessState.ExitCode() != 1 {
			code := -1
			if cmd.ProcessState != nil {
				code = cmd.ProcessState.ExitCode()
			}
			t.Fatalf("catalog child %s failed exit=%d", args[0], code)
		}
		if args[0] == "site-backups" {
			catalogPrivacy(t, string(raw)+diag.String(), home, work, archive, key, strings.TrimSpace(string(updateRead(t, key))))
		}
		return raw
	}
	func() {
		args := []string{"setup", "--site", root, "--require-evidence-approval", "--json"}
		for _, flag := range []string{"--control-port", "--http-port", "--ssh-port"} {
			l := wizardPort(t)
			defer l.Close()
			args = append(args, flag, strconv.Itoa(l.Addr().(*net.TCPAddr).Port))
		}
		call(true, args...)
	}()
	call(true, "site-snapshot", "keygen", "--key", key)
	call(true, "site-snapshot", "create", "--site", root, "--key", key, "--output", archive)
	hash, err := retentionDigest(t.Context(), archive)
	if err != nil {
		t.Fatal("test archive unavailable")
	}
	before := storageFiles(t, home)
	run := func(ok bool, args ...string) catalogReport {
		t.Helper()
		var r catalogReport
		raw := call(ok, append([]string{"site-backups", "--personal", "--json"}, args...)...)
		if json.Unmarshal(raw, &r) != nil || r.Format != "sahara-site-backups-v1" || r.Signature || r.Release || r.Current || len(r.Items) != 1 || r.Items[0].Digest != hash {
			t.Fatal("invalid or unsafe candidate output")
		}
		return r
	}
	if r := run(true); r.Check != "list" || r.Items[0].Match != "not_supplied" || r.Items[0].Site != "not_run" || r.Items[0].Decryption != "not_run" {
		t.Fatal("listing overstated confidence")
	}
	if r := run(true, "--check", "decrypt", "--sha256", hash); r.Decrypted != 1 || r.Verified != 0 || r.Items[0].Match != "matched" {
		t.Fatal("decryption coverage")
	}
	if r := run(true, "--check", "full", "--sha256", hash, "--max-age", "1h"); r.Verified != 1 || r.Status != "ok" || len(r.Groups) != 1 || r.Groups[0].Current != "D1-001" || r.AgeSeconds != 3600 {
		t.Fatal("full coverage")
	}
	if r := run(false, "--check", "full", "--sha256", strings.Repeat("0", 64)); r.Status != "review" || r.Decrypted != 0 || r.Missing != 1 || r.Items[0].Status != "excluded" {
		t.Fatal("unselected archive opened")
	}
	text := call(true, "site-backups", "--directory", vault, "--key", key, "--check", "full")
	if !bytes.Contains(text, []byte(hash)) || !bytes.Contains(text, []byte("整站核验通过")) || !bytes.Contains(text, []byte("未验证签名")) {
		t.Fatal("incomplete human guidance")
	}
	if !maps.Equal(before, storageFiles(t, home)) {
		t.Fatal("candidate changed original site or materials")
	}
	if entries, err := os.ReadDir(work); err != nil || len(entries) != 0 {
		t.Fatal("private staging data remains")
	}
}

func TestSiteBackupsReadOnlyAndLinks(t *testing.T) {
	root := testPrivateParent(t)
	path := filepath.Join(root, "fixture-secret.tar.age")
	catalogFile(t, path, []byte("inventory-only"))
	if runtime.GOOS != "windows" {
		// Only these newly created fixture paths are changed. The scanner
		// itself must not request directory write permission.
		if err := os.Chmod(path, 0400); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(root, 0500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(root, 0700); err != nil {
				t.Error("fixture teardown unavailable")
			}
		})
	}
	before := storageFiles(t, root)
	if r := catalogCommand(t, nil, "--directory", root); r.Items[0].Status != "listed" || !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("read-only inventory unavailable")
	}
	links := testPrivateParent(t)
	other := filepath.Join(testPrivateParent(t), "private")
	catalogFile(t, other, []byte("fixture-secret"))
	if err := os.Link(other, filepath.Join(links, "hardlink.tar.age")); err == nil {
		r := catalogCommand(t, errCatalogReview, "--directory", links)
		if r.Items[0].Status != "archive_unavailable" || r.Items[0].Digest != "" {
			t.Fatal("hard link followed")
		}
	}
	alias := filepath.Join(testPrivateParent(t), "link")
	if os.Symlink(root, alias) == nil {
		r := catalogCommand(t, errCatalogReview, "--directory", alias)
		if len(r.Items) != 0 || r.Dirs[0].Status != "directory_unavailable" {
			t.Fatal("redirected backup directory scanned")
		}
	}
	if runtime.GOOS != "windows" {
		wide := testPrivateParent(t)
		if os.Chmod(wide, 0755) != nil {
			t.Fatal("cannot create synthetic public folder")
		}
		r := catalogCommand(t, errCatalogReview, "--directory", wide)
		if r.Dirs[0].Status != "directory_unavailable" {
			t.Fatal("public directory accepted")
		}
		info, err := os.Stat(wide)
		if err != nil || info.Mode().Perm() != 0755 {
			t.Fatal("scanner changed existing permissions")
		}
	}
}

func TestSiteBackupsChangingInputs(t *testing.T) {
	for _, kind := range []string{"archive", "key", "new_file", "size_limit"} {
		t.Run(kind, func(t *testing.T) {
			dir, keys := testPrivateParent(t), testPrivateParent(t)
			name := "fixture-secret.tar.age"
			path := filepath.Join(dir, name)
			catalogFile(t, path, []byte("synthetic"))
			key := catalogKey(t, keys, "fixture-secret")
			o, err := parseCatalogOptions([]string{"--directory", dir, "--check", "decrypt", "--key-dir", keys})
			if err != nil {
				t.Fatal(err)
			}
			s := catalogScan{opts: o, budget: maxCatalogBytes}
			if kind == "size_limit" {
				s.budget = 1
			}
			if err := s.discover(t.Context()); err != nil {
				t.Fatal(err)
			}
			s.entries = []catalogInput{s.inspect(t.Context(), 0, "D1-001", name)}
			switch kind {
			case "new_file":
				catalogFile(t, filepath.Join(dir, "second.tar.age"), []byte("synthetic"))
			case "archive", "key":
				if kind == "key" {
					path = key
				}
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				stamp := info.ModTime().Add(-time.Hour)
				if err := os.Chtimes(path, stamp, stamp); err != nil {
					t.Fatal(err)
				}
			}
			r, err := s.finish(t.Context())
			if err != nil || r.Status != "review" || r.Failed != 1 || r.Items[0].Digest != "" || len(r.Groups) != 0 {
				t.Fatal("unstable or oversize result retained")
			}
			code := r.Items[0].Status
			if kind == "size_limit" && code != "size_limit" || kind == "new_file" && code != "directory_changed" || kind != "size_limit" && kind != "new_file" && code != "inputs_changed" && code != "directory_changed" {
				t.Fatal("unexpected change classification", code)
			}
		})
	}
}

func TestSiteBackupsWithdrawChangedPoint(t *testing.T) {
	root, _ := backupTestSite(t)
	a, b := testPrivateParent(t), testPrivateParent(t)
	key := catalogKey(t, testPrivateParent(t), "fixture-secret")
	newPath := filepath.Join(a, "latest.tar.age")
	oldPath := filepath.Join(b, "earlier.tar.age")
	now := time.Now().UTC()
	latest := catalogFixture(t, root, key, newPath, now.Add(-time.Minute))
	earlier := catalogFixture(t, root, key, oldPath, now.Add(-time.Hour))
	o, err := parseCatalogOptions([]string{"--directory", a, "--directory", b, "--check", "full", "--key", key, "--sha256", latest, "--sha256", earlier})
	if err != nil {
		t.Fatal(err)
	}
	changed := false
	progress := backupTestOutput(func(line []byte) {
		if bytes.Contains(line, []byte("D2-001")) {
			// The first item already passed decryption and full validation.
			stamp := now.Add(-24 * time.Hour)
			if err := os.Chtimes(newPath, stamp, stamp); err != nil {
				t.Fatal("cannot simulate a changing archive")
			}
			changed = true
		}
	})
	r, err := scanSiteBackups(t.Context(), o, progress)
	if err != nil || !changed || r.Status != "review" || r.Verified != 1 || r.Decrypted != 1 || r.Failed != 1 ||
		len(r.MissingRefs) != 1 || r.MissingRefs[0] != 1 || len(r.Groups) != 1 || r.Groups[0].Current != "D2-001" || r.Groups[0].Latest != "D2-001" {
		t.Fatal("failed to withdraw changed recovery point while retaining stable earlier copy")
	}
	if len(r.Items) != 2 || r.Items[0].Digest != "" || r.Items[0].Created != nil || r.Items[0].Group != "" || r.Items[0].Match != "unknown" ||
		r.Items[0].Status != "inputs_changed" && r.Items[0].Status != "directory_changed" || r.Items[1].Digest != earlier {
		t.Fatal("retained a stale conclusion after input change")
	}
}

func TestSiteBackupsEnvironmentConflict(t *testing.T) {
	dir, keys := testPrivateParent(t), testPrivateParent(t)
	catalogFile(t, filepath.Join(dir, "fixture-secret.tar.age"), []byte("synthetic"))
	t.Setenv("TRAP_AIDECOY_DATABASE", "fixture-secret")
	if r := catalogCommand(t, nil, "--directory", dir); len(r.Items) != 1 || r.Items[0].Status != "listed" {
		t.Fatal("metadata listing depends on external journal configuration")
	}
	r := catalogCommand(t, errCatalogReview, "--directory", dir, "--check", "full", "--key-dir", keys)
	if len(r.Items) != 1 || r.Items[0].Status != "environment_conflict" || r.Items[0].Decryption != "not_run" || r.Items[0].Site != "not_run" || len(r.Groups) != 0 {
		t.Fatal("checking environment mistaken for key or archive failure")
	}
}

func TestSiteBackupsWorkspaceAndCancellation(t *testing.T) {
	dir := testPrivateParent(t)
	key := catalogKey(t, testPrivateParent(t), "fixture-secret")
	catalogFile(t, filepath.Join(dir, "fixture-secret.tar.age"), []byte("synthetic"))
	tmp := filepath.Join(dir, "temporary")
	if err := privatefile.Mkdir(tmp); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(v, tmp)
	}
	before := storageFiles(t, dir)
	r := catalogCommand(t, errCatalogReview, "--directory", dir, "--key", key, "--check", "full")
	if len(r.Items) != 1 || r.Items[0].Status != "workspace" || r.Items[0].Decryption != "not_run" {
		t.Fatal("overlapping workspace accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var out bytes.Buffer
	progress := backupTestOutput(func(_ []byte) { cancel() })
	if err := runSiteBackups(ctx, []string{"--directory", dir, "--check", "decrypt", "--key", key}, &out, progress); !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Fatal("interrupted catalog returned success")
	}
	if !maps.Equal(before, storageFiles(t, dir)) {
		t.Fatal("preflight or interruption changed private inputs")
	}
	if err := runSiteBackups(t.Context(), []string{"--help"}, io.Discard, io.Discard); err != nil {
		t.Fatal("help unavailable")
	}
}
