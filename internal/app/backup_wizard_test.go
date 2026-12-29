package app

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
)

func backupTestHome(t *testing.T) string {
	t.Helper()
	home := testPrivateParent(t)
	for _, k := range []string{"LOCALAPPDATA", "HOME", "XDG_STATE_HOME", "USERPROFILE"} {
		t.Setenv(k, home)
	}
	return home
}

func backupTestSite(t *testing.T) (string, localSite) {
	t.Helper()
	root, site := testLocalSite(t)
	dir, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	return dir, site
}

func exerciseBackup(t *testing.T, root, text string, out io.Writer) (*backupWizard, error) {
	t.Helper()
	w := &backupWizard{ctx: t.Context(), in: bufio.NewReader(strings.NewReader(text)), out: out}
	return w, w.run(root)
}

func TestBackupWizardRoundTrip(t *testing.T) {
	home := backupTestHome(t)
	root, site := backupTestSite(t)
	hub, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	source := storageFiles(t, root)
	archiveDir := filepath.Join(home, "站点归档 #1")
	keyDir := filepath.Join(home, "独立密钥 #2")
	var out bytes.Buffer
	w, err := exerciseBackup(t, "", "1\r\n2\r\n\""+root+"\"\r\n2\r\n"+archiveDir+"\r\n"+keyDir+"\r\nBACKUP\r\n", &out)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(w.archive) != archiveDir || filepath.Dir(w.key) != keyDir ||
		strings.TrimSuffix(filepath.Base(w.key), ".key") != strings.TrimSuffix(filepath.Base(w.archive), ".tar.age") {
		t.Fatal("files outside selected locations or mismatched basename")
	}
	for _, p := range []string{w.archive, w.key} {
		if _, err := privatefile.StatRegular(p); err != nil || privatefile.CheckDirectory(filepath.Dir(p)) != nil {
			t.Fatal("backup material not private")
		}
	}
	digest, err := retentionDigest(t.Context(), w.archive)
	if err != nil || !strings.Contains(out.String(), digest) || !strings.Contains(out.String(), "备份和独立核验完成") {
		t.Fatal("missing independent archive check")
	}
	// Matching time, file count and schema do not establish that the archive
	// contains the full inventory that was reviewed before backup.
	expected := *w.before
	checked := checkedBackup{manifest: expected}
	different := expected
	different.Files = append([]siteEntry(nil), expected.Files...)
	different.Files[0].Hash = strings.Repeat("0", 64)
	if !checked.matches(expected) || checked.matches(different) {
		t.Fatal("backup review accepted a different inventory with the same metadata")
	}
	materials := storageFiles(t, home)
	if len(materials) != 2 || !maps.Equal(source, storageFiles(t, root)) {
		t.Fatal("unexpected backup output or source mutation")
	}
	keyBytes, err := os.ReadFile(w.key)
	if err != nil {
		t.Fatal(err)
	}
	archiveInput := "\"" + w.archive + "\"\n\"" + w.key + "\"\n"
	if _, err := exerciseBackup(t, filepath.Join(home, "lost-original"), "2\n"+archiveInput, &out); err != nil ||
		!strings.Contains(out.String(), "site-access-proof") || !strings.Contains(out.String(), "无法证明当前授权") {
		t.Fatal("independent verification needs no original site and must disclose limits", err)
	}
	if _, err := exerciseBackup(t, root, "3\n"+archiveInput+"1\n\n", &out); err != nil || !strings.Contains(out.String(), "已取消") {
		t.Fatal("restore did not cancel", err)
	}
	copies := filepath.Join(home, "Sahara-Copies")
	if _, err := os.Lstat(copies); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cancelled restore created a parent")
	}
	if _, err := exerciseBackup(t, root, "3\n"+archiveInput+"1\nRESTORE\n", &out); err != nil || !strings.Contains(out.String(), "试恢复完成") {
		t.Fatal("failed strict rehearsal", err)
	}
	phase := func(label string) int64 {
		m := regexp.MustCompile(regexp.QuoteMeta(label) + " ([0-9]+) ms").FindStringSubmatch(out.String())
		if len(m) != 2 {
			t.Fatalf("missing restore timing for %s", label)
		}
		ms, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return ms
	}
	if phase("Restore through offline verification") < phase("Restore preflight and write")+phase("Comparison") {
		t.Fatal("restore duration failed to include verification")
	}
	children, err := os.ReadDir(copies)
	if err != nil || len(children) != 1 || !children[0].IsDir() || !strings.HasPrefix(children[0].Name(), "sahara-") {
		t.Fatal("missing isolated copy")
	}
	target := filepath.Join(copies, children[0].Name())
	testDoctor(t, target, true)
	waitSiteStopped(t, target, site)
	if !maps.Equal(source, storageFiles(t, root)) || materials[w.archive] != storageFiles(t, archiveDir)[w.archive] ||
		materials[w.key] != storageFiles(t, keyDir)[w.key] {
		t.Fatal("restoring modified the source or archive")
	}
	beforeCopy := storageFiles(t, copies)
	reg := serviceaccount.Registry{StateDir: hub.StateDir, AuditKey: hub.AuditKey}
	if _, err := reg.Issue("synthetic-monitor", serviceaccount.Monitor, filepath.Join(testPrivateParent(t), "monitor.token"), time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	next := filepath.Join(home, "unapproved-copy")
	changed := storageFiles(t, root)
	if _, err := exerciseBackup(t, root, "3\n"+archiveInput+"2\n"+next+"\nRESTORE\n", &out); !errors.Is(err, errBackupAccess) {
		t.Fatal("authorization drift must prevent publication", err)
	}
	if _, err := os.Lstat(next); !errors.Is(err, os.ErrNotExist) || !maps.Equal(beforeCopy, storageFiles(t, copies)) || !maps.Equal(changed, storageFiles(t, root)) {
		t.Fatal("drift wrote a copy or changed an existing site")
	}
	wrong := filepath.Join(keyDir, "wrong.key")
	runSnapshotTest(t, true, "keygen", "--key", wrong)
	if _, err := exerciseBackup(t, "", "2\n"+w.archive+"\n"+wrong+"\n", &out); !errors.Is(err, errBackupVerify) {
		t.Fatal("wrong key accepted", err)
	}
	for _, secret := range []string{strings.TrimSpace(string(keyBytes)), hub.AuditKey, hub.AdminToken, hub.ApproverToken, site.NodeID, "synthetic-monitor", "sa1."} {
		if secret != "" && strings.Contains(out.String(), secret) {
			t.Fatal("secret or principal in transcript")
		}
	}
	waitSiteStopped(t, root, site)
}

