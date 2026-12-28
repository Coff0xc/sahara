package app

import (
	"context"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"golang.org/x/sys/windows"
)

func TestBackupWizardWindowsRejectsSharedDirectory(t *testing.T) {
	home := backupTestHome(t)
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	desc, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")(A;;FR;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	attrs := windows.SecurityAttributes{SecurityDescriptor: desc}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	shared := filepath.Join(home, "Sahara-Keys")
	name, err := windows.UTF16PtrFromString(shared)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.CreateDirectory(name, &attrs); err != nil {
		t.Fatal(err)
	}
	root, _ := backupTestSite(t)
	if _, err := exerciseBackup(t, root, "1\n1\nBACKUP\n", io.Discard); err == nil {
		t.Fatal("accepted shared key directory")
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 1 || len(storageFiles(t, shared)) != 0 || privatefile.CheckDirectory(shared) == nil {
		t.Fatal("created an output or altered an existing ACL")
	}
}

// Explicit opt-in. There is no real desktop console and no shell here.
func TestBackupWizardWindowsConsole(t *testing.T) {
	if os.Getenv("SAHARA_BACKUP_WIZARD_CONSOLE") != "1" {
		t.Skip("set SAHARA_BACKUP_WIZARD_CONSOLE=1 to run isolated ConPTY automation")
	}
	if windows.NewLazySystemDLL("kernel32.dll").NewProc("CreatePseudoConsole").Find() != nil {
		t.Fatal("Windows ConPTY is unavailable")
	}
	binary := testSiteExecutable(t)
	home := backupTestHome(t)
	root, err := personalSitePath()
	if err != nil || !snapshotUnder(home, root) || !separateBackupPaths(home, filepath.Dir(binary)) || privatefile.CheckDirectory(home) != nil {
		t.Fatal("synthetic home not selected")
	}
	for _, label := range []string{"Backups", "Keys", "Copies"} {
		if !snapshotUnder(home, backupSuggestedDir(label)) {
			t.Fatal("unisolated test destination")
		}
	}
	env := []string{"LOCALAPPDATA=" + home, "SystemRoot=" + os.Getenv("SystemRoot"), "TEMP=" + home, "TMP=" + home, "USERPROFILE=" + home, "WINDIR=" + os.Getenv("WINDIR")}
	child := func(args ...string) *exec.Cmd {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		t.Cleanup(cancel)
		cmd := exec.CommandContext(ctx, binary, args...)
		configureSiteCommand(cmd)
		cmd.Env, cmd.Dir = env, home
		return cmd
	}
	if err := privatefile.MkdirAll(filepath.Dir(root)); err != nil {
		t.Fatal(err)
	}
	func() {
		args := []string{"setup", "--site", root, "--json"}
		for _, flag := range []string{"--control-port", "--http-port", "--ssh-port"} {
			l := wizardPort(t)
			defer l.Close()
			args = append(args, flag, strconv.Itoa(l.Addr().(*net.TCPAddr).Port))
		}
		if err := child(args...).Run(); err != nil {
			t.Fatal(err)
		}
	}()
	before := storageFiles(t, root)
	piped := child("backup-wizard")
	piped.Stdin = strings.NewReader("1\n1\n1\nBACKUP\n")
	if raw, err := piped.CombinedOutput(); err == nil || !strings.Contains(string(raw), errBackupTerminal.Error()) {
		t.Fatal("piped backup did not fail closed")
	}
	launch := backupKeypress{"直接回车退出", "9"}
	finish := backupKeypress{"按回车退出", ""}
	menu := backupTestConsole(t, binary, home, env, nil, launch, backupKeypress{"直接回车取消", "1"},
		backupKeypress{"指定已有站点", "1"}, backupKeypress{"自选目录", "1"}, backupKeypress{"输入 BACKUP", "BACKUP"}, finish)
	if !strings.Contains(menu, "备份和独立核验完成") {
		t.Fatal("menu omitted backup result")
	}
	onlyFile := func(name string) string {
		p := filepath.Join(home, "Sahara-"+name)
		items, err := os.ReadDir(p)
		if err != nil || len(items) != 1 || items[0].IsDir() {
			t.Fatal("expected exactly one " + name + " file")
		}
		return filepath.Join(p, items[0].Name())
	}
	archive, key := onlyFile("Backups"), onlyFile("Keys")
	hash, err := retentionDigest(t.Context(), archive)
	if err != nil || !strings.Contains(menu, hash) {
		t.Fatal("missing archive receipt")
	}
	materials := storageFiles(t, home)
	dropArchive := backupKeypress{"输入备份文件完整路径", archive}
	dropKey := backupKeypress{"输入独立保管的密钥文件", key}
	verify := backupTestConsole(t, binary, home, env, nil, launch, backupKeypress{"直接回车取消", "2"}, dropArchive, dropKey, finish)
	if !strings.Contains(verify, hash) || !strings.Contains(verify, "site-access-proof") || !maps.Equal(materials, storageFiles(t, home)) {
		t.Fatal("independent console verification")
	}
	copies := filepath.Join(home, "自选副本 #1")
	restore := backupTestConsole(t, binary, home, env, []string{"backup-wizard", "--site", root},
		backupKeypress{"直接回车取消", "3"}, dropArchive, dropKey, backupKeypress{"自选目录", "2"},
		backupKeypress{"输入存放试恢复副本", copies}, backupKeypress{"输入 RESTORE", "RESTORE"})
	if !strings.Contains(restore, "试恢复完成") || !strings.Contains(restore, hash) {
		t.Fatal("missing successful strict rehearsal")
	}
	entries, err := os.ReadDir(copies)
	if err != nil || len(entries) != 1 || !entries[0].IsDir() {
		t.Fatal("expected a single isolated restore")
	}
	dest := filepath.Join(copies, entries[0].Name())
	runSnapshotTest(t, true, "verify", "--input", archive, "--key", key)
	if err := child("site-access-check", "--current", root, "--restored", dest, "--archive", archive, "--key", key, "--strict").Run(); err != nil {
		t.Fatal("strict CLI reconciliation", err)
	}
	if materials[archive] != storageFiles(t, filepath.Dir(archive))[archive] || materials[key] != storageFiles(t, filepath.Dir(key))[key] {
		t.Fatal("console modified original archive or key")
	}
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("menu changed original")
	}
	testDoctor(t, root, true)
	testDoctor(t, dest, true)
}
