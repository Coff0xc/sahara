package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/updates"
)

type updateFixture struct {
	bundle, trust, pin, cache, toolchain string
	keys                                 []ed25519.PrivateKey
	epochs                               []map[string]any
	programs, hashes                     map[string]string
}

func updateWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := privatefile.WriteExclusive(path, data); err != nil {
		t.Fatal(err)
	}
}

func updateRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func updateJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (f *updateFixture) rotate(t *testing.T, first int) {
	t.Helper()
	key, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		t.Fatal(err)
	}
	f.keys = append(f.keys, private)
	f.epochs = append(f.epochs, map[string]any{"first_sequence": first, "spki_der": der})
	data := updateJSON(t, map[string]any{"format": "sahara-update-trust-v1", "keys": f.epochs})
	updateWrite(t, f.trust, data)
	f.pin = updates.Digest(data)
}

func newUpdateFixture(t *testing.T) *updateFixture {
	t.Helper()
	f := &updateFixture{bundle: siteSnapshotFolder(t), trust: filepath.Join(siteSnapshotFolder(t), "trusted.json"),
		cache: filepath.Join(siteSnapshotFolder(t), "release-cache"), programs: map[string]string{}, hashes: map[string]string{}}
	f.rotate(t, 1)
	return f
}

func (f *updateFixture) build(t *testing.T) {
	t.Helper()
	root := siteSnapshotFolder(t)
	updateWrite(t, filepath.Join(root, "go.mod"), []byte("module github.com/Coff0xc/sahara\n\ngo 1.24\n"))
	for _, command := range []string{"sahara", "sahara-guest", "sahara-hivm"} {
		src := filepath.Join(root, "cmd", command)
		if err := privatefile.MkdirAll(src); err != nil {
			t.Fatal(err)
		}
		updateWrite(t, filepath.Join(src, "main.go"), []byte("package main\nfunc main(){panic(\"never run release fixtures\")}\n"))
	}
	f.toolchain = runtime.Version()
	build := func(command, system, arch, name string, asset updates.Artifact) {
		t.Helper()
		dst := filepath.Join(root, name)
		cmd := exec.CommandContext(t.Context(), "go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w -buildid=", "-o", dst, "./cmd/"+command)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off", "GOFLAGS=", "GOTOOLCHAIN=local", "GOPROXY=off", "GOOS="+system, "GOARCH="+arch)
		configureSiteCommand(cmd)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s %v %s", name, err, out)
		}
		program := updateRead(t, dst)
		if err := updates.CheckAssetBuild(bytes.NewReader(program), f.toolchain, asset); err != nil {
			t.Fatalf("checking %s: %v", name, err)
		}
		f.hashes[name] = updates.Digest(program)
		updateWrite(t, filepath.Join(f.bundle, name), program)
	}
	for _, system := range []string{"windows", "darwin", "linux"} {
		for _, arch := range []string{"amd64", "arm64"} {
			target := system + "/" + arch
			name := "sahara-" + system + "-" + arch
			if system == "windows" {
				name += ".exe"
			}
			f.programs[target] = name
			build("sahara", system, arch, name, updates.Artifact{Target: target, Name: name})
		}
	}
	for _, command := range []string{"sahara-guest", "sahara-hivm"} {
		name := command + "-linux-amd64"
		build(command, "linux", "amd64", name, updates.Artifact{Name: name})
	}
	for _, name := range []string{"sahara.sbom.cdx.json", "sahara-source.tar.gz", "release-notes.md", "sahara-image-linux-amd64.tar"} {
		data := []byte("synthetic " + name)
		f.hashes[name] = updates.Digest(data)
		updateWrite(t, filepath.Join(f.bundle, name), data)
	}
}

func (f *updateFixture) inventory(t *testing.T, version string) {
	t.Helper()
	p := map[string]any{"source": updates.Source, "format": 1, "version": version, "commit": strings.Repeat("1", 40), "tree": strings.Repeat("2", 40),
		"go_version": f.toolchain, "built_at": time.Now().UTC().Add(-time.Hour), "programs": f.programs, "control_schema": store.SchemaVersion, "sha256": f.hashes,
		"helpers": map[string]string{"sahara-hivm": "sahara-hivm-linux-amd64", "sahara-guest": "sahara-guest-linux-amd64"},
		"image":   map[string]any{"target": "linux/amd64", "control_schema": store.SchemaVersion, "archive": "sahara-image-linux-amd64.tar", "binary_sha256": f.hashes["sahara-linux-amd64"]}}
	raw := updateJSON(t, p)
	updateWrite(t, filepath.Join(f.bundle, updates.ProvenanceName), raw)
	names := []string{}
	for name := range f.hashes {
		names = append(names, name)
	}
	slices.Sort(names)
	sums := updates.Digest(raw) + "  " + updates.ProvenanceName + "\n"
	for _, name := range names {
		if name == "release-notes.md" {
			sums = f.hashes[name] + "  " + name + "\n" + sums
			continue
		}
		sums += f.hashes[name] + "  " + name + "\n"
	}
	updateWrite(t, filepath.Join(f.bundle, updates.SumsName), []byte(sums))
}

