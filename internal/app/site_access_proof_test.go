package app

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
	"github.com/Coff0xc/sahara/internal/updates"
)

func TestSiteAccessProofRecovery(t *testing.T) {
	root, site := testLocalSite(t)
	hub, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(siteSnapshotFolder(t), "offline.tar.age")
	key := filepath.Join(siteSnapshotFolder(t), "archive.key")
	signer := filepath.Join(siteSnapshotFolder(t), "private.access.key")
	trust := filepath.Join(siteSnapshotFolder(t), "trusted.access.pub")
	directory := siteSnapshotFolder(t)
	dest := filepath.Join(siteSnapshotFolder(t), "isolated")
	third := filepath.Join(directory, "latest.access.json")
	account := serviceaccount.Registry{StateDir: hub.StateDir, AuditKey: hub.AuditKey}
	bearer := filepath.Join(siteSnapshotFolder(t), "read.token")
	if _, err := account.Issue("private-monitor", serviceaccount.Monitor, bearer, time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	runSnapshotTest(t, true, "keygen", "--key", key)
	runSnapshotTest(t, true, "create", "--site", root, "--key", key, "--output", archive)
	runSnapshotTest(t, true, "restore", "--input", archive, "--key", key, "--restore-to", dest, "--accept-identity-rollback")
	secrets := []string{root, dest, directory, hub.AdminToken, hub.AuditKey, hub.ApproverToken, site.NodeID, "private-monitor", "sa1.", "private.access.key"}
	run := func(want error, args ...string) []byte {
		t.Helper()
		current, restored := storageFiles(t, root), storageFiles(t, dest)
		var out, diag bytes.Buffer
		err := Run(t.Context(), append([]string{"site-access-proof"}, args...), &out, &diag)
		if !errors.Is(err, want) {
			t.Fatalf("%s: expected %v got %v", args[0], want, err)
		}
		if !maps.Equal(current, storageFiles(t, root)) || !maps.Equal(restored, storageFiles(t, dest)) {
			t.Fatal("proof modified a site")
		}
		if err != nil && !errors.Is(err, errProofChanged) && out.Len() != 0 {
			t.Fatal("invalid proof produced a receipt")
		}
		for _, s := range secrets {
			if strings.Contains(out.String()+diag.String(), s) {
				t.Fatal("unsafe proof output")
			}
		}
		return out.Bytes()
	}
	keygen := []string{"keygen", "--signing-key", signer, "--trust", trust}
	raw := run(nil, keygen...)
	run(errProofPath, keygen...)
	var result struct {
		Pin string `json:"trust_sha256"`
	}
	if json.Unmarshal(raw, &result) != nil || !proofDigest(result.Pin) {
		t.Fatal("missing independent pin")
	}
	secret, err := os.ReadFile(signer)
	if err != nil {
		t.Fatal(err)
	}
	secrets = append(secrets, base64.StdEncoding.EncodeToString(secret))
	run(errProofPath, "keygen", "--signing-key", filepath.Join(directory, "bad.access.key"), "--trust", filepath.Join(directory, "bad.access.pub"))
	issue := func(path string, n int) []string {
		return []string{"issue", "--current", root, "--archive", archive, "--key", key, "--trust", trust, "--trust-sha256", result.Pin,
			"--signing-key", signer, "--sequence", strconv.Itoa(n), "--ttl", "30m", "--output", path}
	}
	verify := func(path, digest string, n int) []string {
		return []string{"verify", "--restored", dest, "--archive", archive, "--key", key, "--trust", trust, "--trust-sha256", result.Pin,
			"--latest-sequence", strconv.Itoa(n), "--proof", path, "--proof-sha256", digest}
	}
	parse := func(raw []byte, n int, status string) proofSummary {
		t.Helper()
		var s proofSummary
		if json.Unmarshal(raw, &s) != nil || s.Scope != "at_registration_only" || s.Sequence != uint64(n) || s.CurrentVerified || s.Release || s.Report.Status != status || !proofDigest(s.Digest) || s.Gap < 0 || !s.Expires.After(s.At) {
			t.Fatal("invalid recovery receipt")
		}
		return s
	}
	first := filepath.Join(directory, "first.access.json")
	issued := parse(run(nil, issue(first, 41)...), 41, "matched")
	run(errProofPath, issue(first, 42)...)
	proof, err := os.ReadFile(first)
	if err != nil || updates.Digest(proof) != issued.Digest {
		t.Fatal("receipt digest")
	}
	for _, s := range secrets {
		if bytes.Contains(proof, []byte(s)) {
			t.Fatal("proof disclosed a secret")
		}
	}
	verified := parse(run(nil, verify(first, issued.Digest, 41)...), 41, "matched")
	if verified.Action != "verify" || verified.At.Before(issued.At) || verified.Gap < issued.Gap {
		t.Fatal("invalid historical window")
	}

	// Synthetic revocation takes place after the first observation. The old
	// report remains historical; a new independent receipt supersedes it.
	if _, err := account.Revoke("private-monitor", time.Now()); err != nil {
		t.Fatal(err)
	}
	changed := parse(run(nil, issue(third, 42)...), 42, "changed")
	if changed.Report.Groups["services"].Differences["revocation_undone"] != 1 {
		t.Fatal("missing post-backup revocation")
	}
	run(errProofReceipt, verify(first, issued.Digest, 42)...)
	run(errProofReceipt, verify(first, changed.Digest, 41)...)
	parse(run(errProofChanged, verify(third, changed.Digest, 42)...), 42, "changed")

	broken := bytes.Replace(proof, []byte(`"sequence":41`), []byte(`"sequence":42`), 1)
	path := filepath.Join(directory, "corrupt.access.json")
	if err := privatefile.WriteExclusive(path, broken); err != nil {
		t.Fatal(err)
	}
	run(errProofReceipt, verify(path, updates.Digest(broken), 42)...)
	bad := verify(first, issued.Digest, 41)
	bad[10] = strings.Repeat("a", 64)
	run(errProofTrust, bad...)
	bad = verify(first, issued.Digest, 41)
	run(errProofArgs, bad[:len(bad)-2]...)
	run(errProofArgs, append(slices.Clone(bad), "--latest-sequence", "41")...)
	run(errProofArgs, append(slices.Clone(bad), "--strict")...)
	bad = issue(filepath.Join(directory, "expired.access.json"), 43)
	bad[16] = "25h"
	run(errProofArgs, bad...)
	bad = issue(filepath.Join(directory, "same.access.json"), 43)
	bad[18] = filepath.Join(filepath.Dir(signer), "same.access.json")
	run(errProofPath, bad...)
	release, err := lockSiteManifest(root, false)
	if err != nil {
		t.Fatal(err)
	}
	run(errSiteBusy, issue(filepath.Join(directory, "busy.access.json"), 43)...)
	release()
	if _, err := os.Stat(filepath.Join(directory, "busy.access.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("busy site produced proof")
	}
	bad = verify(first, issued.Digest, 41)
	bad[2] = root
	run(errAccessUnknown, bad...)

	// Issuing against an unrelated valid site is forbidden. A different
	// genuine archive of this same site cannot stand in for the signed one.
	unrelated, _ := testLocalSite(t)
	bad = issue(filepath.Join(directory, "mismatch.access.json"), 43)
	bad[2] = unrelated
	run(errAccessUnknown, bad...)
	newer := filepath.Join(filepath.Dir(archive), "newer.tar.age")
	runSnapshotTest(t, true, "create", "--site", root, "--key", key, "--output", newer)
	bad = verify(first, issued.Digest, 41)
	bad[4] = newer
	run(errAccessUnknown, bad...)

	p := proofInput{file: first, trust: trust, pin: result.Pin, sequence: 41, receipt: issued.Digest, signing: signer}
	pub, err := p.public()
	if err != nil {
		t.Fatal(err)
	}
	body, err := p.verify(proof, pub, issued.At)
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{body.Report.CheckedAt.Add(-time.Nanosecond), body.Expires, body.Expires.Add(time.Minute)} {
		if _, err := p.verify(proof, pub, at); !errors.Is(err, errProofTime) {
			t.Fatal("out-of-window proof")
		}
	}
	otherPub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.verify(proof, otherPub, issued.At); !errors.Is(err, errProofReceipt) {
		t.Fatal("wrong signature key")
	}
	if _, err := p.private(otherPub); !errors.Is(err, errProofTrust) {
		t.Fatal("mismatched signer accepted")
	}
	body.Report.Groups["operators"] = unknownAccessGroup()
	if body.validate(issued.At) == nil {
		t.Fatal("unknown category became a valid proof")
	}
}

func TestSiteAccessProofOptions(t *testing.T) {
	if err := Run(t.Context(), []string{"site-access-proof", "--help"}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{}, {"verify"}, {"issue", "--sequence", "0"}, {"keygen", "--private-key", "secret"}, {"verify", "--latest-sequence", "-1"}} {
		var out bytes.Buffer
		if err := Run(t.Context(), append([]string{"site-access-proof"}, args...), &out, &out); !errors.Is(err, errProofArgs) || out.Len() != 0 {
			t.Fatal("invalid options not rejected safely")
		}
	}
}
