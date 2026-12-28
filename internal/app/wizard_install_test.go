package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

const installSynthetic = "a synthetic image containing no executable instructions"

func newWizardInstallTest(t *testing.T) *wizardInstall {
	t.Helper()
	// Keep the source out of the install destination. It is never run.
	source := filepath.Join(siteSnapshotFolder(t), "sample.bin")
	if err := privatefile.WriteExclusive(source, []byte(installSynthetic)); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(siteSnapshotFolder(t), "私有程序 & 站点外")
	sum := sha256.Sum256([]byte(installSynthetic))
	p, err := prepareWizardInstall(t.Context(), target, source, strings.ToUpper(hex.EncodeToString(sum[:])))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func expectWizardInstallAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected change before independent confirmation")
	}
}

func verifyWizardInstall(t *testing.T, dir, source, pin string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != wizardProgramName() || privatefile.CheckDirectory(dir) != nil {
		t.Fatal("installation does not contain exactly one private program")
	}
	path := filepath.Join(dir, wizardProgramName())
	installed, err := privatefile.StatRegular(path)
	if err != nil || runtime.GOOS != "windows" && installed.Mode().Perm() != 0700 {
		t.Fatal("unexpected program permissions")
	}
	var original restartPolicy
	if original.verifyProgram(t.Context(), source) != nil || original.programHash != pin || os.SameFile(original.program, installed) {
		t.Fatal("source changed or was linked as destination")
	}
	if sum, err := retentionDigest(t.Context(), path); err != nil || sum != pin {
		t.Fatal("installed digest mismatch")
	}
}

func TestWizardInstallCommand(t *testing.T) {
	p := newWizardInstallTest(t)
	base := []string{"--install-dir", p.dir, "--program-sha256", p.digest}
	for _, args := range [][]string{
		base[:2], base[2:], {"--install-dir", p.dir, "--program-sha256", "fake"},
		append(base, "--site", p.dir), append(base, "--site="), append(base, "--program-sha256", p.digest),
		append(base, "--install-dir", p.dir), append(base, "unexpected"),
	} {
		var out bytes.Buffer
		if err := runWizard(t.Context(), args, &out, io.Discard); err == nil || out.Len() != 0 {
			t.Fatal("accepted ambiguous install options")
		}
	}
	if err := runWizardMode(t.Context(), base, io.Discard, io.Discard, true); err == nil {
		t.Fatal("installation and personal startup cannot be combined")
	}
	if _, err := prepareWizardInstall(t.Context(), p.dir, p.source, strings.Repeat("0", 64)); !errors.Is(err, errWizardInstallPin) {
		t.Fatal("accepted different program digest")
	}
	expectWizardInstallAbsent(t, p.dir)
}

func TestWizardInstallPathScope(t *testing.T) {
	p := newWizardInstallTest(t)
	parent := filepath.Dir(p.dir)
	switch runtime.GOOS {
	case "windows":
		t.Setenv("LOCALAPPDATA", parent)
	case "darwin":
		t.Setenv("HOME", parent)
	default:
		t.Setenv("XDG_STATE_HOME", parent)
	}
	personal, err := personalSitePath()
	if err != nil {
		t.Fatal("cannot determine synthetic site path")
	}
	if _, err := prepareWizardInstall(t.Context(), filepath.Dir(personal), p.source, p.digest); !errors.Is(err, errWizardInstallPath) {
		t.Fatal("accepted parent of the default personal site")
	}
	for _, path := range []string{
		"relative", p.source, filepath.Dir(p.source), filepath.Join(filepath.Dir(p.source), "child"),
		parent, filepath.Join(parent, "control.db"), filepath.Join(parent, "bad\u202ename"),
		filepath.Join(parent, "missing", "child"), filepath.Join(parent, ".ssh"),
		parent + string(filepath.Separator) + "." + string(filepath.Separator) + "dot",
	} {
		if _, err := prepareWizardInstall(t.Context(), path, p.source, p.digest); err == nil {
			t.Fatal("accepted overlapping, reserved or ambiguous destination")
		}
	}
	for _, marker := range []string{"site.json", "control.db", ".env", "operators.db", "outbox.db", historyName, fleetNodeManifest} {
		dir := siteSnapshotFolder(t)
		if err := privatefile.WriteExclusive(filepath.Join(dir, marker), []byte("preserve")); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "program")
		if _, err := prepareWizardInstall(t.Context(), path, p.source, p.digest); err == nil {
			t.Fatal("accepted managed profile")
		}
		expectWizardInstallAbsent(t, path)
	}
	if err := privatefile.Mkdir(p.dir); err != nil {
		t.Fatal(err)
	}
	if err := p.install(t.Context()); !errors.Is(err, errWizardInstallExists) {
		t.Fatal("accepted existing empty directory")
	}
	if entries, err := os.ReadDir(p.dir); err != nil || len(entries) != 0 {
		t.Fatal("populated pre-existing directory")
	}
}

