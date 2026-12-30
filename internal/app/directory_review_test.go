package app

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/directoryreview"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/store"
)

const (
	organizationReviewID    = "synthetic-employee"
	organizationReviewSub   = "issuer-only-pairwise-subject"
	organizationReviewEntry = "0a2bc671-a8cf-4235-a46a-1615c15a5314"
	organizationReviewSite  = "synthetic/region/site/region"
)

type directoryFixture struct {
	root, pki, folder, source, pin, audit string
}

func testDirectoryReview(t *testing.T) directoryFixture {
	return testDirectoryReviewForSite(t, "")
}

func testDirectoryReviewForSite(t *testing.T, site string) directoryFixture {
	t.Helper()
	f := directoryFixture{root: siteSnapshotFolder(t), pki: siteSnapshotFolder(t), folder: siteSnapshotFolder(t), audit: strings.Repeat("synthetic-audit", 4)}
	const profile = `{"issuer":"https://identity.example.invalid","origin":"https://127.0.0.1","authorization_endpoint":"https://identity.example.invalid/auth","token_endpoint":"https://identity.example.invalid/token","jwks_uri":"https://identity.example.invalid/keys","client_id":"only-this-client","client_secret":"private-synthetic-only"}`
	tlsCert, _, tlsKey, err := newLoopbackSensorPair()
	if err != nil {
		t.Fatal("synthetic certificate")
	}
	defer clear(tlsKey)
	for name, body := range map[string][]byte{"issuer.oidc.json": []byte(profile), "control.pem": tlsCert, "control.key": tlsKey} {
		if privatefile.WriteExclusive(filepath.Join(f.pki, name), body) != nil {
			t.Fatal("temporary issuer profile")
		}
	}
	env := []string{
		"TRAP_AUDIT_KEY=" + f.audit,
		"TRAP_CONTROL_TLS_CERT=" + filepath.Join(f.pki, "control.pem"),
		"TRAP_CONTROL_TLS_KEY=" + filepath.Join(f.pki, "control.key"),
		"TRAP_OPERATOR_OIDC_FILE=" + filepath.Join(f.pki, "issuer.oidc.json"),
	}
	if site != "" {
		env = append(env, "TRAP_ENTERPRISE_SITE="+site)
	}
	if privatefile.WriteExclusive(filepath.Join(f.root, ".env"), []byte(strings.Join(env, "\n")+"\n")) != nil {
		t.Fatal("temporary control profile")
	}
	db, err := store.Open(t.Context(), filepath.Join(f.root, "control.db"), f.audit)
	if err != nil || db.Close() != nil {
		t.Fatal("temporary control")
	}
	registry := operator.Registry{StateDir: f.root, AuditKey: f.audit}
	if _, err := registry.Apply(t.Context(), operator.Mutation{Action: "enroll", ID: organizationReviewID, Role: operator.Auditor, Lifetime: time.Hour,
		Identity: operator.Identity{Issuer: "https://identity.example.invalid", ClientID: "only-this-client", Subject: organizationReviewSub}}, time.Now()); err != nil {
		t.Fatal("synthetic OIDC enrollment")
	}
	data := []byte(`{"format":"sahara-directory-snapshot-v1","source":"ad","captured_at":"` + time.Now().UTC().Add(-2*time.Minute).Format(time.RFC3339) + `","issuer":"https://identity.example.invalid","client_id":"only-this-client","rows":[{"entry_uuid":"` + organizationReviewEntry + `","sub":"` + organizationReviewSub + `","enabled":true,"expires_at":"never"}]}`)
	return f.withInput(t, "review", data)
}

