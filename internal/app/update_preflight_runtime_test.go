package app

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

// Run only the pinned tool (or freshly built local CLI). Never execute a
// signed fixture. Keep the synthetic personal home separate from the program.
func preflightExecutable(t *testing.T, exe, home, work string, ok bool, hidden []string, args ...string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	configureSiteCommand(cmd)
	cmd.Dir = work
	cmd.Env = []string{"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "WINDIR=" + os.Getenv("WINDIR"),
		"TMPDIR=" + work, "TEMP=" + work, "TMP=" + work, "USERPROFILE=" + home, "HOME=" + home, "LOCALAPPDATA=" + home,
		"XDG_STATE_HOME=" + home, "XDG_CONFIG_HOME=" + home}
	var diag bytes.Buffer
	cmd.Stderr = &diag
	raw, err := cmd.Output()
	if ctx.Err() != nil || cmd.ProcessState == nil || (err == nil) != ok || !ok && cmd.ProcessState.ExitCode() != 1 {
		code := -1
		if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
		}
		t.Fatalf("isolated %s child exit=%d", args[0], code)
	}
	if args[0] == "update" {
		text := string(raw) + diag.String()
		for _, value := range append(hidden, home, work, exe, "synthetic-hidden", "TRAP_", "127.0.0.1", "本机 #1", "私密备份") {
			if value != "" && strings.Contains(text, value) {
				t.Fatal("candidate printed private input")
			}
		}
	}
	return raw
}

func TestUpdatePreflightExecutable(t *testing.T) {
	if testing.Short() {
		t.Skip("real local executable")
	}
	if (os.Getenv("SAHARA_TEST_SITE_EXECUTABLE") == "") != (os.Getenv("SAHARA_TEST_SITE_SHA256") == "") {
		t.Fatal("pin the CLI and digest together")
	}
	exe := testSiteExecutable(t)
	home, work := backupTestHome(t), testPrivateParent(t)
	root, err := personalSitePath()
	if err != nil || !snapshotUnder(home, root) {
		t.Fatal("cannot isolate personal site")
	}
	if err := privatefile.MkdirAll(filepath.Dir(root)); err != nil {
		t.Fatal(err)
	}
	call := func(ok bool, hidden []string, args ...string) []byte {
		t.Helper()
		return preflightExecutable(t, exe, home, work, ok, hidden, args...)
	}
	call(false, nil, "update", "preflight", "--personal", "--json")
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("read-only operation created a site")
	}
	func() {
		args := []string{"setup", "--site", root, "--node-id", "synthetic-hidden", "--require-evidence-approval", "--json"}
		for _, flag := range []string{"--control-port", "--http-port", "--ssh-port"} {
			l := wizardPort(t)
			defer l.Close()
			args = append(args, flag, strconv.Itoa(l.Addr().(*net.TCPAddr).Port))
		}
		call(true, nil, args...)
	}()
	site, err := readLocalSite(root)
	if err != nil {
		t.Fatal("synthetic profile not ready")
	}
	hub, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal("cannot validate test role")
	}
	before := storageFiles(t, home)
	f := newUpdateFixture(t)
	trust, err := filepath.EvalSymlinks(f.trust)
	if err != nil {
		t.Fatal(err)
	}
	cache, versions := filepath.Join(home, "future cache"), filepath.Join(home, "future versions")
	hidden := []string{hub.AdminToken, hub.ApproverToken, hub.AuditKey, trust, f.pin}
	var r preflightReport
	raw := call(true, hidden, "update", "preflight", "--personal", "--json")
	if json.Unmarshal(raw, &r) != nil || r.SiteSchema != store.SchemaVersion || r.Status != "site_only" || r.Changed || r.Authorized {
		t.Fatal("candidate overstated personal preflight")
	}
	args := []string{"update", "preflight", "--site", root, "--cache", cache, "--root", versions, "--head", "new", "--trust", trust, "--trust-sha256"}
	raw = call(true, hidden, append(args, f.pin)...)
	if !bytes.Contains(raw, []byte("未登记")) || !bytes.Contains(raw, []byte("签名稳定版")) {
		t.Fatal("missing delivery guidance")
	}
	raw = call(false, hidden, append(args, strings.Repeat("0", 64), "--json")...)
	if json.Unmarshal(raw, &r) != nil || r.Status != "blocked" || r.Changed || r.Authorized || r.Trust != "unavailable" {
		t.Fatal("candidate accepted a bad trust anchor")
	}
	if raw := call(false, hidden, "update", "preflight", "--site", root, "--confirm"); len(raw) != 0 {
		t.Fatal("confirmation accepted")
	}
	if !maps.Equal(before, storageFiles(t, home)) {
		t.Fatal("candidate changed personal files")
	}
	for _, path := range []string{cache, versions} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatal("candidate wrote a directory")
		}
	}
}