func (f *updateFixture) run(t *testing.T, op string, want error, extra ...string) []byte {
	t.Helper()
	args := []string{op, "--trust", f.trust, "--trust-sha256", f.pin}
	if op != "status" {
		args = append(args, "--bundle", f.bundle)
	}
	if op != "prepare" {
		args = append(args, "--cache", f.cache)
	}
	args = append(args, extra...)
	var out, diag bytes.Buffer
	err := Run(t.Context(), append([]string{"update"}, args...), &out, &diag)
	if !errors.Is(err, want) || err != nil && out.Len() != 0 {
		t.Fatalf("%s: got %v, want %v", op, err, want)
	}
	for _, v := range []string{f.bundle, f.cache, f.trust, "私密备份"} {
		if strings.Contains(out.String()+diag.String()+fmt.Sprint(err), v) {
			t.Fatalf("update leaked a path")
		}
	}
	return out.Bytes()
}

func (f *updateFixture) prepare(t *testing.T, n int, version string) updates.Manifest {
	t.Helper()
	f.inventory(t, version)
	b := f.run(t, "prepare", nil, "--sequence", fmt.Sprint(n), "--expires", time.Now().Add(24*time.Hour).UTC().Format(time.RFC3339))
	var m updates.Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	f.sign(t, m)
	return m
}

func (f *updateFixture) sign(t *testing.T, m updates.Manifest) {
	t.Helper()
	b, err := m.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	updateWrite(t, filepath.Join(f.bundle, updates.ManifestName), b)
	updateWrite(t, filepath.Join(f.bundle, updates.SignatureName), ed25519.Sign(f.keys[len(f.keys)-1], b))
}

