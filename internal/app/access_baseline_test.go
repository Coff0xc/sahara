package app

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/backup"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
	"github.com/Coff0xc/sahara/internal/staffsso"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/updates"
)

type baselineFixture struct {
	*testing.T
	signing, trust, pin, file, receipt string
	sensitive                          []string
}

func newBaseline(t *testing.T) *baselineFixture {
	f := &baselineFixture{T: t, signing: filepath.Join(siteSnapshotFolder(t), "private.baseline.key"),
		trust: filepath.Join(siteSnapshotFolder(t), "public.baseline.pub"), file: filepath.Join(siteSnapshotFolder(t), "a.baseline.json")}
	var key struct {
		Pin string `json:"trust_sha256"`
	}
	if json.Unmarshal(f.cli(nil, "keygen", "--signing-key", f.signing, "--trust", f.trust), &key) != nil || !proofDigest(key.Pin) {
		t.Fatal("key creation")
	}
	f.pin = key.Pin
	return f
}

func (f *baselineFixture) redacted(s string) {
	f.Helper()
	for _, private := range append(slices.Clone(f.sensitive), f.signing, f.trust, "私密备份", "opaque-person", "private-account", "private-service", "offline-1", "example.invalid", "sa1.", "op1.", "fixture-person") {
		if private != "" && strings.Contains(s, private) {
			f.Fatal("private data disclosed")
		}
	}
}

func (f *baselineFixture) cli(want error, args ...string) []byte {
	f.Helper()
	var out, diag bytes.Buffer
	err := Run(f.Context(), append([]string{"access-baseline"}, args...), &out, &diag)
	f.redacted(out.String() + diag.String() + fmt.Sprint(err))
	if !errors.Is(err, want) || diag.Len() != 0 {
		f.Fatal(args[0], "expected", want, "got", err)
	}
	return out.Bytes()
}

func (f *baselineFixture) check(want error, op, flag, dir string, extra ...string) baselineReport {
	f.Helper()
	args := []string{op, "--trust", f.trust, "--trust-sha256", f.pin}
	if flag != "" {
		args = append(args, flag, dir)
	}
	if op == "capture" {
		args = append(args, "--sequence", "7", "--signing-key", f.signing, "--output", f.file)
	} else {
		seq := "--latest-sequence"
		if op == "inspect" {
			seq = "--sequence"
		}
		args = append(args, seq, "7", "--baseline", f.file, "--baseline-sha256", f.receipt)
	}
	var before map[string]sampleFile
	if dir != "" {
		before = storageFiles(f.T, dir)
	}
	out := f.cli(want, append(args, extra...)...)
	if dir != "" && !maps.Equal(before, storageFiles(f.T, dir)) {
		f.Fatal("read-only comparison modified a source")
	}
	var r baselineReport
	if json.Unmarshal(out, &r) != nil || r.Release || r.Current || r.Action != op {
		f.Fatal("unexpected baseline result")
	}
	if want != nil && want != errBaselineChanged && (r.Status != "unverified" || r.Observed != nil || r.Reason == "" || r.Digest != "") {
		f.Fatal("bad failed result")
	}
	if op == "capture" && want == nil {
		raw := updateRead(f.T, f.file)
		f.redacted(string(raw))
		if r.Status != "captured" || r.Digest != updates.Digest(raw) {
			f.Fatal("bad capture receipt")
		}
		f.receipt = r.Digest
	}
	return r
}