func TestDirectoryReviewIndependentlySignedReceipt(t *testing.T) {
	f := testDirectoryReviewForSite(t, organizationReviewSite)
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(private)
	key := hex.EncodeToString(public)
	writeReceipt := func(f directoryFixture, name, site, approved string, sign bool) []string {
		t.Helper()
		body := map[string]string{
			"format": directoryreview.ReceiptFormat, "site": site, "snapshot_sha256": f.pin, "approved_at": approved,
		}
		// Independently use the standard JSON map-key ordering; these fixed
		// receipt identifiers contain no characters with special escaping.
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		sig := ed25519.Sign(private, append([]byte("sahara:directory-receipt:v1\x00"), raw...))
		if !sign {
			sig[0] ^= 1
		}
		body["signature"] = hex.EncodeToString(sig)
		raw, err = json.Marshal(body)
		path := filepath.Join(f.folder, name+".receipt.json")
		if err != nil || privatefile.WriteExclusive(path, raw) != nil {
			t.Fatal("write independently approved synthetic receipt")
		}
		return []string{"--receipt", path, "--receipt-key", key}
	}
	approved := time.Now().UTC().Truncate(time.Second).Format(time.RFC3339)
	valid := writeReceipt(f, "approved", organizationReviewSite, approved, true)
	if r := f.result(t, nil, valid...); !r.ReceiptVerified || !r.Compared || r.Clear != 1 {
		t.Fatal("signed export did not establish the independently confirmed scope", r)
	}
	if r := f.result(t, nil); r.ReceiptVerified {
		t.Fatal("unsigned legacy export claimed a signed receipt")
	}
	invalid := [][]string{
		writeReceipt(f, "different-site", "synthetic/region/other/region", approved, true),
		writeReceipt(f, "forged", organizationReviewSite, approved, false),
		writeReceipt(f, "future", organizationReviewSite, time.Now().UTC().Add(time.Hour).Format(time.RFC3339), true),
		writeReceipt(f, "before-capture", organizationReviewSite, time.Now().UTC().Add(-time.Hour).Format(time.RFC3339), true),
		{valid[0], valid[1], valid[2], strings.Repeat("0", 64)},
	}
	for _, args := range invalid {
		if r := f.result(t, errDirectoryUnknown, args...); r.ReceiptVerified || r.Compared || r.Reason != "receipt_invalid" {
			t.Fatal("receipt trust boundary was bypassed", r)
		}
	}
	unbound := testDirectoryReview(t)
	if r := unbound.result(t, errDirectoryUnknown, writeReceipt(unbound, "unbound", organizationReviewSite, approved, true)...); r.Reason != "receipt_invalid" || r.ReceiptVerified {
		t.Fatal("signed review accepted a center without an explicit site binding", r)
	}
	data, err := os.ReadFile(f.source)
	if err != nil {
		t.Fatal(err)
	}
	disabled := f.withInput(t, "approved-disabled", bytes.Replace(data, []byte("true"), []byte("false"), 1))
	if r := disabled.result(t, errDirectoryUnknown, valid...); r.Reason != "receipt_invalid" {
		t.Fatal("changed export accepted with old receipt", r)
	}
	newReceipt := writeReceipt(disabled, "disabled", organizationReviewSite, approved, true)
	if r := disabled.result(t, errDirectoryChanged, newReceipt...); !r.ReceiptVerified || !r.Compared || r.Disabled != 1 {
		t.Fatal("signed disabled state was not identified for review", r)
	}
	registry := operator.Registry{StateDir: f.root, AuditKey: f.audit}
	identity := operator.Identity{Issuer: "https://identity.example.invalid", ClientID: "only-this-client", Subject: organizationReviewSub}
	if _, err := registry.FederatedAccount(t.Context(), identity, time.Now()); err != nil {
		t.Fatal("directory review modified existing login eligibility", err)
	}
	if _, err := registry.Apply(t.Context(), operator.Mutation{Action: "suspend", ID: organizationReviewID, Revision: 1}, time.Now()); err != nil {
		t.Fatal("separately authorized account suspension", err)
	}
	if _, err := registry.FederatedAccount(t.Context(), identity, time.Now()); !errors.Is(err, operator.ErrInvalid) {
		t.Fatal("suspended account remained eligible for federated login", err)
	}
	if r := disabled.result(t, errDirectoryUnknown, newReceipt...); r.ActiveOIDC != 0 || r.Reason != "no_active_grants" || !r.ReceiptVerified {
		t.Fatal("subsequent review did not reflect authorized suspension", r)
	}
	t.Log("signed export verified, wrong key/site/time/digest rejected; directory review preserved existing authorization until separate audited suspension")
}

func (f directoryFixture) withInput(t *testing.T, name string, data []byte) directoryFixture {
	t.Helper()
	f.source = filepath.Join(f.folder, name+".directory.json")
	if privatefile.WriteExclusive(f.source, data) != nil {
		t.Fatal("synthetic export")
	}
	sum := sha256.Sum256(data)
	f.pin = hex.EncodeToString(sum[:])
	return f
}

func (f directoryFixture) args() []string {
	return []string{"--state-dir", f.root, "--input", f.source, "--sha256", f.pin}
}

