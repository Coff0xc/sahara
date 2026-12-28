package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func TestSelfTestWorkspaceOwnsOnlyNewRoom(t *testing.T) {
	base := t.TempDir()
	if runtime.GOOS != "windows" {
		if err := os.Chmod(base, 0755); err != nil {
			t.Fatal(err)
		}
	}
	neighbor := filepath.Join(base, "unrelated")
	if err := os.WriteFile(neighbor, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	room, err := newSelfTestRoom(t.Context(), base)
	if err != nil || privatefile.CheckDirectory(room.path) != nil || filepath.Base(room.path) == filepath.Base(base) {
		t.Fatal("non-private room", err)
	}
	if err := room.remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(room.path); !os.IsNotExist(err) {
		t.Fatal("room not removed")
	}
	if raw, err := os.ReadFile(neighbor); err != nil || string(raw) != "unrelated" {
		t.Fatal("neighbor changed")
	}
	other, err := newSelfTestRoom(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	// A new private directory at a different location has a different
	// identity even when its name matches the prefix.
	wrong, err := newSelfTestRoom(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	wrong.info, err = os.Lstat(base)
	if err != nil {
		t.Fatal(err)
	}
	if err := wrong.remove(); err == nil {
		t.Fatal("accepted mismatched directory identity")
	}
	if err := privatefile.WriteExclusive(filepath.Join(other.path, "unknown"), []byte("foreign")); err != nil {
		t.Fatal(err)
	}
	if err := other.remove(); err == nil {
		t.Fatal("cleaned unknown entry")
	}
	if b, err := os.ReadFile(filepath.Join(other.path, "unknown")); err != nil || string(b) != "foreign" {
		t.Fatal("removed unknown file")
	}
	if err := privatefile.WriteExclusive(filepath.Join(base, "site.json"), []byte("unrelated")); err != nil {
		t.Fatal(err)
	}
	before := storageFiles(t, base)
	if _, err := newSelfTestRoom(t.Context(), base); err == nil || !maps.Equal(before, storageFiles(t, base)) {
		t.Fatal("accepted site as temporary parent")
	}
}

func TestSelfTestWorkspaceRejectsLinksAndCanceledCheck(t *testing.T) {
	base := t.TempDir()
	room, err := newSelfTestRoom(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	neighbor := siteSnapshotFolder(t)
	marker := filepath.Join(neighbor, "unrelated")
	if err := privatefile.WriteExclusive(marker, []byte("must remain")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(neighbor, filepath.Join(room.path, "site")); err == nil {
		if err := room.remove(); err == nil {
			t.Fatal("accepted unexpected link")
		}
		if raw, err := os.ReadFile(marker); err != nil || string(raw) != "must remain" {
			t.Fatal("touched outside directory")
		}
	} else if runtime.GOOS != "windows" {
		t.Fatal(err)
	} else if err := room.remove(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out bytes.Buffer
	err = executeSelfTest(ctx, "", "", true, &out)
	var result selfTestReport
	if err == nil || json.Unmarshal(out.Bytes(), &result) != nil || result.Passed || result.Failure != "cancelled" || result.Temporary != "not_created" {
		t.Fatal("bad cancellation", out.String(), err)
	}
}

func TestSelfTestRejectsExistingSiteAndUnownedListener(t *testing.T) {
	root, site := testLocalSite(t)
	before := storageFiles(t, root)
	for _, path := range []string{filepath.Join(root, "new.self-test.json"), filepath.Join(root, "control", "new.self-test.json"), "relative.self-test.json", "//host/data/file.self-test.json"} {
		if _, err := selfTestOutput(path); err == nil {
			t.Fatal("unsafe output path accepted")
		}
	}
	if err := runSelfTest(t.Context(), []string{"--site", root}, io.Discard, io.Discard); err == nil {
		t.Fatal("self-test accepted an existing site")
	}
	l, err := net.Listen("tcp4", site.address("sensor"))
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1) })}
	go func() { _ = server.Serve(l) }()
	defer server.Close()
	if _, err := selfTestBusiness(t.Context(), root, site); err == nil || requests.Load() != 0 {
		t.Fatal("contacted unowned listener")
	}
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("existing site modified")
	}
}

func TestSelfTestFailureIsRedacted(t *testing.T) {
	t.Setenv("TRAP_AIDECOY_GATEWAY", "synthetic-never-contact")
	var out bytes.Buffer
	err := executeSelfTest(t.Context(), "", "", false, &out)
	if err == nil || !strings.Contains(out.String(), "自检未通过") || strings.Contains(out.String(), "synthetic-never-contact") || strings.Contains(out.String(), os.TempDir()) {
		t.Fatal("unsafe failure output", err, out.String())
	}
}

// Use the product binary built by TestSiteRuntimeLocalExecutable. The
// command under test launches only its three normal internal role children.
func exerciseSelfTestExecutable(t *testing.T, binary string) {
	folder := siteSnapshotFolder(t)
	tmp := t.TempDir()
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmp, 0755); err != nil {
			t.Fatal(err)
		}
	}
	reportFile := filepath.Join(folder, "diagnosis.self-test.json")
	run := func(success bool, extraEnv string, args ...string) selfTestReport {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, append([]string{"self-test", "--json"}, args...)...)
		configureSiteCommand(cmd)
		cmd.Dir = folder
		cmd.Env = []string{"TMPDIR=" + tmp, "TEMP=" + tmp, "TMP=" + tmp, "TRAP_ADMIN_TOKEN=synthetic-hidden", "TRAP_CONTROL_URL=invalid", "HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1"}
		for _, key := range []string{"SYSTEMROOT", "WINDIR"} {
			if v := os.Getenv(key); v != "" {
				cmd.Env = append(cmd.Env, key+"="+v)
			}
		}
		if extraEnv != "" {
			cmd.Env = append(cmd.Env, extraEnv)
		}
		var out, diagnostic bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &diagnostic
		err := cmd.Run()
		var exit *exec.ExitError
		if success != (err == nil) || !success && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
			t.Fatalf("unexpected self-test exit %v %s %s", err, out.String(), diagnostic.String())
		}
		var result selfTestReport
		if json.Unmarshal(out.Bytes(), &result) != nil || result.Format != "sahara-self-test-v1" || result.Passed != success {
			t.Fatal("invalid self-test JSON", out.String())
		}
		visible := strings.Replace(out.String()+diagnostic.String(), result.Format, "", 1)
		for _, bad := range []string{"synthetic-hidden", "TRAP_", "127.0.0.1", folder, tmp, selfTestPrefix, "self-test-http", "self-test-site", "site.json", "exercise.tar.age"} {
			if strings.Contains(visible, bad) {
				t.Fatal("report exposed private details", bad)
			}
		}
		if files, err := os.ReadDir(tmp); err != nil || len(files) != 0 {
			t.Fatal("temporary state not removed", err)
		}
		if success {
			saved, err := os.ReadFile(reportFile)
			if err != nil || !bytes.Equal(out.Bytes(), saved) || !result.Saved || diagnostic.Len() != 0 {
				t.Fatal("private report differs", err, diagnostic.String())
			}
			if _, err := privatefile.StatRegular(reportFile); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	r := run(true, "", "--output", reportFile)
	if r.Roles != 3 || r.HTTP != 200 || r.Events != 1 || r.Restored != 1 || r.SnapshotFiles < 5 || !r.StreamChanged || r.Temporary != "removed" || len(r.Steps) != 12 || r.Failure != "" {
		t.Fatal(r)
	}
	for _, step := range r.Steps {
		if step.State != "pass" {
			t.Fatal(step)
		}
	}
	frozen := storageFiles(t, folder)
	if r := run(false, "", "--output", reportFile); r.Failure != "report" || r.Temporary != "not_created" || r.Saved {
		t.Fatal("accepted duplicate report", r)
	}
	if r := run(false, "TRAP_AIDECOY_GATEWAY=synthetic-hidden"); r.Failure != "setup" || r.Temporary != "removed" || r.HTTP != 0 {
		t.Fatal("accepted external setting", r)
	}
	if !maps.Equal(frozen, storageFiles(t, folder)) {
		t.Fatal("overwrote existing report")
	}
}