func TestWizardInstallLinks(t *testing.T) {
	p := newWizardInstallTest(t)
	other := siteSnapshotFolder(t)
	if err := os.Symlink(other, p.dir); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("current account cannot create links without a system policy change")
		}
		t.Fatal(err)
	}
	if p.install(t.Context()) == nil {
		t.Fatal("accepted existing link")
	}
	if _, err := prepareWizardInstall(t.Context(), filepath.Join(p.dir, "child"), p.source, p.digest); err == nil {
		t.Fatal("accepted redirected parent")
	}
	if entries, err := os.ReadDir(other); err != nil || len(entries) != 0 {
		t.Fatal("modified linked directory")
	}
	// On a case-sensitive volume, a differently capitalized ancestor can be
	// a link to the source. Case folding must not hide such a redirection.
	if runtime.GOOS != "windows" {
		root := siteSnapshotFolder(t)
		actual := filepath.Join(root, "source")
		if err := privatefile.Mkdir(actual); err != nil {
			t.Fatal(err)
		}
		alias := filepath.Join(root, "SOURCE")
		if _, err := os.Lstat(alias); errors.Is(err, os.ErrNotExist) {
			if err := os.Symlink(actual, alias); err != nil {
				t.Fatal(err)
			}
			if err := privatefile.WriteExclusive(filepath.Join(actual, "sample.bin"), []byte(installSynthetic)); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(siteSnapshotFolder(t), "program")
			if _, err := prepareWizardInstall(t.Context(), target, filepath.Join(alias, "sample.bin"), p.digest); !errors.Is(err, errWizardInstallPin) {
				t.Fatal("case-folded source ancestor link accepted")
			}
			expectWizardInstallAbsent(t, target)
		}
	}
}

func TestWizardInstallPolicy(t *testing.T) {
	p := newWizardInstallTest(t)
	if runtime.GOOS == "windows" {
		const contents = "[ZoneTransfer]\r\nZoneId=3\r\n"
		zone := p.source + ":Zone.Identifier"
		if err := os.WriteFile(zone, []byte(contents), 0600); err != nil {
			t.Fatal("unable to create synthetic source zone")
		}
		if _, err := prepareWizardInstall(t.Context(), p.dir, p.source, p.digest); !errors.Is(err, errWizardInstallPolicy) {
			t.Fatal("accepted a marked source during the initial check")
		}
		if err := p.install(t.Context()); !errors.Is(err, errWizardInstallPolicy) {
			t.Fatal("unexpected source zone handling")
		}
		if retained, err := os.ReadFile(zone); err != nil || string(retained) != contents {
			t.Fatal("source marking changed")
		}
	} else {
		if os.Chmod(filepath.Dir(p.dir), 0777) != nil {
			t.Fatal("cannot simulate shared parent")
		}
		if err := p.install(t.Context()); !errors.Is(err, errWizardInstallParent) {
			t.Fatal("accepted shared parent")
		}
	}
	expectWizardInstallAbsent(t, p.dir)
}