func (f directoryFixture) run(t *testing.T, want error, extra ...string) []byte {
	t.Helper()
	site, cfg, input := storageFiles(t, f.root), storageFiles(t, f.pki), storageFiles(t, f.folder)
	var out, diag bytes.Buffer
	args := append([]string{"directory-review"}, f.args()...)
	err := Run(t.Context(), append(args, extra...), &out, &diag)
	if !errors.Is(err, want) {
		t.Fatal("unexpected directory review status", err)
	}
	if !maps.Equal(site, storageFiles(t, f.root)) || !maps.Equal(cfg, storageFiles(t, f.pki)) || !maps.Equal(input, storageFiles(t, f.folder)) {
		t.Fatal("review changed a protected input")
	}
	for _, private := range []string{organizationReviewEntry, organizationReviewID, organizationReviewSub, f.root, f.source, f.pin, f.audit,
		"identity.example.invalid", "only-this-client", "private-synthetic-only", "PRIVATE KEY"} {
		if strings.Contains(out.String()+diag.String(), private) {
			t.Fatal("private data in shared summary")
		}
	}
	return out.Bytes()
}

func (f directoryFixture) result(t *testing.T, want error, extra ...string) directoryreview.Report {
	t.Helper()
	var report directoryreview.Report
	if json.Unmarshal(f.run(t, want, append(extra, "--json")...), &report) != nil || report.Format != directoryreview.Format {
		t.Fatal("missing directory review report")
	}
	return report
}

func TestDirectoryReviewHelp(t *testing.T) {
	for _, args := range [][]string{{"help", "directory-review"}, {"directory-review", "--help"}} {
		var message bytes.Buffer
		if err := Run(t.Context(), args, &message, &message); err != nil || !strings.Contains(message.String(), directoryUsage) {
			t.Fatal("directory review usage differs between command and help", err)
		}
		if args[0] == "help" && !strings.Contains(message.String(), "directory-review.zh-CN.md") {
			t.Fatal("no directory review guide in topic index")
		}
	}
}

func TestDirectoryReviewCLI(t *testing.T) {
	f := testDirectoryReview(t)
	t.Setenv("TRAP_OPERATOR_OIDC_FILE", "must-not-be-read.oidc.json")
	t.Setenv("TRAP_AUDIT_KEY", "other profile")
	if r := f.result(t, nil); r.Status != "matched" || !r.Compared || !r.DigestMatched || r.Clear != 1 || r.MaxAgeSeconds != 86400 {
		t.Fatal("clean export")
	}
	if r := f.result(t, errDirectoryUnknown, "--max-age", "1m"); r.Reason != "stale_snapshot" || r.Compared {
		t.Fatal("stale export")
	}
	raw, err := os.ReadFile(f.source)
	if err != nil {
		t.Fatal("synthetic export")
	}
	review := f.withInput(t, "disable", bytes.Replace(raw, []byte("true"), []byte("false"), 1))
	if report := review.result(t, errDirectoryChanged); report.Disabled != 1 || report.Status != "review_required" {
		t.Fatal("disabled grant")
	}
	if !bytes.Contains(review.run(t, errDirectoryChanged), []byte("--local-details")) {
		t.Fatal("missing local review guidance")
	}
	values := directoryOptions{state: review.root, input: review.source, pin: review.pin, maxAge: time.Hour}
	var local bytes.Buffer
	if displayDirectoryReview(&local, values.review(t.Context()), true) != nil || !strings.Contains(local.String(), organizationReviewID) ||
		!strings.Contains(local.String(), "修订 1") || strings.Contains(local.String(), organizationReviewEntry) || strings.Contains(local.String(), organizationReviewSub) {
		t.Fatal("local detail scope")
	}
	missing := f.withInput(t, "missing", bytes.Replace(raw, []byte(organizationReviewSub), []byte("other-subject"), 1))
	if report := missing.result(t, errDirectoryUnknown); report.Reason != "incomplete" || report.Missing != 1 || report.UnmatchedRows != 1 {
		t.Fatal("unconfirmed linkage")
	}
	other := f.withInput(t, "provider", bytes.Replace(raw, []byte("only-this-client"), []byte("another-client"), 1))
	if other.result(t, errDirectoryUnknown).Reason != "provider_mismatch" {
		t.Fatal("client boundary")
	}
	other.pin = f.pin
	if other.result(t, errDirectoryUnknown).Reason != "digest_mismatch" {
		t.Fatal("independent receipt")
	}
	// Alter only authorization history, leaving the current account record
	// and its MAC intact. A mere current-account lookup would still match.
	dsn, err := sqliteutil.DSN(filepath.Join(f.root, "operators.db"), url.Values{"mode": {"rw"}})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("UPDATE operator_changes SET mac='invalid-synthetic-history' WHERE id=?", organizationReviewID)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	if report := f.result(t, errDirectoryUnknown); report.Compared || report.Reason != "registry_unavailable" {
		t.Fatal("damaged authorization history accepted")
	}
}

