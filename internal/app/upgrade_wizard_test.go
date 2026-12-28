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
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
)

func wizardPreviousSite(t *testing.T) (string, localSite) {
	t.Helper()
	root, err := filepath.EvalSymlinks(previousTestSite(t))
	if err != nil {
		t.Fatal("unavailable prior test installation")
	}
	s, err := readLocalSite(root)
	if err != nil {
		t.Fatal("unavailable prior test site")
	}
	return root, s
}

func upgradeTrial(ctx context.Context, answers string, out io.Writer) *upgradeWizard {
	return &upgradeWizard{backupWizard: backupWizard{ctx: ctx, in: bufio.NewReader(strings.NewReader(answers)), out: out}}
}

func TestUpgradeWizardRoundTrip(t *testing.T) {
	home := backupTestHome(t)
	root, site := wizardPreviousSite(t)
	hub, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	reg := serviceaccount.Registry{StateDir: hub.StateDir, AuditKey: hub.AuditKey}
	if _, err := reg.Issue("synthetic-monitor", serviceaccount.Monitor, filepath.Join(testPrivateParent(t), "synthetic.token"), time.Hour, time.Now()); err != nil {
		t.Fatal("failed to create synthetic service")
	}
	before := storageFiles(t, root)
	archives, keys, targets := filepath.Join(home, "原站备份 #1"), filepath.Join(home, "密钥 #2"), filepath.Join(home, "升级目录 #3")
	for _, dir := range []string{archives, keys, targets} {
		if err := privatefile.Mkdir(dir); err != nil {
			t.Fatal(err)
		}
		catalogFile(t, filepath.Join(dir, "keep"), []byte("keep"))
	}
	answers := strings.Join([]string{"2", `"` + root + `"`, "2", archives, keys, targets, "UPGRADE", ""}, "\r\n")
	var out bytes.Buffer
	w := upgradeTrial(t.Context(), answers, &out)
	if err := w.run(""); err != nil {
		t.Fatal("migration rehearsal failed", err)
	}
	if filepath.Dir(w.key) != keys || filepath.Dir(w.target) != targets || filepath.Dir(w.archive) != archives || privatefile.CheckDirectory(w.target) != nil {
		t.Fatal("incorrect destination")
	}
	for _, p := range []string{w.archive, w.key} {
		if _, err := privatefile.StatRegular(p); err != nil {
			t.Fatal("backup materials not private")
		}
	}
	if strings.TrimSuffix(filepath.Base(w.key), ".key") != filepath.Base(w.target) || strings.TrimSuffix(filepath.Base(w.archive), ".tar.age") != filepath.Base(w.target) {
		t.Fatal("recovery materials cannot be matched")
	}
	hash, err := retentionDigest(t.Context(), w.archive)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{root, w.key, w.archive, w.target, hash, "升级完成", "三张新增表为空", "未启动", "外部授权", "SIEM"} {
		if !strings.Contains(out.String(), text) {
			t.Fatal("missing operator guidance")
		}
	}
	for _, secret := range []string{hub.AuditKey, hub.AdminToken, site.NodeID, "synthetic-monitor", "synthetic-hidden", "sa1.", strings.TrimSpace(string(updateRead(t, w.key)))} {
		if secret != "" && strings.Contains(out.String(), secret) {
			t.Fatal("sensitive migration output")
		}
	}
	for _, dir := range []string{archives, keys, targets} {
		if string(updateRead(t, filepath.Join(dir, "keep"))) != "keep" {
			t.Fatal("unrelated output modified")
		}
	}
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("old installation changed")
	}
	testDoctor(t, w.target, true)
	waitSiteStopped(t, w.target, site)
	waitSiteStopped(t, root, site)
	r := catalogCommand(t, errCatalogReview, "--directory", archives, "--key-dir", keys, "--check", "full", "--sha256", hash)
	if r.Verified != 1 || r.Items[0].Schema != previousSiteSchema || len(r.Groups) != 1 || r.Groups[0].Current != "" {
		t.Fatal("old recovery point incorrectly classified")
	}
}

