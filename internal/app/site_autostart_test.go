package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

// Tests use a per-test map or inert files below t.TempDir. No native
// login manager receives a write, and no service or shell is installed.
type fakeLogin struct {
	entries map[string]loginEntry
	writes  int
	refuse  bool
}

func (f *fakeLogin) manager() loginManager {
	if f.entries == nil {
		f.entries = map[string]loginEntry{}
	}
	return loginManager{
		kind:         loginUnit,
		checkProgram: func(program, root string) error { return nil },
		read:         func(name string) (loginEntry, error) { return f.entries[name], nil },
		change: func(name string, old, next loginEntry) error {
			if f.refuse {
				return errLoginIO
			}
			if f.entries[name] != old {
				return errLoginConflict
			}
			if next == (loginEntry{}) {
				delete(f.entries, name)
			} else {
				f.entries[name] = next
			}
			f.writes++
			return nil
		},
	}
}

func loginTestCall(t *testing.T, m loginManager, program, root, action string, confirm bool, want error) loginReport {
	t.Helper()
	args := []string{action, "--site", root, "--json"}
	if confirm {
		args = append(args, "--confirm")
	}
	var out bytes.Buffer
	err := siteAutostart(t.Context(), args, &out, io.Discard, program, m)
	var report loginReport
	if !errors.Is(err, want) || json.Unmarshal(out.Bytes(), &report) != nil || report.Scope != "current_user" || report.Action != action || report.Manager != m.kind {
		t.Fatalf("%s error %v, wanted %v, report %s", action, err, want, out.String())
	}
	// The public help text includes "sahara status". An executable named
	// "sahara" is normal on Unix. Check actual paths, including JSON escapes.
	secrets := []string{"TRAP_", "offline-1", "foreign data", filepath.Base(root), program, root}
	if filepath.Base(program) != "sahara" {
		secrets = append(secrets, filepath.Base(program))
	}
	for _, secret := range secrets {
		quoted, _ := json.Marshal(secret)
		if strings.Contains(out.String(), secret) || bytes.Contains(out.Bytes(), quoted[1:len(quoted)-1]) {
			t.Fatal("login report exposed private details")
		}
	}
	return report
}

func testLoginFixture(t *testing.T) (string, string) {
	t.Helper()
	root, _ := testLocalSite(t)
	normalized, err := storage.CanonicalDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(siteSnapshotFolder(t), "Fake Program.exe")
	if err := privatefile.WriteExclusive(exe, []byte("offline fixture, never executed")); err != nil {
		t.Fatal(err)
	}
	return normalized, exe
}

func TestSiteAutostartPlanApplyDriftAndRemove(t *testing.T) {
	root, exe := testLoginFixture(t)
	f := &fakeLogin{}
	m := f.manager()
	before := storageFiles(t, root)
	status := loginTestCall(t, m, exe, root, "status", false, nil)
	if status.State != "absent" || status.Site != "active" || status.Preflight || status.Changed {
		t.Fatal(status)
	}
	for _, action := range []string{"plan", "enable", "remove"} {
		r := loginTestCall(t, m, exe, root, action, false, nil)
		if !r.Preview || r.Changed || r.Preflight != (action != "remove") || f.writes != 0 {
			t.Fatal(r)
		}
	}
	f.refuse = true
	if r := loginTestCall(t, m, exe, root, "enable", true, errLoginIO); r.Changed || r.State != "unknown" {
		t.Fatal(r)
	}
	f.refuse = false
	r := loginTestCall(t, m, exe, root, "enable", true, nil)
	if !r.Changed || !r.Preflight || r.Preview || r.State != "registered" || retirementLoginState(m, root) != "registered" {
		t.Fatal(r)
	}
	entry := f.entries[r.Name]
	if !strings.Contains(entry.body, "KillMode=mixed") || !strings.Contains(entry.body, "WantedBy=default.target") ||
		strings.Contains(entry.body, "TRAP_") || strings.Contains(entry.body, "offline-1") || !ownedLoginEntry(m.kind, root, entry) {
		t.Fatal("invalid unit contract")
	}
	if r := loginTestCall(t, m, exe, root, "enable", true, nil); r.Changed || f.writes != 1 || !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("not idempotent or preflight wrote the site")
	}
	// Changing even a non-semantic config byte invalidates the binding.
	profile := filepath.Join(root, "sensor", ".env")
	data, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	if os.WriteFile(profile, append(data, '\n'), 0600) != nil {
		t.Fatal("synthetic profile edit")
	}
	if r := loginTestCall(t, m, exe, root, "status", false, errLoginStale); r.State != "stale" {
		t.Fatal(r)
	}
	if os.WriteFile(profile, data, 0600) != nil {
		t.Fatal("synthetic profile restore")
	}
	if r := loginTestCall(t, m, exe, root, "status", false, nil); r.State != "registered" {
		t.Fatal(r)
	}
	if os.WriteFile(exe, []byte("updated synthetic fixture"), 0600) != nil {
		t.Fatal("synthetic binary edit")
	}
	if r := loginTestCall(t, m, exe, root, "enable", true, errLoginStale); r.Changed || f.writes != 1 {
		t.Fatal(r)
	}
	tag := strings.TrimSuffix(strings.Split(entry.body, " --binding ")[1], loginUnitSuffix)
	if err := siteAutostart(t.Context(), []string{"launch", "--site", root, "--binding", tag}, io.Discard, io.Discard, exe, m); !errors.Is(err, errLoginStale) {
		t.Fatal("stale registration initiated launch", err)
	}
	if _, err := os.Stat(filepath.Join(root, "control", restartFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stale launch wrote history")
	}
	if r := loginTestCall(t, m, exe, root, "remove", false, nil); !r.Preview || r.Changed || f.writes != 1 {
		t.Fatal(r)
	}
	if r := loginTestCall(t, m, exe, root, "remove", true, nil); !r.Changed || f.writes != 2 || len(f.entries) != 0 {
		t.Fatal(r)
	}
	if r := loginTestCall(t, m, exe, root, "remove", true, nil); r.Changed || f.writes != 2 {
		t.Fatal(r)
	}
}

