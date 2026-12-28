package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestWizardInstallBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for the private executable and Chrome fixture")
	}
	binary := testSiteExecutable(t)
	var check restartPolicy
	if check.verifyProgram(t.Context(), binary) != nil {
		t.Fatal("cannot verify synthetic candidate")
	}
	for _, outcome := range []string{"install", "cancel", "conflict"} {
		wizardInstallBrowserCase(t, python, binary, check.programHash, outcome)
	}
}

func wizardInstallBrowserCase(t *testing.T, python, binary, pin, outcome string) {
	t.Helper()
	target := filepath.Join(siteSnapshotFolder(t), "我的程序 & 版本 01")
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "wizard", "--install-dir", target, "--program-sha256", pin)
	configureSiteCommand(cmd)
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	lines, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal("cannot open private wizard output")
	}
	if cmd.Start() != nil {
		t.Fatal("cannot start synthetic wizard")
	}
	waited := false
	defer func() {
		if !waited {
			cancel()
			_ = cmd.Wait()
		}
	}()
	scanner := bufio.NewScanner(lines)
	link := ""
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "http://127.0.0.1:") {
			link = scanner.Text()
			break
		}
	}
	if link == "" {
		t.Fatal("candidate did not present a local installation link")
	}
	expectWizardInstallAbsent(t, target)
	settings, err := json.Marshal(map[string]string{
		"url": link, "target": filepath.Join(target, wizardProgramName()), "pin": pin,
		"version": control.Version, "platform": runtime.GOOS + "/" + runtime.GOARCH, "outcome": outcome,
	})
	if err != nil {
		t.Fatal("cannot build local fixture")
	}
	ui := exec.CommandContext(ctx, python, "-I", "-B", "wizardweb/install_browser.py")
	ui.Stdin = bytes.NewReader(settings)
	ui.Stderr = io.Discard
	configureSiteCommand(ui)
	if marker, err := ui.Output(); err != nil {
		t.Fatalf("isolated install browser %s failed at step %d", outcome, len(marker))
	}
	success := false
	for scanner.Scan() {
		if strings.Contains(scanner.Text(), "程序已安装并核验") && strings.Contains(scanner.Text(), "尚未创建站点") {
			success = true
		}
	}
	err = cmd.Wait()
	waited = true
	if scanner.Err() != nil || success != (outcome == "install") {
		t.Fatalf("unexpected installation output for %s", outcome)
	}
	switch outcome {
	case "install":
		if err != nil {
			t.Fatal("installed candidate returned an error")
		}
		verifyWizardInstall(t, target, binary, pin)
		// Execute the independently verified copy with a read-only command. This
		// checks that its executable mode and platform loader work in practice.
		installed := exec.CommandContext(ctx, filepath.Join(target, wizardProgramName()), "version", "--json")
		installed.Dir = target
		configureSiteCommand(installed)
		output, err := installed.Output()
		var version struct {
			Version       string `json:"version"`
			ControlSchema int    `json:"control_schema"`
		}
		if err != nil || json.Unmarshal(output, &version) != nil || version.Version != control.Version || version.ControlSchema != store.SchemaVersion {
			t.Fatal("verified copy could not report the expected version and schema")
		}
	case "cancel":
		if err == nil || !strings.Contains(diagnostic.String(), errWizardInstallCancelled.Error()) {
			t.Fatal("browser cancellation was not reflected by the executable")
		}
		expectWizardInstallAbsent(t, target)
	case "conflict":
		if err == nil || !strings.Contains(diagnostic.String(), errWizardInstallExists.Error()) {
			t.Fatal("late destination conflict was not reflected by the executable")
		}
		entries, readErr := os.ReadDir(target)
		preserved, dataErr := os.ReadFile(filepath.Join(target, "preserve.txt"))
		if readErr != nil || len(entries) != 1 || dataErr != nil || string(preserved) != "preserve" {
			t.Fatal("late destination conflict changed existing content")
		}
	}
}
