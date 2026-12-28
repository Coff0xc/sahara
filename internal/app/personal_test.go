package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPersonalSite(t *testing.T) {
	parent := t.TempDir()
	for _, name := range []string{"LOCALAPPDATA", "XDG_STATE_HOME", "HOME"} {
		t.Setenv(name, parent)
	}
	for _, name := range []string{"TRAP_AIDECOY_DATABASE", "TRAP_AIDECOY_GATEWAY", "TRAP_AIDECOY_EVIDENCE_KEY"} {
		t.Setenv(name, "")
	}
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"local", "--show-path"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	root := strings.TrimSpace(out.String())
	if !snapshotUnder(parent, root) || filepath.Base(root) != "personal" {
		t.Fatal("default directory")
	}
	for _, option := range []string{"--status", "--doctor"} {
		if err := Run(t.Context(), []string{"local", option}, io.Discard, io.Discard); err == nil {
			t.Fatal("missing profile unexpectedly healthy")
		}
	}
	if _, err := os.Stat(filepath.Dir(root)); !os.IsNotExist(err) {
		t.Fatal("show-path changed filesystem")
	}
	for _, args := range [][]string{{"--site", ""}, {"--site", parent}, {"--site", parent, "unexpected"}} {
		if err := runPersonal(t.Context(), args, io.Discard, io.Discard); err == nil {
			t.Fatal("accepted invalid site")
		}
	}
	var launched int
	launch := func(_ context.Context, args []string, _ io.Writer, _ io.Writer) error {
		launched++
		if len(args) != 2 || args[0] != "--site" || filepath.Base(args[1]) != "personal" {
			return errors.New("wrong site")
		}
		return nil
	}
	life, cancel := context.WithCancel(t.Context())
	defer cancel()
	link := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- personal(life, nil, wizardURLWriter{link}, io.Discard, launch) }()
	select {
	case <-link:
		cancel()
	case err := <-done:
		t.Fatal("wizard not started", err)
	case <-time.After(10 * time.Second):
		t.Fatal("no personal wizard")
	}
	if err := <-done; !errors.Is(err, context.Canceled) || launched != 0 {
		t.Fatal("unexpected site launch", err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("cancelled setup created a site")
	}
	if err := Run(t.Context(), []string{"setup", "--site", root, "--json"}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := personal(t.Context(), nil, &out, io.Discard, launch); err != nil || launched != 1 {
		t.Fatal("existing default site", err)
	}
	site, err := readLocalSite(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := site.roleConfig(root, "control")
	if err != nil || !strings.Contains(out.String(), cfg.ControlURL) || strings.Contains(out.String(), cfg.AdminToken) || !strings.Contains(out.String(), "个人密钥或管理令牌") || !strings.Contains(out.String(), filepath.Join(root, "control", ".env")) {
		t.Fatal("unexpected startup details")
	}
}

func TestPersonalReadOnlyActions(t *testing.T) {
	root, _ := testLocalSite(t)
	before := storageFiles(t, root)
	call := func(want bool, options ...string) string {
		t.Helper()
		var out bytes.Buffer
		err := personal(t.Context(), append([]string{"--site", root}, options...), &out, io.Discard, func(context.Context, []string, io.Writer, io.Writer) error {
			t.Fatal("inspection started a site")
			return nil
		})
		if (err == nil) != want || strings.Contains(out.String(), "TRAP_ADMIN_TOKEN") {
			t.Fatal("unexpected read-only result", out.String(), err)
		}
		return out.String()
	}
	call(false, "--status", "--doctor")
	call(false, "--sample", "--status")
	call(false, "--doctor", "--sample")
	call(false, "--sample=false")
	call(false, "--sample")
	call(false, "--show-path", "--status")
	call(false, "--status")
	if !strings.Contains(call(true, "--doctor"), "停机检查通过") {
		t.Fatal("missing offline result")
	}
	unlock, err := lockSupervisor(root, true)
	if err != nil {
		t.Fatal(err)
	}
	call(false, "--doctor")
	unlock()
	if got := storageFiles(t, root); len(got) != len(before) {
		t.Fatal("inspection created files")
	} else {
		for key, v := range before {
			if got[key] != v {
				t.Fatal("inspection changed a site file")
			}
		}
	}
}

func TestPersonalBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON to test the personal setup flow")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	root := wizardTestRoot(t)
	site := wizardSite(t)
	busy := wizardPort(t)
	defer busy.Close()
	link := make(chan string, 1)
	done := make(chan error, 1)
	launched := false
	go func() {
		done <- personal(ctx, []string{"--site", root}, wizardURLWriter{link}, io.Discard, func(ctx context.Context, args []string, _ io.Writer, _ io.Writer) error {
			if len(args) != 2 || args[0] != "--site" {
				return errors.New("invalid start request")
			}
			current, err := readLocalSite(args[1])
			if err != nil || current != site {
				return errors.New("invalid generated site")
			}
			launched = true
			return nil
		})
	}()
	select {
	case url := <-link:
		cmd := exec.CommandContext(ctx, python, "-I", "-B", "wizardweb/browser.py")
		cmd.Env = append(os.Environ(), "SAHARA_CHECK_PERSONAL=yes", "SAHARA_WIZARD_PREVIEW_DIR=")
		cmd.Stdin = strings.NewReader(fmt.Sprintf("%s\n%d %d %d %d\n", url, site.Control, site.HTTP, site.SSH, busy.Addr().(*net.TCPAddr).Port))
		if out, err := cmd.CombinedOutput(); err != nil {
			_, secret, _ := strings.Cut(url, "#")
			t.Fatalf("browser: %v\n%s", err, strings.ReplaceAll(string(out), secret, "[private]"))
		}
	case err := <-done:
		t.Fatal("wizard exited", err)
	case <-ctx.Done():
		t.Fatal("timeout")
	}
	select {
	case err := <-done:
		if err != nil || !launched {
			t.Fatal("personal site did not reach launch", err)
		}
	case <-ctx.Done():
		t.Fatal("personal start timed out")
	}
}
