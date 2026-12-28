package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func testPrivateParent(t *testing.T) string {
	t.Helper()
	p, err := filepath.EvalSymlinks(siteSnapshotFolder(t))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func testPrivateDir(t *testing.T, op, path, code string) privateDirReport {
	t.Helper()
	var out, diagnostic bytes.Buffer
	err := Run(t.Context(), []string{"private-dir", op, "--dir", path, "--json"}, &out, &diagnostic)
	for _, hidden := range []string{"私密备份", "KEEP-ME", "hidden-test-name", os.TempDir()} {
		if strings.Contains(out.String()+diagnostic.String()+fmt.Sprint(err), hidden) {
			t.Fatal("private directory diagnostic leaked a path")
		}
	}
	var result privateDirReport
	if json.Unmarshal(out.Bytes(), &result) != nil || result.Format != "sahara-private-dir-v1" || result.Code != code ||
		result.OK != (err == nil) || result.Action != op || result.Message == "" ||
		result.Created != (code == "created") || (result.OK && result.FreeMiB == nil) || diagnostic.Len() != 0 {
		t.Fatalf("expected %s, got %s (%v)", code, out.String(), err)
	}
	return result
}

func TestPrivateDirCreateAndInspect(t *testing.T) {
	base := testPrivateParent(t)
	p := filepath.Join(base, "hidden-test-name 新备份")
	testPrivateDir(t, "check", p, "missing")
	testPrivateDir(t, "create", p, "created")
	if privatefile.CheckDirectory(p) != nil {
		t.Fatal("private permissions missing")
	}
	if files, err := os.ReadDir(p); err != nil || len(files) != 0 {
		t.Fatal("new directory is not empty")
	}
	marker := filepath.Join(p, "KEEP-ME")
	updateWrite(t, marker, []byte("KEEP-ME"))
	before := storageFiles(t, p)
	info, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	testPrivateDir(t, "check", p, "checked")
	testPrivateDir(t, "create", p, "exists")
	testPrivateDir(t, "check", marker, "not_directory")
	testPrivateDir(t, "create", marker, "exists")
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"private-dir", "check", "--dir=" + p}, &out, io.Discard); err != nil || !strings.Contains(out.String(), "未试写") || strings.Contains(out.String(), "hidden-test-name") {
		t.Fatal("missing readable check status")
	}
	after, err := os.Lstat(p)
	if err != nil || !os.SameFile(info, after) || !info.ModTime().Equal(after.ModTime()) || after.Mode() != info.Mode() ||
		!maps.Equal(before, storageFiles(t, p)) {
		t.Fatal("read-only check or repeated create changed state")
	}
}

func TestPrivateDirRejectsUnsafeTargets(t *testing.T) {
	root := testPrivateParent(t)
	sep := string(os.PathSeparator)
	for _, name := range []string{"relative", root + sep + ".." + sep + "hidden-test-name", root + sep + "." + sep + "dir",
		root + sep + "dir" + sep, root + sep + "trailing.", root + sep + "bad\nline", root + sep + "file:key", root + sep + "*.tmp", root + sep + "bad ", `\\remote\share\hidden-test-name`} {
		testPrivateDir(t, "create", name, "path")
	}
	for _, component := range []string{".ssh", ".git", ".gnupg", ".env", "service-accounts", "Startup"} {
		testPrivateDir(t, "create", filepath.Join(root, component, "hidden-test-name"), "reserved")
	}
	testPrivateDir(t, "create", filepath.Join(root, "missing", "nested"), "missing_parent")
	if names, err := os.ReadDir(root); err != nil || len(names) > 0 {
		t.Fatal("created a parent or unexpected output")
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	testPrivateDir(t, "check", filepath.Join(filepath.Dir(binary), "hidden-test-name"), "reserved")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	next := filepath.Join(root, "hidden-test-name")
	var output bytes.Buffer
	if err := Run(ctx, []string{"private-dir", "create", "--dir", next, "--json"}, &output, io.Discard); err == nil || !strings.Contains(output.String(), "cancelled") {
		t.Fatal("ignored cancellation")
	}
	if _, err := os.Stat(next); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cancelled request created a directory")
	}
	for _, args := range [][]string{{"create", "--dir", next, "--dir", next}, {"fix", "--dir", next}, {"create", "--unknown=" + next}, {"check", "--dir"}} {
		output.Reset()
		if err := Run(t.Context(), append(append([]string{"private-dir"}, args...), "--json"), &output, io.Discard); err == nil ||
			!json.Valid(output.Bytes()) || strings.Contains(output.String(), "hidden-test-name") {
			t.Fatal("unsafe argument handling")
		}
	}
}

