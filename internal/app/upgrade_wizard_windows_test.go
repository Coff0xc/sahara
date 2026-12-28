package app

import (
	"context"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"golang.org/x/sys/windows"
)

// The old program only performs local setup and doctor. The candidate is
// driven through an independent ConPTY, never through a user's desktop.
func TestUpgradeWizardWindowsConsole(t *testing.T) {
	if os.Getenv("SAHARA_UPGRADE_WIZARD_CONSOLE") != "1" {
		t.Skip("set SAHARA_UPGRADE_WIZARD_CONSOLE=1 with a pinned schema 22 program for private ConPTY")
	}
	if os.Getenv("SAHARA_V22_BINARY") == "" || (os.Getenv("SAHARA_TEST_SITE_EXECUTABLE") == "") != (os.Getenv("SAHARA_TEST_SITE_SHA256") == "") {
		t.Fatal("supply the original preview and provide both candidate settings if using a prebuilt candidate")
	}
	if windows.NewLazySystemDLL("kernel32.dll").NewProc("CreatePseudoConsole").Find() != nil {
		t.Fatal("isolated ConPTY unavailable")
	}
	exe := testSiteExecutable(t)
	home := backupTestHome(t)
	root, err := personalSitePath()
	if err != nil || !snapshotUnder(home, root) || !separateBackupPaths(home, filepath.Dir(exe)) || privatefile.CheckDirectory(home) != nil {
		t.Fatal("isolated test home unavailable")
	}
	for _, label := range []string{"Backups", "Keys", "Upgrades"} {
		if !snapshotUnder(home, backupSuggestedDir(label)) {
			t.Fatal("fixture destination outside private test home")
		}
	}
	if err := privatefile.MkdirAll(filepath.Dir(root)); err != nil {
		t.Fatal("test site parent unavailable")
	}
	preview := setupLegacyPreview(t, root)
	site, err := readLocalSite(root)
	if err != nil {
		t.Fatal("original profile unavailable")
	}
	hub, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal("original control unavailable")
	}
	env := []string{"LOCALAPPDATA=" + home, "SystemRoot=" + os.Getenv("SystemRoot"), "TEMP=" + home, "TMP=" + home, "USERPROFILE=" + home, "WINDIR=" + os.Getenv("WINDIR")}
	call := func(ok bool, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, args...)
		configureSiteCommand(cmd)
		cmd.Dir, cmd.Env = home, env
		if !ok {
			cmd.Stdin = strings.NewReader("1\n1\nUPGRADE\n")
		}
		raw, err := cmd.CombinedOutput()
		if ctx.Err() != nil || cmd.ProcessState == nil || (err == nil) != ok || !ok && cmd.ProcessState.ExitCode() != 1 {
			t.Fatal("unexpected private command status", args[0])
		}
		return string(raw)
	}
	before := storageFiles(t, home)
	if text := call(false, "upgrade-wizard"); !strings.Contains(text, errUpgradeTerminal.Error()) {
		t.Fatal("piped wizard reached a prompt")
	}
	args := []string{"upgrade-wizard", "--site", root}
	cancelled := backupTestConsole(t, exe, home, env, args, backupKeypress{"自选目录", "1"}, backupKeypress{"输入 UPGRADE", ""})
	if !strings.Contains(cancelled, "已取消升级") || !maps.Equal(before, storageFiles(t, home)) {
		t.Fatal("terminal cancellation changed site")
	}
	original := storageFiles(t, root)
	menu := backupTestConsole(t, exe, home, env, nil, backupKeypress{"直接回车退出", "10"}, backupKeypress{"请选择原站", "1"}, backupKeypress{"自选目录", "1"}, backupKeypress{"输入 UPGRADE", "UPGRADE"}, backupKeypress{"按回车退出", ""})
	if !strings.Contains(menu, "升级完成") || !strings.Contains(menu, "外部授权") || !strings.Contains(menu, "三张新增表为空") {
		t.Fatal("missing Windows migration receipt")
	}
	only := func(label string, dir bool) string {
		t.Helper()
		folder := backupSuggestedDir(label)
		entries, err := os.ReadDir(folder)
		if err != nil || len(entries) != 1 || entries[0].IsDir() != dir {
			t.Fatal("unexpected migration material count", label)
		}
		return filepath.Join(folder, entries[0].Name())
	}
	next, key, archive := only("Upgrades", true), only("Keys", false), only("Backups", false)
	hash, err := retentionDigest(t.Context(), archive)
	if err != nil || !strings.Contains(menu, hash) || !strings.Contains(menu, filepath.Base(next)) {
		t.Fatal("missing archive or location receipt")
	}
	for _, secret := range []string{hub.AuditKey, hub.AdminToken, hub.ApproverToken, site.NodeID, strings.TrimSpace(string(updateRead(t, key)))} {
		if secret != "" && (strings.Contains(menu, secret) || strings.Contains(cancelled, secret)) {
			t.Fatal("upgrade transcript revealed private details")
		}
	}
	call(true, "doctor", "--site", next, "--json")
	call(true, "site-snapshot", "verify", "--input", archive, "--key", key)
	rollback := filepath.Join(home, "rollback rehearsal")
	call(true, "site-snapshot", "restore", "--input", archive, "--key", key, "--restore-to", rollback, "--accept-identity-rollback")
	preview(false, "doctor", "--site", root, "--json")
	preview(false, "doctor", "--site", rollback, "--json")
	for p, want := range map[string]int{root: 22, next: 23, rollback: 22} {
		if v, err := controlBaseVersion(t.Context(), filepath.Join(p, "control", "control.db")); err != nil || v != want {
			t.Fatal("migration or recovery version mismatch")
		}
		waitSiteStopped(t, p, site)
	}
	// Repeat with explicitly selected folders in the regular interactive
	// CLI. Neither the previous result nor the rollback copy may be reused.
	before = storageFiles(t, home)
	var custom []string
	for _, name := range []string{"旧站归档 A", "独立密钥 B", "新站目录 C"} {
		custom = append(custom, filepath.Join(home, name))
	}
	text := backupTestConsole(t, exe, home, env, args, backupKeypress{"自选目录", "2"},
		backupKeypress{"输入存放备份", custom[0]}, backupKeypress{"输入存放密钥", custom[1]},
		backupKeypress{"输入存放升级后站点", custom[2]}, backupKeypress{"输入 UPGRADE", "UPGRADE"})
	if !strings.Contains(text, "升级完成") || !strings.Contains(text, "已核对人员") {
		t.Fatal("explicit console migration did not complete")
	}
	for i, d := range custom {
		files, err := os.ReadDir(d)
		if err != nil || len(files) != 1 || files[0].IsDir() != (i == 2) {
			t.Fatal("incorrect explicit migration location")
		}
		if i == 2 {
			newRoot := filepath.Join(d, files[0].Name())
			call(true, "doctor", "--site", newRoot, "--json")
			waitSiteStopped(t, newRoot, site)
		}
	}
	after := storageFiles(t, home)
	for file, original := range before {
		if after[file] != original {
			t.Fatal("explicit migration changed prior material")
		}
	}
	if !maps.Equal(original, storageFiles(t, root)) {
		t.Fatal("original 22 installation altered")
	}
}