func TestUpgradeWizardCancellationAndScope(t *testing.T) {
	home := backupTestHome(t)
	old, site := wizardPreviousSite(t)
	before := storageFiles(t, old)
	for _, answer := range []string{"\n", "1\n\n", "1\nYES\n", "1\nupgrade\n"} {
		var text bytes.Buffer
		w := upgradeTrial(t.Context(), answer, &text)
		if w.run(old) != nil || !strings.Contains(text.String(), "已取消升级") || w.writing {
			t.Fatal("cancellation not respected")
		}
	}
	current, _ := backupTestSite(t)
	if err := upgradeTrial(t.Context(), "1\nUPGRADE\n", io.Discard).run(current); err == nil || !strings.Contains(err.Error(), "无需迁移") {
		t.Fatal("current source was accepted")
	}
	for _, arg := range [][]string{{"--site", "relative"}, {"--site", old, "--yes"}, {"--output", old}, {"--key", old}} {
		if runUpgradeWizard(t.Context(), arg, io.Discard) == nil {
			t.Fatal("unsafe invocation accepted")
		}
	}
	if !errors.Is(Run(t.Context(), []string{"upgrade-wizard", "--site", old}, io.Discard, io.Discard), errUpgradeTerminal) ||
		!errors.Is(RunUpgradeWizardMenu(t.Context(), bufio.NewReader(strings.NewReader("1\n1\nUPGRADE\n")), io.Discard), errUpgradeTerminal) {
		t.Fatal("redirected wizard accepted")
	}
	var help bytes.Buffer
	if Run(t.Context(), []string{"upgrade-wizard", "--help"}, &help, io.Discard) != nil || !strings.Contains(help.String(), "ABS_DIR") {
		t.Fatal("help unavailable")
	}
	if err := upgradeTrial(t.Context(), "2\nrelative\n", io.Discard).run(""); !errors.Is(err, errBackupLocation) {
		t.Fatal("relative path accepted")
	}
	for _, target := range []string{filepath.Join(home, "archives"), old, filepath.Join(old, "inside")} {
		answers := "2\n" + filepath.Join(home, "archives") + "\n" + filepath.Join(home, "keys") + "\n" + target + "\nUPGRADE\n"
		if err := upgradeTrial(t.Context(), answers, io.Discard).run(old); err == nil {
			t.Fatal("nested or overlapping destination accepted")
		}
	}
	lock, err := lockSupervisor(old, true)
	if err != nil {
		t.Fatal("cannot hold private lease")
	}
	err = upgradeTrial(t.Context(), "1\nUPGRADE\n", io.Discard).run(old)
	lock()
	if !errors.Is(err, errBackupStopped) {
		t.Fatal("active supervisor ignored")
	}
	l, err := net.Listen("tcp4", site.address("sensor"))
	if err != nil {
		t.Fatal("cannot hold synthetic listener")
	}
	err = upgradeTrial(t.Context(), "1\nUPGRADE\n", io.Discard).run(old)
	l.Close()
	if !errors.Is(err, errBackupStopped) {
		t.Fatal("active listener ignored")
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 || !maps.Equal(before, storageFiles(t, old)) {
		t.Fatal("pre-confirmation mutation")
	}
	catalogFile(t, filepath.Join(old, "control", "control.db-wal"), []byte("synthetic"))
	snapshot := storageFiles(t, old)
	if err := upgradeTrial(t.Context(), "1\nUPGRADE\n", io.Discard).run(old); !errors.Is(err, errUpgradeScope) || !maps.Equal(snapshot, storageFiles(t, old)) {
		t.Fatal("unclean site accepted or modified")
	}
}

func TestUpgradeWizardLateChanges(t *testing.T) {
	for _, kind := range []string{"source", "destination", "replaced-parent", "interrupt"} {
		t.Run(kind, func(t *testing.T) {
			home := backupTestHome(t)
			root, _ := wizardPreviousSite(t)
			if kind == "replaced-parent" {
				for _, label := range []string{"Backups", "Keys", "Upgrades"} {
					if err := privatefile.Mkdir(backupSuggestedDir(label)); err != nil {
						t.Fatal(err)
					}
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			w := upgradeTrial(ctx, "1\nUPGRADE\n", io.Discard)
			trigger := false
			w.out = backupTestOutput(func(text []byte) {
				if !bytes.Contains(text, []byte("输入 UPGRADE")) {
					return
				}
				trigger = true
				// At the confirmation prompt neither site nor supervisor is held.
				release, err := holdAccessLease(root)
				if err != nil {
					t.Fatal("prompt retained source lease")
				}
				release()
				switch kind {
				case "source":
					stamp := time.Now().Add(-time.Hour)
					if os.Chtimes(filepath.Join(root, "site.json"), stamp, stamp) != nil {
						t.Fatal("cannot simulate change")
					}
				case "destination":
					if privatefile.Mkdir(filepath.Dir(w.key)) != nil {
						t.Fatal("cannot simulate conflict")
					}
					catalogFile(t, w.key, []byte("keep"))
				case "replaced-parent":
					parent := filepath.Dir(w.archive)
					if err := os.Rename(parent, filepath.Join(home, "archives-prior")); err != nil || privatefile.Mkdir(parent) != nil {
						t.Fatal("cannot simulate replaced archive folder")
					}
				case "interrupt":
					cancel()
				}
			})
			if err := w.run(root); err == nil || !trigger || w.writing {
				t.Fatal("late change ignored")
			}
			got := storageFiles(t, home)
			if kind == "destination" {
				if len(got) != 1 || string(updateRead(t, w.key)) != "keep" {
					t.Fatal("racing destination changed")
				}
			} else if len(got) != 0 {
				t.Fatal("late change created files")
			}
		})
	}
}

func TestUpgradeWizardReviewAndRetry(t *testing.T) {
	home := backupTestHome(t)
	root, site := wizardPreviousSite(t)
	old := storageFiles(t, root)
	w := upgradeTrial(t.Context(), "1\nUPGRADE\n", io.Discard)
	changed := false
	var transcript bytes.Buffer
	w.out = backupTestOutput(func(raw []byte) {
		transcript.Write(raw)
		if !bytes.Contains(raw, []byte("已写入升级副本")) {
			return
		}
		next, err := site.roleConfig(w.target, "control")
		if err != nil {
			t.Fatal("missing new control")
		}
		reg := serviceaccount.Registry{StateDir: next.StateDir, AuditKey: next.AuditKey}
		if _, err := reg.Issue("synthetic-drift", serviceaccount.Monitor, filepath.Join(testPrivateParent(t), "test.token"), time.Hour, time.Now()); err != nil {
			t.Fatal("cannot simulate authorization drift")
		}
		changed = true
	})
	err := w.run(root)
	if !changed || !errors.Is(err, errUpgradeReview) || !strings.Contains(err.Error(), "新一轮") || strings.Contains(transcript.String(), "升级完成") {
		t.Fatal("post-migration authorization drift not caught", err)
	}
	retained := storageFiles(t, home)
	if _, ok := retained[w.key]; !ok {
		t.Fatal("key lost")
	}
	if _, ok := retained[w.archive]; !ok {
		t.Fatal("backup lost")
	}
	again := upgradeTrial(t.Context(), "1\nUPGRADE\n", io.Discard)
	if err := again.run(root); err != nil || again.target == w.target || again.archive == w.archive || again.key == w.key {
		t.Fatal("retry failed to use new names", err)
	}
	after := storageFiles(t, home)
	for file, original := range retained {
		if original != after[file] {
			t.Fatal("retry changed existing material")
		}
	}
	if !maps.Equal(old, storageFiles(t, root)) {
		t.Fatal("retry changed old site")
	}
	waitSiteStopped(t, w.target, site)
	waitSiteStopped(t, again.target, site)
}

func TestUpgradeWizardInterruptedPublication(t *testing.T) {
	backupTestHome(t)
	root, site := wizardPreviousSite(t)
	before := storageFiles(t, root)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var out bytes.Buffer
	w := upgradeTrial(ctx, "1\nUPGRADE\n", backupTestOutput(func(raw []byte) {
		out.Write(raw)
		if bytes.Contains(raw, []byte("已写入升级副本")) {
			cancel()
		}
	}))
	err := w.run(root)
	if ctx.Err() == nil || err == nil || !strings.Contains(err.Error(), "已中断") || strings.Contains(out.String(), "升级完成") {
		t.Fatal("interrupted publication neither isolated nor diagnosed")
	}
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("interruption changed source")
	}
	if summary := runSnapshotTest(t, true, "verify", "--input", w.archive, "--key", w.key); summary.Schema != previousSiteSchema {
		t.Fatal("lost rollback material on interruption")
	}
	waitSiteStopped(t, w.target, site)
	waitSiteStopped(t, root, site)
}