func TestBackupWizardUnavailableSuggestions(t *testing.T) {
	home := backupTestHome(t)
	root, _ := backupTestSite(t)
	occupied := filepath.Join(home, "Sahara-Keys")
	if err := privatefile.WriteExclusive(occupied, []byte("keep")); err != nil {
		t.Fatal(err)
	}
	before := storageFiles(t, root)
	var out bytes.Buffer
	for _, answer := range []string{"", "1"} {
		out.Reset()
		_, err := exerciseBackup(t, root, "1\n"+answer+"\n", &out)
		if answer == "" && err != nil || answer == "1" && !errors.Is(err, errBackupChoice) {
			t.Fatal("invalid suggestion accepted", err)
		}
		if !strings.Contains(out.String(), "建议目录不可用") || strings.Contains(out.String(), "使用以下建议目录") ||
			!strings.Contains(out.String(), "2  自选目录") || !strings.Contains(out.String(), "独立子目录") {
			t.Fatal("missing actionable fallback")
		}
		if entries, err := os.ReadDir(home); err != nil || len(entries) != 1 {
			t.Fatal("suggestion preflight changed destination")
		}
	}
	// Choosing the normal restore folder for backups must also hide that
	// folder when the user subsequently rehearses the restore.
	archives, keys := filepath.Join(home, "Sahara-Copies"), filepath.Join(home, "其他密钥 #1")
	out.Reset()
	w, err := exerciseBackup(t, root, "1\n2\n"+archives+"\n"+keys+"\nBACKUP\n", &out)
	if err != nil || filepath.Dir(w.archive) != archives || filepath.Dir(w.key) != keys || !strings.Contains(out.String(), "备份和独立核验完成") {
		t.Fatal("alternate destinations failed", err)
	}
	out.Reset()
	custom := filepath.Join(home, "新副本 #2")
	w.in = bufio.NewReader(strings.NewReader("2\n" + custom + "\n"))
	folders, err := w.folders("Copies")
	if err != nil || len(folders) != 1 || folders[0].path != custom || !folders[0].create || !strings.Contains(out.String(), "建议目录不可用") || strings.Contains(out.String(), "使用以下建议目录") {
		t.Fatal("overlapping suggestion offered for restore", err)
	}
	if _, err := os.Lstat(custom); !os.IsNotExist(err) || string(updateRead(t, occupied)) != "keep" || !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("planning changed a site, custom destination or prior file")
	}
}