func TestSiteAutostartRefusesConflictAndSupportsRetirement(t *testing.T) {
	root, exe := testLoginFixture(t)
	f := &fakeLogin{}
	m := f.manager()
	name := loginName(m.kind, root)
	f.entries[name] = loginEntry{body: "foreign data", linked: true}
	for _, op := range []string{"status", "enable", "remove"} {
		if r := loginTestCall(t, m, exe, root, op, op != "status", errLoginConflict); r.State != "conflict" || f.writes != 0 {
			t.Fatal(r)
		}
	}
	if retirementLoginState(m, root) != "conflict" {
		t.Fatal("undetected conflict")
	}
	delete(f.entries, name)
	site, err := readLocalSite(root)
	if err != nil {
		t.Fatal(err)
	}
	conflict, err := net.Listen("tcp4", site.address("control"))
	if err != nil {
		t.Fatal(err)
	}
	err = siteAutostart(t.Context(), []string{"enable", "--confirm", "--site", root}, io.Discard, io.Discard, exe, m)
	conflict.Close()
	if err == nil || f.writes != 0 {
		t.Fatal("conflicting port did not prevent registration")
	}
	release, err := lockSiteManifest(root, false)
	if err != nil {
		t.Fatal(err)
	}
	loginTestCall(t, m, exe, root, "plan", false, errSiteBusy)
	release()
	loginTestCall(t, m, exe, root, "enable", true, nil)
	if err := privatefile.Mkdir(filepath.Join(root, retiredPrefix+strings.Repeat("1", 64))); err != nil {
		t.Fatal(err)
	}
	if r := loginTestCall(t, m, exe, root, "status", false, errSiteRetired); r.Site != "retired" {
		t.Fatal(r)
	}
	loginTestCall(t, m, exe, root, "enable", true, errSiteRetired)
	loginTestCall(t, m, exe, root, "remove", true, nil)
	if retirementLoginState(m, root) != "absent" {
		t.Fatal("retired entry remains")
	}
}

