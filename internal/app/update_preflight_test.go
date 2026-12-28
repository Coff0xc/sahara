package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

func preflightLogin(t *testing.T) loginManager {
	t.Helper()
	return loginManager{kind: loginWindows, read: func(string) (loginEntry, error) { return loginEntry{}, nil },
		change: func(string, loginEntry, loginEntry) error { t.Fatal("unexpected login mutation"); return nil }}
}

func preflightTest(t *testing.T, m loginManager, want string, args ...string) preflightReport {
	t.Helper()
	var b bytes.Buffer
	err := runUpdatePreflight(t.Context(), append([]string{"--json"}, args...), &b, m)
	all := b.String() + fmt.Sprint(err)
	for _, arg := range args {
		if len(arg) >= 12 && !strings.HasPrefix(arg, "--") && strings.Contains(all, arg) {
			t.Fatal("preflight reflected private input")
		}
	}
	for _, hidden := range []string{"本机 #1", "私密备份", "offline-1", "TRAP_", "synthetic-hidden", "127.0.0.1", os.TempDir()} {
		if hidden != "" && strings.Contains(all, hidden) {
			t.Fatal("preflight exposed private details")
		}
	}
	var r preflightReport
	if json.Unmarshal(b.Bytes(), &r) != nil || r.Format != "sahara-update-preflight-v1" || r.Authorized || r.Changed || r.Running != "not_checked" || r.Checked.IsZero() || len(r.Deferred) < 4 {
		t.Fatal("missing or unsafe report")
	}
	if want == "" {
		if err != nil || len(r.Blockers) > 0 || r.Status == "blocked" {
			t.Fatalf("unexpected blockers %v", r.Blockers)
		}
	} else if !errors.Is(err, errUpdatePreflight) || !slices.Contains(r.Blockers, want) || r.Status != "blocked" || r.Next != "resolve" {
		t.Fatalf("expected %s, got %v", want, r.Blockers)
	}
	return r
}

func TestUpdatePreflightSite(t *testing.T) {
	root, site := backupTestSite(t)
	m := preflightLogin(t)
	args := []string{"--site", root}
	before := storageFiles(t, root)
	r := preflightTest(t, m, "", args...)
	if r.Status != "site_only" || r.Tool != control.Version || r.Platform != runtime.GOOS+"/"+runtime.GOARCH ||
		r.Site != "checked" || r.Database != "base_file" || r.SiteSchema != store.SchemaVersion || r.Locks != "none_observed" ||
		r.Login != "absent" || r.Root != "not_supplied" || r.Selected.State != "not_supplied" || r.Target != "not_supplied" ||
		r.Next != "obtain_trust" || len(r.Space) != 2 || r.Space[0].State != "observed" || r.Space[1].Use != "temporary" || r.Space[1].Minimum != 64 {
		t.Fatal("site overview overstated what was checked")
	}
	var text bytes.Buffer
	if err := runUpdatePreflight(t.Context(), args, &text, m); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"本次程序", "未检查运行中进程", "版本目录 未提供", "已选", "待选", "上一版", "未解密备份", "--confirm", "site-snapshot"} {
		if !strings.Contains(text.String(), part) {
			t.Fatal("incomplete Chinese guidance", part)
		}
	}
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{root, filepath.Base(root), cfg.AuditKey, cfg.AdminToken, cfg.ApproverToken, site.NodeID, cfg.ControlURL} {
		if strings.Contains(text.String(), part) {
			t.Fatal("local detail exposed")
		}
	}
	m.read = func(string) (loginEntry, error) { return loginEntry{body: "synthetic-hidden", linked: true}, nil }
	if r := preflightTest(t, m, "", args...); r.Login != "conflict" || !slices.Contains(r.Notes, "login") {
		t.Fatal("login conflict hidden")
	}
	m.read = func(string) (loginEntry, error) { return loginEntry{}, errLoginScope }
	if r := preflightTest(t, m, "", args...); r.Login != "unverified" {
		t.Fatal("login failure treated as absent")
	}
	if r := preflightTest(t, loginManager{}, "", args...); r.Login != "unsupported" {
		t.Fatal("unsupported platform treated as registered")
	}
	t.Setenv("TRAP_AIDECOY_DATABASE", "synthetic-hidden")
	preflightTest(t, m, "environment", args...)
	t.Setenv("TRAP_AIDECOY_DATABASE", "")
	t.Run("temporary volume in site", func(t *testing.T) {
		for _, k := range []string{"TEMP", "TMP", "TMPDIR"} {
			t.Setenv(k, root)
		}
		preflightTest(t, m, "temporary", args...)
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(runUpdatePreflight(ctx, args, io.Discard, m), errUpdatePreflight) {
		t.Fatal("cancelled inspection succeeded")
	}
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("read-only preflight changed site")
	}
}