func TestOfflineUpdateCandidate(t *testing.T) {
	if testing.Short() {
		t.Skip("build native programs and isolation helpers offline")
	}
	f := newUpdateFixture(t)
	f.build(t)
	t.Run("reject internally consistent but unrelated helper artifacts at signing preparation", func(t *testing.T) {
		const helper = "sahara-hivm-linux-amd64"
		path := filepath.Join(f.bundle, helper)
		original, digest := updateRead(t, path), f.hashes[helper]
		t.Cleanup(func() {
			updateWrite(t, path, original)
			f.hashes[helper] = digest
		})
		for _, replacement := range []struct {
			name string
			data []byte
		}{
			{"matching checksums for ordinary text", []byte("synthetic non-executable helper")},
			{"matching checksums for the other real helper", updateRead(t, filepath.Join(f.bundle, "sahara-guest-linux-amd64"))},
			{"matching checksums for a foreign native program", updateRead(t, filepath.Join(f.bundle, f.programs["linux/arm64"]))},
		} {
			t.Run(replacement.name, func(t *testing.T) {
				updateWrite(t, path, replacement.data)
				f.hashes[helper] = updates.Digest(replacement.data)
				f.inventory(t, "7.0.0")
				f.run(t, "prepare", updates.ErrRelease, "--sequence", "9", "--expires", time.Now().Add(24*time.Hour).UTC().Format(time.RFC3339))
			})
		}
	})
	m := f.prepare(t, 9, "7.0.0")
	f.run(t, "verify", nil)
	t.Run("reject metadata, policy and binary tampering", func(t *testing.T) {
		trust, pin := f.trust, f.pin
		f.trust = filepath.Join(f.bundle, "untrusted.json")
		updateWrite(t, f.trust, updateRead(t, trust))
		f.run(t, "stage", errUpdatePath)
		f.trust = trust
		other := newUpdateFixture(t)
		f.trust, f.pin = other.trust, other.pin
		f.run(t, "stage", updates.ErrSignature)
		f.trust, f.pin = trust, pin
		for _, field := range []string{updates.ProvenanceName, updates.SumsName, updates.ManifestName, updates.SignatureName} {
			name := filepath.Join(f.bundle, field)
			original := updateRead(t, name)
			updateWrite(t, name, append(original, ' '))
			expected := updates.ErrRelease
			if field == updates.ManifestName || field == updates.SignatureName {
				expected = updates.ErrSignature
			}
			f.run(t, "stage", expected)
			updateWrite(t, name, original)
		}
		corrupt := m
		corrupt.Expires = time.Now().UTC().Add(-time.Second)
		corrupt.Issued = corrupt.Expires.Add(-time.Minute)
		f.sign(t, corrupt)
		f.run(t, "stage", updates.ErrPolicy)
		corrupt = m
		corrupt.Issued = time.Now().UTC().Add(time.Hour)
		f.sign(t, corrupt)
		f.run(t, "stage", updates.ErrPolicy)
		corrupt = m
		corrupt.Programs = slices.Clone(m.Programs)
		corrupt.Programs[0].Name = "../sahara"
		f.sign(t, corrupt)
		f.run(t, "stage", updates.ErrSignature)
		corrupt.Programs[0].Name = m.Programs[0].Name
		corrupt.Programs[0].SHA256 = strings.Repeat("b", 64)
		f.sign(t, corrupt)
		f.run(t, "stage", updates.ErrRelease)
		corrupt = m
		corrupt.Schema--
		f.sign(t, corrupt)
		f.run(t, "stage", updates.ErrRelease)
		m = f.prepare(t, 9, "1.0.0")
		f.run(t, "stage", updates.ErrPolicy)
		m = f.prepare(t, 9, "7.0.0")
		target := runtime.GOOS + "/" + runtime.GOARCH
		path := filepath.Join(f.bundle, f.programs[target])
		payload := updateRead(t, path)
		bad := bytes.Clone(payload)
		bad[len(bad)-1] ^= 1
		updateWrite(t, path, bad)
		f.run(t, "stage", updates.ErrRelease)
		updateWrite(t, path, payload)
		second := filepath.Join(f.bundle, "link.bin")
		if err := os.Link(path, second); err == nil {
			f.run(t, "stage", updates.ErrRelease)
			if err := os.Remove(second); err != nil {
				t.Fatal(err)
			}
		}
		otherTarget := "linux/amd64"
		if otherTarget == target {
			otherTarget = "darwin/arm64"
		}
		foreign := updateRead(t, filepath.Join(f.bundle, f.programs[otherTarget]))
		updateWrite(t, path, foreign)
		f.hashes[f.programs[target]] = updates.Digest(foreign)
		f.inventory(t, m.Version)
		mixed := m
		mixed.Programs = slices.Clone(m.Programs)
		mixed.Provenance = updates.Digest(updateRead(t, filepath.Join(f.bundle, updates.ProvenanceName)))
		mixed.Sums = updates.Digest(updateRead(t, filepath.Join(f.bundle, updates.SumsName)))
		for i := range mixed.Programs {
			if mixed.Programs[i].Target == target {
				mixed.Programs[i].SHA256 = updates.Digest(foreign)
				mixed.Programs[i].Bytes = int64(len(foreign))
			}
		}
		f.sign(t, mixed)
		f.run(t, "stage", updates.ErrRelease)
		f.run(t, "prepare", updates.ErrRelease, "--sequence", "9", "--expires", m.Expires.Format(time.RFC3339))
		f.hashes[f.programs[target]] = updates.Digest(payload)
		updateWrite(t, path, payload)
		m = f.prepare(t, 9, "7.0.0")
	})
	if _, err := os.Lstat(f.cache); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("verify created a candidate cache")
	}
	staged := f.run(t, "stage", nil)
	var info updateResult
	if err := json.Unmarshal(staged, &info); err != nil || info.Installed || info.History != 1 || info.Programs != 6 || info.Sequence != m.Sequence {
		t.Fatalf("unexpected summary: %s", staged)
	}
	f.run(t, "status", nil)
	t.Run("history acceptance at exclusive expiry", func(t *testing.T) {
		dir := candidateDir(f.cache, m.Sequence)
		manifestPath := filepath.Join(dir, updates.ManifestName)
		signaturePath := filepath.Join(dir, updates.SignatureName)
		journalPath := filepath.Join(f.cache, historyName)
		originalManifest, originalSignature, originalJournal := updateRead(t, manifestPath), updateRead(t, signaturePath), updateRead(t, journalPath)
		defer func() {
			updateWrite(t, manifestPath, originalManifest)
			updateWrite(t, signaturePath, originalSignature)
			updateWrite(t, journalPath, originalJournal)
		}()
		expired := m
		expired.Expires = time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
		expired.Issued = expired.Expires.Add(-time.Minute)
		raw, err := expired.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		updateWrite(t, manifestPath, raw)
		updateWrite(t, signaturePath, ed25519.Sign(f.keys[0], raw))
		updateWrite(t, journalPath, []byte(historyHeader+historyLine(m.Sequence, expired.Expires.Unix(), updates.Digest(raw))))
		f.run(t, "status", errUpdateCache)
	})
	f.run(t, "verify", updates.ErrReplay)
	f.run(t, "stage", updates.ErrReplay)
	f.prepare(t, 11, "6.9.0")
	f.run(t, "stage", updates.ErrReplay)
	f.prepare(t, 8, "8.0.0")
	f.run(t, "verify", updates.ErrReplay)
	f.prepare(t, 9, "7.0.0")
	previousTrust := updateRead(t, f.trust)
	f.rotate(t, 10)
	f.run(t, "status", updates.ErrPolicy)
	f.run(t, "stage", updates.ErrPolicy)
	f.prepare(t, 10, "7.0.1")
	f.run(t, "stage", nil)
	f.run(t, "status", nil)
	nextTrust := updateRead(t, f.trust)
	updateWrite(t, f.trust, previousTrust)
	f.pin = updates.Digest(previousTrust)
	f.run(t, "status", errUpdateCache)
	updateWrite(t, f.trust, nextTrust)
	f.pin = updates.Digest(nextTrust)
	history := filepath.Join(f.cache, historyName)
	original := updateRead(t, history)
	updateWrite(t, history, []byte(historyHeader))
	f.run(t, "status", errUpdateCache)
	updateWrite(t, history, original)
	lock, err := os.Open(history)
	if err != nil {
		t.Fatal(err)
	}
	if err := lockSiteFile(lock, true); err != nil {
		t.Fatal(err)
	}
	f.run(t, "status", errUpdateCache)
	unlockSiteFile(lock)
	lock.Close()
	f.run(t, "status", nil)
	current := filepath.Join(candidateDir(f.cache, 10), stagedName)
	updateWrite(t, current, []byte("corrupt binary"))
	f.run(t, "status", updates.ErrRelease)
}