func TestSiteAutostartRejectsAmbiguousPathsAndArguments(t *testing.T) {
	root, exe := testLoginFixture(t)
	m := (&fakeLogin{}).manager()
	for _, a := range [][]string{
		nil, {"bogus"}, {"enable"}, {"remove", "--site", root, "--site", root, "--confirm"},
		{"plan", "--site", root, "--confirm"}, {"launch", "--site", root}, {"status", "--site", root, "--binding", "unused"},
		{"enable", "--site", root, "--confirm", "--confirm"}, {"enable", "--site", root, "--program", exe}, {"status", "--site", "//host/share"},
	} {
		if err := siteAutostart(t.Context(), a, io.Discard, io.Discard, exe, m); err == nil {
			t.Fatal("accepted invalid arguments")
		}
	}
	for _, p := range []string{"bad path", root + "%", root + "$", root + "\n", root + `"`, root + ".", root + " "} {
		if safeLoginPath(p) {
			t.Fatal("unsafe registration path")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := siteAutostart(ctx, []string{"enable", "--site", root, "--confirm"}, io.Discard, io.Discard, exe, m); !errors.Is(err, context.Canceled) {
		t.Fatal("cancel ignored")
	}
	if err := Run(t.Context(), []string{"site-autostart", "bad"}, io.Discard, io.Discard); !errors.Is(err, errLoginUsage) {
		t.Fatal("command not registered")
	}
}

func TestSiteAutostartRetirementAndReactivation(t *testing.T) {
	root, exe := testLoginFixture(t)
	m := (&fakeLogin{}).manager()
	key := filepath.Join(siteSnapshotFolder(t), "test.key")
	archive := filepath.Join(siteSnapshotFolder(t), "test.tar.age")
	runSnapshotTest(t, true, "keygen", "--key", key)
	runSnapshotTest(t, true, "create", "--site", root, "--key", key, "--output", archive)
	loginTestCall(t, m, exe, root, "enable", true, nil)
	var out bytes.Buffer
	for _, op := range []string{"check", "disable", "verify"} {
		var r retirementResult
		out.Reset()
		err := siteRetireWithLogin(t.Context(), retirementArgs(op, root, key, archive)[1:], &out, io.Discard, m)
		if err != nil || json.Unmarshal(out.Bytes(), &r) != nil || r.Autostart != "registered" || r.Next == "" {
			t.Fatal("missing current-user startup state", op, err)
		}
	}
	if err := siteRetireWithLogin(t.Context(), retirementArgs("enable", root, key, archive)[1:], io.Discard, io.Discard, m); err == nil || !errors.Is(requireSiteActive(root), errSiteRetired) {
		t.Fatal("reactivated while still registered", err)
	}
	if r := loginTestCall(t, m, exe, root, "remove", false, nil); !r.Preview || r.Changed || r.State != "registered" {
		t.Fatal("retired registration preview did not preserve the entry")
	}
	loginTestCall(t, m, exe, root, "remove", true, nil)
	out.Reset()
	var verified retirementResult
	err := siteRetireWithLogin(t.Context(), retirementArgs("verify", root, key, archive)[1:], &out, io.Discard, m)
	if err != nil || json.Unmarshal(out.Bytes(), &verified) != nil || !verified.Disabled || verified.Changed || verified.Autostart != "absent" {
		t.Fatal("could not confirm disabled site after removal", err)
	}
	if err := siteRetireWithLogin(t.Context(), retirementArgs("enable", root, key, archive)[1:], io.Discard, io.Discard, m); err != nil || requireSiteActive(root) != nil {
		t.Fatal("reactivation blocked", err)
	}
	if r := loginTestCall(t, m, exe, root, "status", false, nil); r.State != "absent" {
		t.Fatal("registration recreated")
	}
}

func TestSiteAutostartRendering(t *testing.T) {
	base := string(filepath.Separator)
	if runtime.GOOS == "windows" {
		base = `C:\`
	}
	root := filepath.Join(base, "我的 站点")
	exe := filepath.Join(base, "Program Files", "Sahara.exe")
	tag := strings.Repeat("1", 32)
	for _, kind := range []string{loginWindows, loginUnit} {
		entry, err := loginRegistration(kind, root, exe, tag)
		if err != nil || !ownedLoginEntry(kind, root, entry) || ownedLoginEntry(kind, root+"x", entry) {
			t.Fatal("incorrect registration boundaries", err)
		}
		if kind == loginWindows && entry.body != `"`+exe+`" site-autostart launch --site "`+root+`" --binding `+tag {
			t.Fatal("bad Windows quoting")
		}
		if ownedLoginEntry(kind, root, loginEntry{body: entry.body + " extra", linked: true}) {
			t.Fatal("accepted an extra directive")
		}
		if _, err := loginRegistration(kind, root, filepath.Join(root, "sahara.exe"), tag); err == nil {
			t.Fatal("program stored in site")
		}
	}
	if _, err := loginRegistration(loginWindows, root+strings.Repeat("😀", 99), exe, tag); !errors.Is(err, errLoginLength) {
		t.Fatal("UTF-16 length limit ignored")
	}
}

func TestSiteAutostartUserUnitFiles(t *testing.T) {
	base, err := filepath.EvalSymlinks(siteSnapshotFolder(t))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "systemd", "user")
	u := userLoginUnit{dir: dir, trusted: func(_ string, _ os.FileInfo) bool { return true }}
	root := filepath.Join(base, "synthetic site")
	exe := filepath.Join(base, "bin", "synthetic executable")
	name := loginName(loginUnit, root)
	e, err := loginRegistration(loginUnit, root, exe, strings.Repeat("2", 32))
	if err != nil {
		t.Fatal(err)
	}
	if initial, err := u.read(name); err != nil || initial != (loginEntry{}) {
		t.Fatal("invalid initial state", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("read created service directory")
	}
	file, link := u.paths(name)
	if err := u.directories(true); err != nil {
		t.Fatal(err)
	}
	if err := privatefile.WriteExclusive(file, []byte(e.body)); err != nil {
		t.Fatal(err)
	}
	partial, err := u.read(name)
	if err != nil || partial.linked || !ownedLoginEntry(loginUnit, root, partial) {
		t.Fatal("interrupted install lost", err)
	}
	if err := u.change(name, partial, loginEntry{}); err != nil {
		t.Fatal(err)
	}
	if err := privatefile.WriteExclusive(link, []byte("unrelated")); err != nil {
		t.Fatal(err)
	}
	if err := u.change(name, loginEntry{}, e); !errors.Is(err, errLoginConflict) {
		t.Fatal("replaced another file")
	}
	if b, err := os.ReadFile(link); err != nil || string(b) != "unrelated" {
		t.Fatal("damaged unrelated file")
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	// Omitting directory symlink privileges on Windows is normal. Keep the
	// cross-platform unit and interruption assertions above in that case.
	if err := os.Symlink(filepath.Join("..", name), link); err != nil {
		if runtime.GOOS == "windows" {
			t.Log("no symlink privilege for the synthetic unit")
			return
		}
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := u.change(name, loginEntry{}, e); err != nil {
		t.Fatal(err)
	}
	if actual, err := u.read(name); err != nil || actual != e {
		t.Fatal("missing service", err)
	}
	if err := u.change(name, loginEntry{}, e); !errors.Is(err, errLoginConflict) {
		t.Fatal("duplicate publish")
	}
	if err := u.change(name, e, loginEntry{}); err != nil {
		t.Fatal(err)
	}
}

func exerciseLoginRegistration(t *testing.T, binary string) {
	root, site := testLocalSite(t)
	root, err := storage.CanonicalDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeLogin{}
	m := f.manager()
	r := loginTestCall(t, m, binary, root, "enable", true, nil)
	tag := strings.TrimSuffix(strings.Split(f.entries[r.Name].body, " --binding ")[1], loginUnitSuffix)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	writer := &startedSiteWriter{ready: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		done <- siteAutostart(ctx, []string{"launch", "--site", root, "--binding", tag}, writer, io.Discard, binary, m)
	}()
	select {
	case <-writer.ready:
	case err := <-done:
		t.Fatal("registration launch failed", err)
	case <-time.After(40 * time.Second):
		t.Fatal("launch timeout")
	}
	runtimeStatusTest(t, root, true)
	var local bytes.Buffer
	if err := runPersonal(ctx, []string{"--site", root, "--status"}, &local, io.Discard); err != nil || !strings.Contains(local.String(), "本机控制台  http://"+site.address("control")+"/") || !strings.Contains(local.String(), "连接控制台") {
		t.Fatal("missing verified control address", err)
	}
	if err := runPersonal(ctx, []string{"--site", root, "--doctor"}, io.Discard, io.Discard); err == nil {
		t.Fatal("live group treated as stopped")
	}
	loginTestCall(t, m, binary, root, "status", false, nil)
	loginTestCall(t, m, binary, root, "enable", true, errSiteBusy)
	loginTestCall(t, m, binary, root, "remove", true, nil)
	runtimeStatusTest(t, root, true)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(50 * time.Second):
		t.Fatal("stop timeout")
	}
	waitSiteStopped(t, root, site)
	if err := siteAutostart(t.Context(), []string{"launch", "--site", root, "--binding", tag}, io.Discard, io.Discard, binary, m); !errors.Is(err, errLoginStale) {
		t.Fatal("removed registration replayed", err)
	}
}