func TestBackupWizardRejectsUnattendedOrUnsafe(t *testing.T) {
	home := backupTestHome(t)
	root, site := backupTestSite(t)
	before := storageFiles(t, root)
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"backup-wizard", "--site", root}, &out, io.Discard); !errors.Is(err, errBackupTerminal) || out.Len() != 0 {
		t.Fatal("redirected CLI", err)
	}
	if err := RunBackupWizardMenu(t.Context(), bufio.NewReader(strings.NewReader("1\n1\n1\nBACKUP\n")), &out); !errors.Is(err, errBackupTerminal) || out.Len() != 0 {
		t.Fatal("redirected menu", err)
	}
	for _, args := range [][]string{{"--site", "relative"}, {"--site", root, "--force"}, {"--key", "synthetic"}} {
		if err := runBackupWizard(t.Context(), args, &out); err == nil || errors.Is(err, errBackupTerminal) {
			t.Fatal("invalid argument accepted")
		}
	}
	for _, text := range []string{"\n", "1\n\n", "1\n1\n\n", "1\n1\nyes\n", "1\n1\nbackup\n"} {
		out.Reset()
		if _, err := exerciseBackup(t, root, text, &out); err != nil || !strings.Contains(out.String(), "已取消") {
			t.Fatal("missing deliberate confirmation", err)
		}
	}
	one := filepath.Join(home, "one")
	for _, text := range []string{"", "1", "0\n", "1\t\n", strings.Repeat("1", 5000) + "\n", "1\n1\nBACKUP", "1\n2\nrelative\n", "1\n2\n" + one + "\n" + one + "\nBACKUP\n", "1\n2\n" + filepath.Join(root, "control") + "\n" + one + "\nBACKUP\n", "2\n" + filepath.Join(home, "one.tar.age") + "\n" + filepath.Join(home, "one.key") + "\n"} {
		if _, err := exerciseBackup(t, root, text, io.Discard); err == nil {
			t.Fatal("unsafe or incomplete interaction accepted")
		}
	}
	release, err := holdAccessLease(root)
	if err != nil {
		t.Fatal(err)
	}
	_, err = exerciseBackup(t, root, "1\n1\nBACKUP\n", io.Discard)
	release()
	if !errors.Is(err, errBackupStopped) {
		t.Fatal("failed to reject active lease", err)
	}
	listener, err := net.Listen("tcp4", site.address("control"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = exerciseBackup(t, root, "1\n1\nBACKUP\n", io.Discard)
	listener.Close()
	if !errors.Is(err, errBackupStopped) {
		t.Fatal("failed to reject occupied port", err)
	}
	t.Run("temporary directory inside site", func(t *testing.T) {
		for _, key := range []string{"TEMP", "TMP", "TMPDIR"} {
			t.Setenv(key, root)
		}
		if _, err := exerciseBackup(t, root, "1\n1\nBACKUP\n", io.Discard); !errors.Is(err, errBackupTemp) {
			t.Fatal("temporary directory in site", err)
		}
	})
	if items, err := os.ReadDir(home); err != nil || len(items) != 0 || !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("cancelled or invalid input caused writes")
	}
	waitSiteStopped(t, root, site)
}

type backupTestOutput func(p []byte)

func (f backupTestOutput) Write(p []byte) (int, error) { f(p); return len(p), nil }