func TestOfflineUpdateInvalidInput(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := runUpdate(ctx, []string{"status", "--cache", "x", "--trust", "y", "--trust-sha256", "z"}, io.Discard, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	f := newUpdateFixture(t)
	f.run(t, "verify", updates.ErrSignature)
	f.pin = strings.Repeat("0", 64)
	f.run(t, "verify", updates.ErrTrust)
	f.cache = filepath.Join(f.bundle, "cache")
	f.run(t, "verify", errUpdatePath)
	f.cache = filepath.Join(siteSnapshotFolder(t), "sub", "cache")
	if err := privatefile.Mkdir(filepath.Dir(f.cache)); err != nil {
		t.Fatal(err)
	}
	updateWrite(t, filepath.Join(filepath.Dir(filepath.Dir(f.cache)), "site.json"), []byte("{}"))
	f.run(t, "verify", errUpdatePath)
	t.Run("cache identities and equal-length journal changes", func(t *testing.T) {
		f := newUpdateFixture(t)
		o := updateOptions{op: "stage", cache: f.cache, trustFile: f.trust, pin: f.pin}
		if err := o.resolve(); err != nil {
			t.Fatal(err)
		}
		parent := filepath.Dir(o.cache)
		moved := filepath.Join(siteSnapshotFolder(t), "original-parent")
		if err := os.Rename(parent, moved); err != nil {
			t.Fatal(err)
		}
		if err := privatefile.Mkdir(parent); err != nil {
			t.Fatal(err)
		}
		if _, _, err := o.history(t.Context()); !errors.Is(err, errUpdateCache) {
			t.Fatalf("replaced parent permitted cache initialization: %v", err)
		}
		if _, err := os.Lstat(o.cache); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("cache appeared in the replacement parent")
		}
		if err := o.resolve(); err != nil {
			t.Fatal(err)
		}
		h, release, err := o.history(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		if !h.unchanged() {
			t.Fatal("new cache did not match its history")
		}
		log, err := os.OpenFile(filepath.Join(o.cache, historyName), os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, writeErr := log.WriteAt([]byte("S"), 0)
		if err := errors.Join(writeErr, log.Close()); err != nil {
			t.Fatal(err)
		}
		if h.unchanged() {
			t.Fatal("same-length history rewrite went undetected")
		}
	})
}