func TestWizardInstallLateChanges(t *testing.T) {
	for _, change := range []string{"source", "parent", "profile", "cancel"} {
		t.Run(change, func(t *testing.T) {
			p := newWizardInstallTest(t)
			parent := filepath.Dir(p.dir)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch change {
			case "source":
				if err := os.WriteFile(p.source, []byte(strings.Repeat("x", len(installSynthetic))), 0600); err != nil {
					t.Fatal(err)
				}
			case "parent":
				if os.Rename(parent, parent+"-prior") != nil || privatefile.Mkdir(parent) != nil {
					t.Fatal("cannot replace synthetic parent")
				}
			case "profile":
				if privatefile.WriteExclusive(filepath.Join(parent, "site.json"), []byte("test")) != nil {
					t.Fatal("cannot write synthetic marker")
				}
			case "cancel":
				cancel()
			}
			if err := p.install(ctx); err == nil {
				t.Fatal("changed input or cancelled context accepted")
			}
			expectWizardInstallAbsent(t, p.dir)
		})
	}
}

func TestWizardInstallIncomplete(t *testing.T) {
	for _, event := range []string{"short", "changed", "cancel", "conflict", "unrelated"} {
		t.Run(event, func(t *testing.T) {
			p := newWizardInstallTest(t)
			if err := privatefile.Mkdir(p.dir); err != nil {
				t.Fatal(err)
			}
			dir, err := os.OpenRoot(p.dir)
			if err != nil {
				t.Fatal(err)
			}
			defer dir.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			file := filepath.Join(p.dir, wizardInstallStaging)
			target := filepath.Join(p.dir, wizardProgramName())
			data := installSynthetic
			switch event {
			case "short":
				data = data[:10]
			case "changed":
				data = strings.Repeat("x", len(data))
			case "cancel":
				cancel()
			case "conflict":
				if err := privatefile.WriteExclusive(target, []byte("preserve")); err != nil {
					t.Fatal(err)
				}
			case "unrelated":
				if err := privatefile.WriteExclusive(filepath.Join(p.dir, "other"), []byte("preserve")); err != nil {
					t.Fatal(err)
				}
			}
			if err := privatefile.WriteExclusive(file, []byte(data)); err != nil {
				t.Fatal(err)
			}
			id, err := dir.Stat(wizardInstallStaging)
			if err != nil || !errors.Is(p.publish(ctx, dir, id), errWizardInstallPartial) {
				t.Fatal("partial publication reported as successful")
			}
			if saved, err := os.ReadFile(file); err != nil || string(saved) != data {
				t.Fatal("incomplete file not preserved")
			}
			if event == "conflict" {
				if saved, err := os.ReadFile(target); err != nil || string(saved) != "preserve" {
					t.Fatal("existing file modified")
				}
			} else {
				expectWizardInstallAbsent(t, target)
			}
			if p.install(t.Context()) == nil {
				t.Fatal("reused a partial destination")
			}
		})
	}
}

func TestWizardInstallConcurrent(t *testing.T) {
	p := newWizardInstallTest(t)
	peer, err := prepareWizardInstall(t.Context(), p.dir, p.source, p.digest)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	for _, plan := range []*wizardInstall{p, peer} {
		go func() { done <- plan.install(t.Context()) }()
	}
	first, second := <-done, <-done
	if (first == nil) == (second == nil) {
		t.Fatalf("expected one installation, got %v and %v", first, second)
	}
	verifyWizardInstall(t, p.dir, p.source, p.digest)
}