func TestUpdatePreflightOnline(t *testing.T) {
	root, site := backupTestSite(t)
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	supervisor, err := lockSupervisor(root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer supervisor()
	f, err := storage.OpenPrivate(filepath.Join(root, "control", ".env"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := lockSiteFile(f, true); err != nil {
		t.Fatal(err)
	}
	defer unlockSiteFile(f)
	path := filepath.Join(root, "control", "control.db")
	db, err := store.Open(t.Context(), path, cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.DB.Exec("CREATE TABLE synthetic_wal (item TEXT)"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path + "-wal"); err != nil || info.Size() == 0 {
		t.Fatal("expected active WAL")
	}
	before := storageFiles(t, root)
	r := preflightTest(t, preflightLogin(t), "", "--site", root)
	if r.Locks != "observed" || r.Database != "base_only" || !slices.Contains(r.Notes, "online") || r.Running != "not_checked" {
		t.Fatal("ambiguous online profile")
	}
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("inspection changed a live database or sidecar")
	}
}

func TestUpdatePreflightLegacy(t *testing.T) {
	root, err := filepath.EvalSymlinks(previousTestSite(t))
	if err != nil {
		t.Fatal(err)
	}
	before := storageFiles(t, root)
	r := preflightTest(t, preflightLogin(t), "upgrade_site", "--site", root)
	if r.SiteSchema != 22 || !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("old schema not preserved")
	}
}

func TestUpdatePreflightInputs(t *testing.T) {
	home := backupTestHome(t)
	m := preflightLogin(t)
	for _, args := range [][]string{{}, {"--site"}, {"--json"}, {"--personal", "--site", home}, {"--site", home, "--site", home},
		{"--personal", "--json", "--json"}, {"--personal", "--head", "new"}, {"--personal", "--action", "activate"},
		{"--personal", "--sequence", "42"}, {"--personal", "--root", home}, {"--personal", "--cache", home},
		{"--personal", "--trust", home}, {"--personal", "--trust-sha256", strings.Repeat("c", 64)}, {"--personal", "--bundle", home},
		{"--personal", "--confirm"}, {"--personal", "--key", home}, {"--personal", "--snapshot", home}, {"--personal", "--authorise=" + home}} {
		var out bytes.Buffer
		if err := runUpdatePreflight(t.Context(), args, &out, m); err == nil || out.Len() != 0 || strings.Contains(err.Error(), home) {
			t.Fatal("ambiguous arguments accepted or reflected")
		}
	}
	if r := preflightTest(t, m, "site_path", "--personal"); r.Site != "unavailable" {
		t.Fatal("created missing personal site")
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Fatal("changed absent profile")
	}
	for _, target := range []string{".", home + string(filepath.Separator) + ".", home + "\n", home + string(filepath.Separator), "//not-a-local-volume/fixture", filepath.Join(home, "absent")} {
		preflightTest(t, m, "site_path", "--site", target)
	}
	root, _ := backupTestSite(t)
	if err := os.Symlink(root, filepath.Join(home, "alias")); err == nil {
		preflightTest(t, m, "site_path", "--site", filepath.Join(home, "alias"))
	}
	if err := privatefile.Mkdir(filepath.Join(root, retiredPrefix+strings.Repeat("b", 64))); err != nil {
		t.Fatal(err)
	}
	before := storageFiles(t, root)
	preflightTest(t, m, "retired", "--site", root)
	if !maps.Equal(before, storageFiles(t, root)) || !errors.Is(requireSiteActive(root), errSiteRetired) {
		t.Fatal("retired site changed")
	}
}

func TestUpdatePreflightMaterialPaths(t *testing.T) {
	root, _ := backupTestSite(t)
	m := preflightLogin(t)
	f := newUpdateFixture(t)
	f.trust, _ = filepath.EvalSymlinks(f.trust)
	dir, err := filepath.EvalSymlinks(filepath.Dir(f.cache))
	if err != nil {
		t.Fatal(err)
	}
	f.cache = filepath.Join(dir, filepath.Base(f.cache))
	reserved := filepath.Join(testPrivateParent(t), "versions")
	inspect := func(want, cache, trust, pin string, extra ...string) preflightReport {
		t.Helper()
		args := []string{"--site", root, "--cache", cache, "--trust", trust, "--trust-sha256", pin}
		return preflightTest(t, m, want, append(args, extra...)...)
	}
	before := storageFiles(t, root)
	r := inspect("", f.cache, f.trust, f.pin, "--root", reserved, "--head", "new")
	if r.Root != "not_registered" || r.Cache != "not_registered" || r.Staged.State != "not_registered" || r.Program != "not_applicable" ||
		r.Target != "not_supplied" || r.Trust != "matched" || r.Next != "obtain_delivery" || len(r.Space) != 4 {
		t.Fatal("incorrect empty inventory")
	}
	inspect("trust", f.cache, f.trust, strings.Repeat("b", 64))
	inspect("material_paths", filepath.Join(root, "cache"), f.trust, f.pin)
	inspect("material_paths", f.cache, f.trust, f.pin, "--root", f.cache, "--head", "new")
	inspect("material_paths", f.cache, f.trust, f.pin, "--bundle", filepath.Dir(f.trust))
	inspect("material_paths", f.cache, filepath.Join(root, "control", ".env"), f.pin)
	inspect("root", f.cache, f.trust, f.pin, "--root", testPrivateParent(t), "--head", "new")
	inspect("stage_first", f.cache, f.trust, f.pin, "--root", reserved, "--head", "new", "--action", "install", "--sequence", "1", "--program-sha256", strings.Repeat("1", 64))
	link := filepath.Join(testPrivateParent(t), "hidden-link")
	if err := os.Link(f.trust, link); err == nil {
		inspect("trust", f.cache, f.trust, f.pin)
	}
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("inspection changed source")
	}
	for _, path := range []string{f.cache, reserved} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("inspection created absent tree")
		}
	}
}

func TestUpdatePreflightSpace(t *testing.T) {
	var r preflightReport
	p := testPrivateParent(t)
	r.space("cache", filepath.Join(p, "missing"), 0)
	r.space("versions", p, 1<<60)
	if len(r.Space) != 2 || r.Space[0].State != "unavailable" || r.Space[1].State != "insufficient" || len(r.Blockers) != 1 || r.Blockers[0] != "space" {
		t.Fatal("unreadable and insufficient space must not be treated as available")
	}
}
