package app

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/updates"
)

// All release binaries are tiny local fixtures that panic if executed. Use
// the actual signed-cache and receipt writers only to set up each phase.
// Each inspection must leave its inputs, including receipts, untouched.
func TestUpdatePreflightSigned(t *testing.T) {
	if testing.Short() {
		t.Skip("offline synthetic Go programs and signed installation history")
	}
	site, _ := backupTestSite(t)
	m := preflightLogin(t)
	f := newUpdateFixture(t)
	f.build(t)
	canonical := func(path string) string {
		dir, err := filepath.EvalSymlinks(path)
		if err != nil {
			t.Fatal("private fixture path")
		}
		return dir
	}
	f.trust = canonical(f.trust)
	f.bundle = canonical(f.bundle)
	f.cache = filepath.Join(canonical(filepath.Dir(f.cache)), filepath.Base(f.cache))
	key := filepath.Join(testPrivateParent(t), "site.key")
	archive := filepath.Join(testPrivateParent(t), "site.tar.age")
	runSnapshotTest(t, true, "keygen", "--key", key)
	runSnapshotTest(t, true, "create", "--site", site, "--key", key, "--output", archive)
	root := filepath.Join(testPrivateParent(t), "private versions")
	head := "new"
	program := f.hashes[f.programs[runtime.GOOS+"/"+runtime.GOARCH]]
	args := func() []string {
		return []string{"--site", site, "--cache", f.cache, "--root", root, "--head", head, "--trust", f.trust, "--trust-sha256", f.pin}
	}
	plan := func(action string, n int) []string {
		return []string{"--action", action, "--sequence", strconv.Itoa(n), "--program-sha256", program}
	}
	commit := func(action string, n int) {
		t.Helper()
		current := append([]string{action}, args()...)
		current = append(current, plan(action, n)[2:]...)
		current = append(current, "--snapshot", archive, "--key", key, "--confirm")
		var out bytes.Buffer
		if err := runUpdateInstall(t.Context(), current, &out, io.Discard, m); err != nil {
			t.Fatalf("synthetic %s setup failed: %v", action, err)
		}
		var r installReport
		if json.Unmarshal(out.Bytes(), &r) != nil || !r.Changed || !proofDigest(r.Head) {
			t.Fatal("invalid fixture receipt")
		}
		head = r.Head
	}
	check := func(want string, extra ...string) preflightReport {
		t.Helper()
		current := append(args(), extra...)
		r := preflightTest(t, m, want, current...)
		if want == "" && r.Action != "overview" && (r.Target != "matched" || r.Status != "review_after_stop") {
			t.Fatal("missing mandatory offline review")
		}
		return r
	}
	stable := func() func() {
		before := map[string]map[string]sampleFile{}
		for _, path := range []string{site, filepath.Dir(f.trust), f.bundle, filepath.Dir(f.cache), filepath.Dir(root), filepath.Dir(key), filepath.Dir(archive)} {
			before[path] = storageFiles(t, path)
		}
		return func() {
			t.Helper()
			for path, files := range before {
				if !maps.Equal(files, storageFiles(t, path)) {
					t.Fatal("preflight changed fixture, site or signed release")
				}
			}
		}
	}
	first := f.prepare(t, 10, "7.0.0")
	bundle := []string{"--bundle", f.bundle}
	unchanged := stable()
	if r := check("", bundle...); r.Delivery != "new" || r.Bundle.Version != "7.0.0" || r.Staged.State != "not_registered" || r.Next != "verify_stage" || r.Space[1].Minimum <= 0 {
		t.Fatal("first delivery classification")
	}
	check("stage_first", append(plan("install", 10), bundle...)...)
	unchanged()
	expired := first
	expired.Issued = time.Now().UTC().Add(-30 * time.Minute)
	expired.Expires = expired.Issued.Add(time.Minute)
	f.sign(t, expired)
	if r := check("bundle_policy", bundle...); r.Bundle.State != "expired" {
		t.Fatal("expired release accepted")
	}
	future := first
	future.Issued = time.Now().UTC().Add(time.Hour)
	f.sign(t, future)
	if r := check("bundle_policy", bundle...); r.Bundle.State != "future" {
		t.Fatal("future release accepted")
	}
	f.sign(t, first)
	signature := filepath.Join(f.bundle, updates.SignatureName)
	good := updateRead(t, signature)
	updateWrite(t, signature, []byte("synthetic-hidden"))
	if r := check("signature", bundle...); r.Bundle.Version != "" || r.Bundle.Sequence != 0 {
		t.Fatal("reported unverified version")
	}
	updateWrite(t, signature, good)
	native := filepath.Join(f.bundle, f.programs[runtime.GOOS+"/"+runtime.GOARCH])
	valid := updateRead(t, native)
	updateWrite(t, native, []byte("synthetic-hidden"))
	check("bundle", bundle...)
	updateWrite(t, native, valid)
	f.run(t, "stage", nil)
	unchanged = stable()
	if r := check("", append(plan("install", 10), bundle...)...); r.Delivery != "already_staged" || r.Staged.Sequence != 10 || r.Space[2].Minimum == 0 {
		t.Fatal("did not recognize cached delivery")
	}
	check("sequence", plan("install", 9)...)
	wrong := plan("install", 10)
	wrong[len(wrong)-1] = strings.Repeat("0", 64)
	check("choice", wrong...)
	oldRead := m.read
	m.read = func(string) (loginEntry, error) { return loginEntry{body: "synthetic-hidden", linked: true}, nil }
	check("login", plan("install", 10)...)
	m.read = oldRead
	cacheFile, err := storage.OpenPrivate(filepath.Join(f.cache, historyName))
	if err != nil {
		t.Fatal(err)
	}
	if err := lockSiteFile(cacheFile, true); err != nil {
		cacheFile.Close()
		t.Fatal(err)
	}
	check("cache")
	unlockSiteFile(cacheFile)
	cacheFile.Close()
	unchanged()
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatal("preflight installed a release")
	}
	commit("install", 10)
	if r := check(""); r.Selected.Sequence != 0 || r.Pending.Sequence != 10 || r.Rollback != "not_registered" || r.Next != "plan_activate" {
		t.Fatal("incorrect pending state")
	}
	check("sequence", plan("install", 10)...)
	check("", plan("activate", 10)...)
	stale := head
	commit("activate", 10)
	current := head
	head = stale
	if r := check("journal"); r.Selected.Sequence != 0 {
		t.Fatal("trusted stale receipt")
	}
	head = current
	if r := check(""); r.Selected.Version != "7.0.0" || r.Program != "different" || r.Next != "keep" {
		t.Fatal("invoked and selected program confused")
	}
	check("choice", plan("rollback", 10)...)
	f.prepare(t, 20, "7.1.0")
	check("stage_first", append(plan("install", 10), bundle...)...)
	f.run(t, "stage", nil)
	check("", plan("install", 20)...)
	commit("install", 20)
	check("", plan("activate", 20)...)
	commit("activate", 20)
	unchanged = stable()
	lease, err := lockSupervisor(site, true)
	if err != nil {
		t.Fatal(err)
	}
	r := check("", plan("rollback", 10)...)
	lease()
	if r.Rollback != "record_only" || r.Previous.Sequence != 10 || r.Selected.Sequence != 20 || r.Highest != 20 || r.Program != "different" {
		t.Fatal("missing audited predecessor")
	}
	// The CLI reads the exact same signed receipts without a backup or key.
	exe := testSiteExecutable(t)
	raw := preflightExecutable(t, exe, testPrivateParent(t), testPrivateParent(t), true, []string{head, program, f.pin, root, site, f.trust, f.cache}, append([]string{"update", "preflight", "--json"}, args()...)...)
	var cli preflightReport
	if json.Unmarshal(raw, &cli) != nil || cli.Rollback != "record_only" || cli.Selected.Sequence != 20 || cli.Previous.Sequence != 10 || cli.Changed || cli.Authorized {
		t.Fatal("candidate misread verified installation")
	}
	unchanged()
	// Alter only the private test fixture; neither parent nor site is touched.
	receipt := filepath.Join(root, installReceiptName(2))
	good = updateRead(t, receipt)
	updateWrite(t, receipt, []byte("synthetic-hidden"))
	check("journal")
	updateWrite(t, receipt, good)
	cached := filepath.Join(candidateDir(f.cache, 20), stagedName)
	good = updateRead(t, cached)
	updateWrite(t, cached, []byte("synthetic-hidden"))
	check("cached_program")
	updateWrite(t, cached, good)
	oldTarget := filepath.Join(root, installProgram(10))
	good = updateRead(t, oldTarget)
	updateWrite(t, oldTarget, []byte("synthetic-hidden"))
	check("journal", plan("rollback", 10)...)
	updateWrite(t, oldTarget, good)
	if runtime.GOOS != "windows" && os.Chmod(oldTarget, 0700) != nil {
		t.Fatal("cannot restore synthetic mode")
	}
	// A new cache entry does not confer rollback rights. A new pending
	// choice blocks rollback even though an older selection is retained.
	f.prepare(t, 30, "7.2.0")
	f.run(t, "stage", nil)
	check("", plan("rollback", 10)...)
	commit("install", 30)
	if r := check("choice", plan("rollback", 10)...); r.Rollback != "pending" || !slices.Contains(r.Notes, "pending") {
		t.Fatal("pending choice did not block rollback")
	}
	commit("activate", 30)
	check("", plan("rollback", 20)...)
	commit("rollback", 20)
	if r := check(""); r.Selected.Sequence != 20 || r.Previous.Sequence != 0 || r.Highest != 30 || r.Rollback != "not_registered" {
		t.Fatal("rollback did not consume predecessor or preserve high water mark")
	}
	check("choice", plan("rollback", 30)...)
	check("sequence", plan("install", 30)...)
	f.rotate(t, 31)
	if r := check(""); r.Selected.State != "inactive_key" || r.Staged.State != "inactive_key" || r.Next != "obtain_delivery" {
		t.Fatal("rotated key active for new operations")
	}
}
