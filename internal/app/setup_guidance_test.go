package app

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

func TestSetupPortableCommands(t *testing.T) {
	for _, test := range []struct {
		windows        bool
		path, expected string
	}{
		{false, "/home/dev/Kim's site", `./sahara start --site '/home/dev/Kim'"'"'s site'`},
		{true, `C:\Users\Dev\Kim's 站点`, `.\sahara.exe start --site 'C:\Users\Dev\Kim''s 站点'`},
		{false, "name\nline", ""},
	} {
		if actual := setupCommand(test.windows, "start", test.path); actual != test.expected {
			t.Fatalf("command %q want %q", actual, test.expected)
		}
	}
	bin, err := os.Executable()
	if err != nil || !setupInsideProgram(filepath.Join(filepath.Dir(bin), "default-site")) {
		t.Fatal("expected nested path notice")
	}
	root := wizardTestRoot(t)
	site := wizardSite(t)
	var out bytes.Buffer
	args := []string{"setup", "--site", root, "--control-port", fmt.Sprint(site.Control), "--http-port", fmt.Sprint(site.HTTP), "--ssh-port", fmt.Sprint(site.SSH)}
	if err := Run(t.Context(), args, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"doctor", "start", "status"} {
		if !strings.Contains(out.String(), setupCommand(runtime.GOOS == "windows", op, root)) {
			t.Fatal("missing program-directory instructions", op)
		}
	}
	if strings.Contains(out.String(), "--site .") {
		t.Fatal("portable installation assumed PATH")
	}
	out.Reset()
	if err := showSetupNext(&out, root, true); err != nil || strings.Contains(out.String(), "doctor --site") ||
		!strings.Contains(out.String(), setupCommand(runtime.GOOS == "windows", "start", root)) {
		t.Fatal("wizard terminal instructions")
	}
}

func TestExistingSiteMenuRequiresExplicitSelection(t *testing.T) {
	root, site := testLocalSite(t)
	root, err := storage.CanonicalDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	hub, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	for _, key := range []string{"HOME", "LOCALAPPDATA", "XDG_STATE_HOME"} {
		t.Setenv(key, base)
	}
	missing := filepath.Join(base, "missing")
	before := storageFiles(t, root)
	launched := 0
	launch := func(_ context.Context, args []string, _ io.Writer, _ io.Writer) error {
		launched++
		if len(args) != 2 || args[0] != "--site" || args[1] != root {
			t.Fatal("unexpected launch arguments", args)
		}
		return nil
	}
	run := func(input string, wantErr bool) string {
		t.Helper()
		var out bytes.Buffer
		err := existingSiteMenu(t.Context(), bufio.NewReader(strings.NewReader(input)), &out, io.Discard, launch)
		if (err != nil) != wantErr {
			t.Fatalf("menu returned %v", err)
		}
		msg := out.String() + fmt.Sprint(err)
		for _, secret := range []string{hub.AuditKey, hub.AdminToken, hub.ApproverToken} {
			if secret != "" && strings.Contains(msg, secret) {
				t.Fatal("credential in console output")
			}
		}
		return msg
	}
	for _, bad := range []string{missing, base, ".", "..", "relative dir", root + string(os.PathSeparator) + ".", root + " --site other", `\\server\unavailable`,
		"--site " + root, root + "\t", "\"" + root + "\" extra", strings.Repeat("x", 5000)} {
		run(bad+"\n3\nyes\n", true)
	}
	link := filepath.Join(t.TempDir(), "linked")
	if os.Symlink(root, link) == nil {
		run(link+"\n3\nyes\n", true)
	}
	run("\n", false)
	run(root+"\n\n", false)
	run(root+"\n3\n", true)
	run(root+"\n3\n\n", false)
	run(root+"\n3\nno\n", false)
	run(root+"\n3\nyes --site other\n", false)
	run(root+"\ninvalid\n", true)
	if msg := run(root+"\n1\n", true); strings.Contains(msg, "本机控制台") {
		t.Fatal("stopped site offered login")
	}
	if msg := run(root+"\n2\n", false); !strings.Contains(msg, "停机检查通过") {
		t.Fatal("missing result")
	}
	if launched != 0 {
		t.Fatal("unexpected start before confirmation")
	}
	if msg := run("\""+root+"\"\r\n3\r\nyes\r\n", false); launched != 1 || !strings.Contains(msg, root) || !strings.Contains(msg, "登录启动") || !strings.Contains(msg, "本机控制台") {
		t.Fatal("confirmed valid site did not launch")
	}
	if entries, err := os.ReadDir(base); err != nil || len(entries) != 0 || !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("menu changed the default path or selected site")
	}
}

func TestExistingSiteMenuRefusesOldAndRetired(t *testing.T) {
	old, err := storage.CanonicalDirectory(previousTestSite(t))
	if err != nil {
		t.Fatal(err)
	}
	root, _ := testLocalSite(t)
	root, err = storage.CanonicalDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	start := func(root string) error {
		return existingSiteMenu(t.Context(), bufio.NewReader(strings.NewReader(root+"\n3\nyes\n")), io.Discard, io.Discard, func(context.Context, []string, io.Writer, io.Writer) error {
			t.Fatal("launched invalid site")
			return nil
		})
	}
	before := storageFiles(t, old)
	if err := start(old); err == nil || !strings.Contains(err.Error(), "site-upgrade") || !maps.Equal(before, storageFiles(t, old)) {
		t.Fatal("old site accepted or modified")
	}
	current, err := selectExistingSite(root)
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, retiredPrefix+strings.Repeat("a", 64))
	if err := privatefile.Mkdir(marker); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(start(root), errSiteRetired) || !errors.Is(current.check(), errSiteRetired) || privatefile.CheckDirectory(marker) != nil {
		t.Fatal("retired site accepted or its marker changed")
	}
}