func TestWizardInstallConfirmation(t *testing.T) {
	for _, outcome := range []string{"install", "cancel", "conflict"} {
		t.Run(outcome, func(t *testing.T) {
			p := newWizardInstallTest(t)
			w := newSetupWizard("", nil, "127.0.0.1:14001")
			w.install = &wizardInstallSession{wizardInstall: p}
			for _, path := range []string{"/", "/site.css", "/install.js", "/wizard.js"} {
				req := httptest.NewRequest("GET", path, nil)
				req.Host = w.host
				rec := httptest.NewRecorder()
				w.ServeHTTP(rec, req)
				if (rec.Code == 200) == (path == "/wizard.js") || bytes.Contains(rec.Body.Bytes(), []byte(p.digest)) || bytes.Contains(rec.Body.Bytes(), []byte(p.dir)) {
					t.Fatal("install details exposed or wrong asset mode")
				}
			}
			send := func(data string, code int) string {
				t.Helper()
				req := wizardPOST(w, []byte(data))
				req.URL.Path = "/api/install"
				rec := httptest.NewRecorder()
				w.ServeHTTP(rec, req)
				body := rec.Body.String()
				if rec.Code != code || rec.Header().Get("Cache-Control") != "no-store" || strings.Contains(body, filepath.Base(p.source)) ||
					strings.Contains(body, hex.EncodeToString(w.key[:])) {
					t.Fatalf("invalid response or private detail, HTTP %d instead of %d", rec.Code, code)
				}
				return body
			}
			msg := func(action string, nonce int, extra string) string {
				return fmt.Sprintf(`{"action":%q,"nonce":"%032x"%s}`, action, nonce, extra)
			}
			confirm := func(n, checked int) string {
				return msg("install", n, fmt.Sprintf(`,"approved":true,"checked_nonce":"%032x"`, checked))
			}
			req := wizardPOST(w, []byte(msg("check", 1, "")))
			req.URL.Path = "/api/install"
			req.Header.Del("X-Sahara-Proof")
			rec := httptest.NewRecorder()
			w.ServeHTTP(rec, req)
			if rec.Code != 403 || rec.Body.Len() != 0 {
				t.Fatal("unsigned install request")
			}
			rec = httptest.NewRecorder()
			w.ServeHTTP(rec, wizardPOST(w, wizardBody(t, "create", wizardSite(t))))
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatal("site creation available in installation mode")
			}
			send(confirm(1, 2), 409)
			for _, forbidden := range []string{`,"dir":"elsewhere"`, `,"program":"bytes"`, `,"sha256":"change"`, `,"action":"install"`, `,"token":"private"`} {
				send(msg("check", 2, forbidden), 400)
			}
			var preview map[string]string
			if json.Unmarshal([]byte(send(msg("check", 2, ""), 200)), &preview) != nil || len(preview) != 5 ||
				preview["version"] != control.Version || preview["platform"] != runtime.GOOS+"/"+runtime.GOARCH ||
				preview["target"] != filepath.Join(p.dir, wizardProgramName()) || preview["sha256"] != p.digest || preview["status"] != "checked" {
				t.Fatal("incorrect fixed installation preview")
			}
			send(msg("check", 2, ""), 409)
			send(msg("check", 3, ""), 200)
			send(strings.Replace(confirm(4, 3), "true", "false", 1), 400)
			send(confirm(4, 2), 409)
			expectWizardInstallAbsent(t, p.dir)
			switch outcome {
			case "install":
				send(confirm(5, 3), 201)
				verifyWizardInstall(t, p.dir, p.source, p.digest)
			case "cancel":
				send(msg("cancel", 5, ""), 200)
				expectWizardInstallAbsent(t, p.dir)
			case "conflict":
				if err := privatefile.WriteExclusive(p.dir, []byte("preserve")); err != nil {
					t.Fatal(err)
				}
				send(confirm(5, 3), 409)
				if saved, err := os.ReadFile(p.dir); err != nil || string(saved) != "preserve" {
					t.Fatal("late destination changed")
				}
			}
			send(confirm(6, 3), 410)
			select {
			case <-w.done:
			default:
				t.Fatal("wizard remained open")
			}
		})
	}
}