func TestPrivateDirRejectsManagedPaths(t *testing.T) {
	for _, name := range []string{"site.json", "control.db", "outbox.db", "role.lock", fleetNodeManifest, fleetAdminManifest, historyName, installReceiptName(1)} {
		t.Run(name, func(t *testing.T) {
			p := testPrivateParent(t)
			child := filepath.Join(p, "nested")
			if err := privatefile.Mkdir(child); err != nil {
				t.Fatal(err)
			}
			updateWrite(t, filepath.Join(p, name), []byte("KEEP-ME"))
			before := storageFiles(t, p)
			testPrivateDir(t, "check", child, "managed")
			testPrivateDir(t, "create", filepath.Join(child, "hidden-test-name"), "managed")
			if entries, err := os.ReadDir(child); err != nil || len(entries) > 0 || !maps.Equal(before, storageFiles(t, p)) {
				t.Fatal("managed state changed")
			}
		})
	}
}

func TestPrivateDirRejectsLinks(t *testing.T) {
	p := testPrivateParent(t)
	target := testPrivateParent(t)
	link := filepath.Join(p, "shortcut")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("local file system does not allow test symlinks")
	}
	testPrivateDir(t, "check", link, "link")
	testPrivateDir(t, "create", filepath.Join(link, "hidden-test-name"), "link")
	if names, err := os.ReadDir(target); err != nil || len(names) > 0 {
		t.Fatal("link target changed")
	}
}

func TestPrivateDirPreparesExports(t *testing.T) {
	root := testPrivateParent(t)
	newDir := func(name string) string {
		t.Helper()
		p := filepath.Join(root, name)
		testPrivateDir(t, "create", p, "created")
		testPrivateDir(t, "check", p, "checked")
		return p
	}
	reports := newDir("报告")
	// A cancelled self-test still persists its real redacted diagnostic.
	// Never recursively launch a test executable as a product child.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var report bytes.Buffer
	path := filepath.Join(reports, "check.self-test.json")
	err := executeSelfTest(ctx, "", path, true, &report)
	var r selfTestReport
	if err == nil || json.Unmarshal(report.Bytes(), &r) != nil || !r.Saved || r.Failure != "cancelled" || !bytes.Equal(report.Bytes(), updateRead(t, path)) {
		t.Fatal("private self-test diagnostic was not persisted")
	}
	if _, err := privatefile.StatRegular(path); err != nil {
		t.Fatal(err)
	}

	keys, archives, outputs := newDir("密钥"), newDir("备份"), newDir("迁移")
	src := previousTestSite(t)
	before := storageFiles(t, src)
	key := filepath.Join(keys, "legacy.key")
	backup := filepath.Join(archives, "old.tar.age")
	target := filepath.Join(outputs, "new")
	runSnapshotTest(t, true, "keygen", "--key", key)
	if err := Run(t.Context(), []string{"site-upgrade", "--site", src, "--key", key, "--backup", backup, "--output", target}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if verified := runSnapshotTest(t, true, "verify", "--input", backup, "--key", key); verified.Schema != 22 {
		t.Fatal("unexpected backup")
	}
	testDoctor(t, target, true)
	if !maps.Equal(before, storageFiles(t, src)) {
		t.Fatal("edited old site")
	}
	for _, p := range []string{reports, keys, archives, outputs} {
		testPrivateDir(t, "check", p, "checked")
	}
	testPrivateDir(t, "create", filepath.Join(target, "extra"), "managed")
}