func TestAccessBaselineManagedRollback(t *testing.T) {
	root, site := testLocalSite(t)
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	f := newBaseline(t)
	f.sensitive = []string{cfg.AuditKey, cfg.AdminToken, cfg.ApproverToken}
	folder := siteSnapshotFolder(t)
	ops := operator.Registry{StateDir: cfg.StateDir, AuditKey: cfg.AuditKey}
	svc := serviceaccount.Registry{StateDir: cfg.StateDir, AuditKey: cfg.AuditKey}
	apply := func(m operator.Mutation) {
		t.Helper()
		if _, err := ops.Apply(t.Context(), m, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	apply(operator.Mutation{Action: "create", ID: "private-account", Role: operator.Evidence, Lifetime: time.Hour, Output: filepath.Join(folder, "login.token"), Password: []byte("fixture-person-synthetic-only")})
	if _, err := svc.Issue("private-service", serviceaccount.Monitor, filepath.Join(folder, "monitor.token"), time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	var account struct{ Digest, MAC string }
	raw := updateRead(t, filepath.Join(cfg.StateDir, "service-accounts", "account-private-service.json"))
	if json.Unmarshal(raw, &account) != nil || !proofDigest(account.Digest) || !proofDigest(account.MAC) {
		t.Fatal("invalid private fixture")
	}
	f.sensitive = append(f.sensitive, account.Digest, account.MAC)
	archive := filepath.Join(folder, "site.tar.age")
	key := filepath.Join(siteSnapshotFolder(t), "archive.key")
	restored := filepath.Join(siteSnapshotFolder(t), "recovered")
	runSnapshotTest(t, true, "keygen", "--key", key)
	runSnapshotTest(t, true, "create", "--site", root, "--key", key, "--output", archive)
	runSnapshotTest(t, true, "restore", "--input", archive, "--key", key, "--restore-to", restored, "--accept-identity-rollback")
	f.check(nil, "capture", "--site", root)
	if r := f.check(nil, "verify", "--site", root); r.Status != "matched_at_capture" || r.StreamChanged == nil || *r.StreamChanged {
		t.Fatal("same source not recognized")
	}
	f.check(errBaselineChanged, "verify", "--site", restored)
	if r := f.check(nil, "verify", "--site", restored, "--expect-renewed-stream"); r.Status != "matched_at_capture" || r.StreamChanged == nil || !*r.StreamChanged {
		t.Fatal("expected isolated stream")
	}
	release, err := lockSiteManifest(root, false)
	if err != nil {
		t.Fatal(err)
	}
	f.check(errBaselineBusy, "verify", "--site", root)
	release()
	// Only change the original, isolated, synthetic site after the recovery point.
	apply(operator.Mutation{Action: "role", ID: "private-account", Revision: 1, Role: operator.Analyst})
	f.file = filepath.Join(folder, "reduced.baseline.json")
	f.check(nil, "capture", "--site", root)
	if r := f.check(errBaselineChanged, "verify", "--site", restored, "--expect-renewed-stream"); !slices.Contains(r.Differences, "operator_grants") {
		t.Fatal("role rollback not detected")
	}
	apply(operator.Mutation{Action: "revoke", ID: "private-account", Revision: 2})
	if _, err := svc.Revoke("private-service", time.Now()); err != nil {
		t.Fatal(err)
	}
	hub, err := store.Open(t.Context(), filepath.Join(cfg.StateDir, "control.db"), cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := nodes.New(hub, cfg.MaxNodes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = reg.RotateEvidenceKey(t.Context(), site.NodeID, 1); err != nil {
		t.Fatal(err)
	}
	if _, err = reg.Credential(t.Context(), site.NodeID, 2, false); err != nil {
		t.Fatal(err)
	}
	if err = hub.Close(); err != nil {
		t.Fatal(err)
	}
	f.file = filepath.Join(folder, "latest.baseline.json")
	f.check(nil, "capture", "--site", root)
	r := f.check(errBaselineChanged, "verify", "--site", restored, "--expect-renewed-stream")
	for _, name := range []string{"operator_revocations_decreased", "service_revocations_decreased", "node_revocations_decreased", "operator_grants", "operator_history", "node_key_history", "node_credentials", "audit_chain"} {
		if !slices.Contains(r.Differences, name) {
			t.Fatal("missed", name, r.Differences)
		}
	}
}

func TestAccessBaselineStandalone(t *testing.T) {
	s := standaloneRetentionFixture(t)
	f := newBaseline(t)
	f.sensitive = []string{s.cfg.AdminToken, s.cfg.AuditKey}
	f.check(errBaselineUser, "capture", "--state-dir", s.root)
	ops := operator.Registry{StateDir: s.root, AuditKey: s.cfg.AuditKey}
	svc := serviceaccount.Registry{StateDir: s.root, AuditKey: s.cfg.AuditKey}
	enroll := func(dir, subject string) {
		reg := operator.Registry{StateDir: dir, AuditKey: s.cfg.AuditKey}
		_, err := reg.Apply(t.Context(), operator.Mutation{Action: "enroll", ID: "private-account", Role: operator.Evidence,
			Identity: operator.Identity{Issuer: "https://identity.example.invalid", ClientID: "example-client", Subject: subject}, Lifetime: time.Hour}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
	}
	enroll(s.root, "opaque-person-a")
	f.check(errBaselineService, "capture", "--state-dir", s.root)
	if _, err := svc.Issue("private-service", serviceaccount.SIEM, filepath.Join(siteSnapshotFolder(t), "integration.token"), time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	f.check(nil, "capture", "--state-dir", s.root)
	isolated := filepath.Join(siteSnapshotFolder(t), "isolated")
	// This exercises the product's real independent database restore. It
	// intentionally does not carry over the operator or service registries.
	source := filepath.Join(siteSnapshotFolder(t), "clean-point.db")
	if err := privatefile.WriteExclusive(source, updateRead(t, filepath.Join(s.root, "control.db"))); err != nil {
		t.Fatal(err)
	}
	if _, err := backup.Restore(t.Context(), source, isolated, s.cfg.AuditKey); err != nil {
		t.Fatal(err)
	}
	copyFile := func(name string) {
		t.Helper()
		if err := privatefile.WriteExclusive(filepath.Join(isolated, name), updateRead(t, filepath.Join(s.root, name))); err != nil {
			t.Fatal(err)
		}
	}
	copyFile(".env")
	inspect := func(want error) baselineReport {
		t.Helper()
		return f.check(want, "verify", "--state-dir", isolated, "--expect-renewed-stream")
	}
	inspect(errBaselineUser)
	copyFile("operators.db")
	inspect(errBaselineService)
	if err := privatefile.Mkdir(filepath.Join(isolated, "service-accounts")); err != nil {
		t.Fatal(err)
	}
	copyFile("service-accounts/account-private-service.json")
	if r := inspect(nil); r.Expected == nil || r.Expected.Operators != 1 || r.Expected.Services != 1 {
		t.Fatal("missing declared registry")
	}
	if _, err := ops.Apply(t.Context(), operator.Mutation{Action: "suspend", ID: "private-account", Revision: 1}, time.Now()); err != nil {
		t.Fatal(err)
	}
	f.file = filepath.Join(siteSnapshotFolder(t), "suspended.baseline.json")
	f.check(nil, "capture", "--state-dir", s.root)
	if got := inspect(errBaselineChanged); !slices.Contains(got.Differences, "operator_suspensions_decreased") {
		t.Fatal("suspension rollback")
	}
	// A new authenticated row bearing the same name and role still has a
	// distinct delegated identity. No external IdP is contacted.
	replacement := siteSnapshotFolder(t)
	enroll(replacement, "opaque-person-b")
	updateWrite(t, filepath.Join(isolated, "operators.db"), updateRead(t, filepath.Join(replacement, "operators.db")))
	if got := inspect(errBaselineChanged); !slices.Contains(got.Differences, "operator_credentials") {
		t.Fatal("identity substitution")
	}
}

func TestAccessBaselineOffline(t *testing.T) {
	s := standaloneRetentionFixture(t)
	f := newBaseline(t)
	take := func(want error) {
		t.Helper()
		f.check(want, "capture", "--state-dir", s.root, "--no-operators", "--no-services")
	}
	release, err := controlProfileLease(s.root, false)
	if err != nil {
		t.Fatal(err)
	}
	take(errBaselineBusy)
	release()
	lock, err := controlProfileLease(s.root, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"operator", "service-account"} {
		if err := Run(t.Context(), []string{name, "list", "--state-dir", s.root}, io.Discard, io.Discard); !errors.Is(err, errRetentionBusy) {
			t.Fatal("missing lease", name, err)
		}
	}
	lock()
	take(nil)
	if r := f.check(nil, "verify", "--state-dir", s.root); r.Status != "matched_at_capture" {
		t.Fatal("never-used registries")
	}
	if err := privatefile.WriteExclusive(filepath.Join(s.root, "operators.db-wal"), []byte("synthetic-sidecar")); err != nil {
		t.Fatal(err)
	}
	f.check(errBaselineBusy, "verify", "--state-dir", s.root)
}

func TestAccessBaselineReceipt(t *testing.T) {
	s := standaloneRetentionFixture(t)
	f := newBaseline(t)
	f.check(nil, "capture", "--state-dir", s.root, "--no-operators", "--no-services")
	a := updateRead(t, f.file)
	if f.check(nil, "inspect", "", "").Status != "signature_only" {
		t.Fatal("historical inspection")
	}
	f.cli(errBaselineArgs, "verify", "--trust", f.trust)
	f.cli(errBaselineArgs, "verify", "--state-dir", s.root, "--trust", f.trust, "--trust-sha256", f.pin, "--latest-sequence", "7", "--baseline", f.file, "--baseline-sha256", f.receipt, "--no-services")
	f.cli(errBaselineArgs, "verify", "--state-dir", s.root, "--trust", f.trust, "--trust-sha256", f.pin, "--latest-sequence", "7", "--baseline", f.file, "--baseline-sha256", f.receipt, "--latest-sequence", "7")
	f.cli(errBaselineReceipt, "verify", "--state-dir", s.root, "--trust", f.trust, "--trust-sha256", strings.Repeat("1", 64), "--latest-sequence", "7", "--baseline", f.file, "--baseline-sha256", f.receipt)
	f.check(errBaselineReceipt, "verify", "--site", s.root)
	f.cli(errBaselineArgs, "capture", "--ttl", "72h", "--trust", f.trust, "--trust-sha256", f.pin, "--signing-key", f.signing, "--output", f.file, "--sequence", "1", "--site", s.root)
	f.cli(errBaselinePath, "keygen", "--signing-key", filepath.Join(s.root, "bad.baseline.key"), "--trust", filepath.Join(siteSnapshotFolder(t), "unsafe.baseline.pub"))
	parent := siteSnapshotFolder(t)
	nested := filepath.Join(parent, "nested")
	if err := privatefile.Mkdir(nested); err != nil {
		t.Fatal(err)
	}
	updateWrite(t, filepath.Join(parent, fleetAdminManifest), []byte("synthetic"))
	f.cli(errBaselinePath, "capture", "--state-dir", nested, "--trust", f.trust, "--trust-sha256", f.pin,
		"--signing-key", f.signing, "--sequence", "8", "--output", filepath.Join(siteSnapshotFolder(t), "nested.baseline.json"))
	f.cli(errBaselineReceipt, "verify", "--state-dir", s.root, "--trust", f.trust, "--trust-sha256", f.pin, "--latest-sequence", "8", "--baseline", f.file, "--baseline-sha256", f.receipt)
	f.receipt = strings.Repeat("c", 64)
	f.check(errBaselineReceipt, "verify", "--state-dir", s.root)
	var signed baselineSigned
	if json.Unmarshal(a, &signed) != nil {
		t.Fatal("capture")
	}
	private, err := x509.ParsePKCS8PrivateKey(updateRead(t, f.signing))
	if err != nil {
		t.Fatal(err)
	}
	write := func(s baselineSigned) {
		raw, _ := json.Marshal(s)
		raw = append(raw, '\n')
		f.receipt = updates.Digest(raw)
		f.file = filepath.Join(siteSnapshotFolder(t), "synthetic.baseline.json")
		if privatefile.WriteExclusive(f.file, raw) != nil {
			t.Fatal("fixture write")
		}
	}
	signed.Body.State.Counts.Nodes++
	write(signed)
	f.check(errBaselineReceipt, "verify", "--state-dir", s.root)
	signed.Body.State.Counts.Nodes--
	signed.Body.Captured = signed.Body.Captured.Add(-3 * time.Hour)
	signed.Body.Expires = signed.Body.Expires.Add(-3 * time.Hour)
	body, _ := json.Marshal(signed.Body)
	signed.Signature = ed25519.Sign(private.(ed25519.PrivateKey), append([]byte(baselineScope), body...))
	write(signed)
	f.check(errBaselineTime, "verify", "--state-dir", s.root)
	if r := f.check(nil, "inspect", "", ""); r.Status != "signature_only" || !r.Expired || r.Observed != nil {
		t.Fatal("expired proof authorized")
	}
}

func TestAccessBaselineAuthorizationSettings(t *testing.T) {
	s := standaloneRetentionFixture(t)
	f := newBaseline(t)
	f.sensitive = []string{"synthetic-secret-value", "fake-provider", "synthetic-client"}
	path := filepath.Join(siteSnapshotFolder(t), "test.oidc.json")
	const profile = `{"issuer":"https://fake-provider.example.invalid/realm","origin":"https://console.example.invalid","authorization_endpoint":"https://fake-provider.example.invalid/authorize","token_endpoint":"https://fake-provider.example.invalid/token","jwks_uri":"https://fake-provider.example.invalid/jwks","client_id":"synthetic-client","client_secret":"synthetic-secret-value","require_amr_mfa":true}`
	updateWrite(t, path, []byte(profile))
	env := filepath.Join(s.root, ".env")
	body := updateRead(t, env)
	settings := "\nTRAP_CONTROL_TLS_CERT=test.pem\nTRAP_CONTROL_TLS_KEY=test.key\nTRAP_OPERATOR_OIDC_FILE=" + path + "\n"
	updateWrite(t, env, append([]byte(settings), body...))
	cfg, err := config.LoadDirectory(s.root)
	if err != nil || cfg.OperatorOIDCFile != path {
		t.Fatal("synthetic profile not loaded", err)
	}
	if _, err = staffsso.Load(path); err != nil {
		t.Fatal("synthetic provider not loaded", err)
	}
	f.check(nil, "capture", "--state-dir", s.root, "--no-operators", "--no-services")
	f.check(nil, "verify", "--state-dir", s.root)
	first := updateRead(t, f.file)
	f.file = filepath.Join(siteSnapshotFolder(t), "other.baseline.json")
	f.check(nil, "capture", "--state-dir", s.root, "--no-operators", "--no-services")
	var old, current baselineSigned
	if json.Unmarshal(first, &old) != nil || json.Unmarshal(updateRead(t, f.file), &current) != nil {
		t.Fatal("bad baseline")
	}
	for name, value := range old.Body.State.Tags {
		if value == current.Body.State.Tags[name] {
			t.Fatal("reusable authorization digest", name)
		}
	}
	updateWrite(t, path, []byte(strings.Replace(profile, "synthetic-client", "new-synthetic-client", 1)))
	if r := f.check(errBaselineChanged, "verify", "--state-dir", s.root); !slices.Equal(r.Differences, []string{"control_config"}) {
		t.Fatal("wrong configuration diagnosis", r.Differences)
	}
	updateWrite(t, path, []byte("{}"))
	f.check(errBaselineState, "verify", "--state-dir", s.root)
}

func TestAccessBaselineApprovalsAndOrphan(t *testing.T) {
	s := standaloneRetentionFixture(t)
	f := newBaseline(t)
	f.check(nil, "capture", "--state-dir", s.root, "--no-operators", "--no-services")
	hub, err := store.Open(t.Context(), filepath.Join(s.root, "control.db"), s.cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hub.DB.ExecContext(t.Context(), "UPDATE evidence_access_requests SET version=version+1"); err != nil {
		t.Fatal(err)
	}
	if err = hub.Close(); err != nil {
		t.Fatal(err)
	}
	r := f.check(errBaselineChanged, "verify", "--state-dir", s.root)
	if !slices.Contains(r.Differences, "evidence_approvals") {
		t.Fatal("missing approval change", r.Differences)
	}
	svc := serviceaccount.Registry{StateDir: s.root, AuditKey: s.cfg.AuditKey}
	if _, err := svc.Issue("private-service", serviceaccount.SIEM, filepath.Join(siteSnapshotFolder(t), "integration.token"), time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	f.check(errBaselineService, "verify", "--state-dir", s.root)
	f.file = filepath.Join(siteSnapshotFolder(t), "service.baseline.json")
	f.check(nil, "capture", "--state-dir", s.root, "--no-operators")
	orphan := filepath.Join(s.root, "service-accounts", "account-offline-1.json.revoked")
	if err := privatefile.WriteExclusive(orphan, []byte(time.Now().UTC().Format(time.RFC3339Nano)+"\n")); err != nil {
		t.Fatal(err)
	}
	f.check(errBaselineService, "verify", "--state-dir", s.root)
}