func TestBackupWizardInterruptAndCollision(t *testing.T) {
	home := backupTestHome(t)
	root, site := backupTestSite(t)
	before := storageFiles(t, root)
	r, p := io.Pipe()
	defer r.Close()
	defer p.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	prompt := make(chan struct{}, 1)
	w := backupWizard{ctx: ctx, in: bufio.NewReader(r), out: backupTestOutput(func(_ []byte) { prompt <- struct{}{} })}
	done := make(chan error, 1)
	go func() { done <- w.run(root) }()
	<-prompt
	cancel()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "已中断") {
			t.Fatal("cancellation reported success")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("prompt blocked on cancelled context")
	}
	p.Close()
	if items, err := os.ReadDir(home); err != nil || len(items) != 0 {
		t.Fatal("interrupted prompt wrote data")
	}

	ctx2, stop := context.WithCancel(t.Context())
	defer stop()
	interrupted := backupWizard{ctx: ctx2, in: bufio.NewReader(strings.NewReader("1\n1\nBACKUP\n")), out: backupTestOutput(func(b []byte) {
		if bytes.Contains(b, []byte("密钥已单独创建")) {
			stop()
		}
	})}
	if err := interrupted.run(root); err == nil || !strings.Contains(err.Error(), "已中断") {
		t.Fatal("interruption after key generation reported success", err)
	}
	if _, err := privatefile.StatRegular(interrupted.key); err != nil {
		t.Fatal("generated key was removed")
	}
	if _, err := os.Lstat(interrupted.archive); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("interrupted backup published")
	}
	keyBefore := storageFiles(t, filepath.Dir(interrupted.key))
	var collision backupWizard
	collision.ctx = t.Context()
	collision.in = bufio.NewReader(strings.NewReader("1\n1\nBACKUP\n"))
	collision.out = backupTestOutput(func(b []byte) {
		if bytes.Contains(b, []byte("输入 BACKUP")) {
			if err := privatefile.WriteExclusive(collision.archive, []byte("existing")); err != nil {
				t.Fatal(err)
			}
		}
	})
	if err := collision.run(root); !errors.Is(err, errBackupLocation) {
		t.Fatal("output conflict", err)
	}
	if b, err := os.ReadFile(collision.archive); err != nil || string(b) != "existing" || !maps.Equal(keyBefore, storageFiles(t, filepath.Dir(interrupted.key))) || !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("overwrote prior files or generated unintended key")
	}
	archives, keys := filepath.Join(home, "new-archives"), filepath.Join(home, "new-keys")
	prior := filepath.Join(home, "archives-prior")
	moving := backupWizard{ctx: t.Context(), in: bufio.NewReader(strings.NewReader("1\n2\n" + archives + "\n" + keys + "\nBACKUP\n"))}
	moving.out = backupTestOutput(func(raw []byte) {
		if bytes.Contains(raw, []byte("密钥已单独创建")) {
			if err := os.Rename(archives, prior); err != nil || privatefile.Mkdir(archives) != nil {
				t.Fatal("cannot replace synthetic archive folder after key creation")
			}
		}
	})
	if err := moving.run(root); !errors.Is(err, errBackupChanged) {
		t.Fatal("replaced archive folder accepted", err)
	}
	if _, err := privatefile.StatRegular(moving.key); err != nil {
		t.Fatal("key from failed backup was not preserved")
	}
	for _, path := range []string{moving.archive, filepath.Join(prior, filepath.Base(moving.archive))} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("archive was published despite an unconfirmed destination")
		}
	}
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("rejected backup changed source")
	}
	waitSiteStopped(t, root, site)
}

func TestBackupWizardFolderIdentityAndPermissions(t *testing.T) {
	home := backupTestHome(t)
	one := filepath.Join(home, "one")
	two := filepath.Join(one, "nested")
	if separateBackupPaths(one, two) || separateBackupPaths(two, one) || separateBackupPaths(one, one) {
		t.Fatal("locations overlap")
	}
	planned, err := planBackupFolder(one)
	if err != nil || !planned.create {
		t.Fatal(err)
	}
	if err := privatefile.Mkdir(one); err != nil {
		t.Fatal(err)
	}
	if err := planned.prepare(t.Context()); !errors.Is(err, errBackupChanged) {
		t.Fatal("directory appeared after confirmation", err)
	}
	existing, err := planBackupFolder(one)
	if err != nil || existing.create || os.Rename(one, filepath.Join(home, "one-prior")) != nil || privatefile.Mkdir(one) != nil {
		t.Fatal("cannot replace an existing synthetic folder")
	}
	if err := existing.prepare(t.Context()); !errors.Is(err, errBackupChanged) {
		t.Fatal("existing folder replaced after confirmation", err)
	}
	parent := filepath.Join(home, "parent")
	if err := privatefile.Mkdir(parent); err != nil {
		t.Fatal(err)
	}
	newDir, err := planBackupFolder(filepath.Join(parent, "child"))
	if err != nil || !newDir.create || os.Rename(parent, filepath.Join(home, "parent-prior")) != nil || privatefile.Mkdir(parent) != nil {
		t.Fatal("cannot replace planned fresh folder parent")
	}
	if _, err := newDir.prepared(t.Context()); !errors.Is(err, errBackupChanged) {
		t.Fatal("new folder created under changed parent", err)
	}
	for _, dir := range []string{newDir.path, filepath.Join(home, "parent-prior", "child")} {
		if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("unconfirmed parent received new folder")
		}
	}
	fresh, err := planBackupFolder(filepath.Join(home, "fresh"))
	if err != nil || !fresh.create {
		t.Fatal("cannot plan new folder", err)
	}
	prepared, err := fresh.prepared(t.Context())
	if err != nil || prepared.create || os.Rename(prepared.path, filepath.Join(home, "fresh-prior")) != nil || privatefile.Mkdir(prepared.path) != nil {
		t.Fatal("cannot prepare and replace a freshly created folder", err)
	}
	if err := prepared.check(t.Context()); !errors.Is(err, errBackupChanged) {
		t.Fatal("prepared directory identity lost", err)
	}
	link := filepath.Join(home, "alias")
	if os.Symlink(one, link) == nil {
		if _, err := planBackupFolder(link); err == nil {
			t.Fatal("accepted redirected directory")
		}
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(one, 0755); err != nil {
			t.Fatal(err)
		}
		if _, err := planBackupFolder(one); err == nil {
			t.Fatal("accepted nonprivate directory")
		}
	}
}