func TestDirectoryReviewOfflineAndBoundaries(t *testing.T) {
	f := testDirectoryReview(t)
	for _, args := range [][]string{
		nil, append(f.args(), "--input", f.source), append(f.args(), "--max-age", "25h"), append(f.args(), "--max-age", "59s"),
		append(f.args(), "--json", "--local-details"), append(f.args(), "--local-details"), append(f.args(), "--json", "--json"),
		{"--state-dir", ".", "--input", f.source, "--sha256", f.pin}, {"--state-dir", f.root, "--input", f.source, "--sha256", "short"},
	} {
		var out bytes.Buffer
		if err := runDirectoryReview(t.Context(), args, &out, &out); err == nil || out.Len() != 0 {
			t.Fatal("unexpected arguments or non-terminal details accepted")
		}
	}
	release, err := controlProfileLease(f.root, false)
	if err != nil {
		t.Fatal("synthetic service lock")
	}
	var out bytes.Buffer
	err = runDirectoryReview(t.Context(), append(f.args(), "--json"), &out, &out)
	release()
	if !errors.Is(err, errDirectoryUnknown) || !bytes.Contains(out.Bytes(), []byte("offline_required")) {
		t.Fatal("review accepted live center")
	}
	inside := f
	inside.folder = f.root
	inside = inside.withInput(t, "misplaced", []byte("{}"))
	if inside.result(t, errDirectoryUnknown).Reason != "snapshot_path" {
		t.Fatal("review accepted a source in the control state")
	}
	for _, marker := range []string{"control.db", fleetAdminManifest, "role.lock"} {
		another := f
		another.folder = siteSnapshotFolder(t)
		if privatefile.WriteExclusive(filepath.Join(another.folder, marker), []byte("synthetic")) != nil {
			t.Fatal("temporary state marker")
		}
		another = another.withInput(t, "misplaced", []byte("{}"))
		if another.result(t, errDirectoryUnknown).Reason != "snapshot_path" {
			t.Fatal("review accepted source in another workload directory", marker)
		}
	}
	if privatefile.WriteExclusive(filepath.Join(f.root, "operators.db-journal"), []byte("synthetic")) != nil {
		t.Fatal("temporary journal")
	}
	if f.result(t, errDirectoryUnknown).Reason != "offline_required" {
		t.Fatal("review ignored pending database work")
	}
	if privatefile.WriteExclusive(filepath.Join(f.root, "site.json"), []byte("{}")) != nil {
		t.Fatal("temporary marker")
	}
	if f.result(t, errDirectoryUnknown).Reason != "standalone_required" {
		t.Fatal("review accepted managed state")
	}
}

func TestDirectoryReviewPrivateSource(t *testing.T) {
	f := testDirectoryReview(t)
	alias := filepath.Join(f.folder, "second.directory.json")
	if err := os.Link(f.source, alias); err != nil {
		t.Skip("test volume cannot create hard links")
	}
	if r := f.result(t, errDirectoryUnknown); r.Reason != "snapshot_path" || r.Compared {
		t.Fatal("accepted a multiply linked directory snapshot")
	}
}

func TestDirectoryReviewExecutable(t *testing.T) {
	if os.Getenv("SAHARA_TEST_SITE_EXECUTABLE") == "" && os.Getenv("SAHARA_DIRECTORY_REVIEW_EXECUTABLE") != "1" {
		t.Skip("set SAHARA_DIRECTORY_REVIEW_EXECUTABLE=1 to build an isolated test candidate")
	}
	binary := testSiteExecutable(t)
	f := testDirectoryReview(t)
	run := func(args []string, expected string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), binary, append([]string{"directory-review"}, args...)...)
		cmd.Dir = siteSnapshotFolder(t)
		configureSiteCommand(cmd)
		out, err := cmd.Output()
		if expected == "" {
			if err == nil || len(out) > 0 {
				t.Fatal("redirected local details were not rejected")
			}
			return
		}
		var r directoryreview.Report
		if (err == nil) != (expected == "matched") || json.Unmarshal(out, &r) != nil || r.Status != expected ||
			bytes.Contains(out, []byte(organizationReviewID)) || bytes.Contains(out, []byte(organizationReviewSub)) {
			t.Fatal("unexpected directory review command result", expected)
		}
	}
	before := storageFiles(t, f.root)
	run(append(f.args(), "--json"), "matched")
	run(append(f.args(), "--max-age", "1m", "--json"), "unknown")
	run(append(f.args(), "--local-details"), "")
	raw, err := os.ReadFile(f.source)
	if err != nil {
		t.Fatal("missing source fixture")
	}
	changed := f.withInput(t, "changed", bytes.Replace(raw, []byte("true"), []byte("false"), 1))
	run(append(changed.args(), "--json"), "review_required")
	if !maps.Equal(before, storageFiles(t, f.root)) {
		t.Fatal("temporary command changed the site")
	}
}
