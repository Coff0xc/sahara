package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

type compareFixture struct {
	dir, public, left, right, other string
	secrets                         []string
}

func (f compareFixture) redacted(t *testing.T, data []byte) {
	t.Helper()
	for _, word := range f.secrets {
		if word != "" && bytes.Contains(data, []byte(word)) {
			t.Fatal("comparison included a source identifier, untrusted text, key or path")
		}
	}
}

func (f compareFixture) command(t *testing.T, expected error, opts ...string) []byte {
	t.Helper()
	args := append([]string{"case-compare", "--public", f.public}, opts...)
	args = append(args, f.left, f.right)
	var out, diag bytes.Buffer
	err := Run(t.Context(), args, &out, &diag)
	if !errors.Is(err, expected) || diag.Len() != 0 || (expected != nil && expected != errCaseCompareMismatch && out.Len() != 0) {
		t.Fatalf("unexpected case comparison result %v (wanted %v), output lengths %d / %d", err, expected, out.Len(), diag.Len())
	}
	if err != nil {
		f.redacted(t, []byte(err.Error()))
	}
	f.redacted(t, out.Bytes())
	return out.Bytes()
}

// Generate real site exports from a private, synthetic center database.
// The compare command receives only detached files. It never opens the
// database or receives the seed.
func syntheticCaseExports(t *testing.T) compareFixture {
	t.Helper()
	ctx := t.Context()
	dir := siteSnapshotFolder(t)
	f := compareFixture{dir: dir, public: filepath.Join(dir, "trusted.pub")}
	private := filepath.Join(siteSnapshotFolder(t), "fixture-only.seed")
	if err := Run(ctx, []string{"case-key", "--private", private, "--public", f.public}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	return exportSyntheticRevisions(t, f, private, filepath.Join(siteSnapshotFolder(t), "control.db"), rand.Text()+rand.Text())
}

func exportSyntheticRevisions(t *testing.T, f compareFixture, private, database, auditKey string) compareFixture {
	t.Helper()
	ctx := t.Context()
	dir := f.dir
	seed, err := casework.ReadKey(private, ed25519.SeedSize)
	if err != nil {
		t.Fatal(err)
	}
	key := ed25519.NewKeyFromSeed(seed)
	defer clear(seed)
	defer clear(key)
	f.secrets = []string{dir, private, "hidden-case-text", "<script", "trusted.pub", "selected-one.json", "selected-two.json",
		hex.EncodeToString(seed), hex.EncodeToString(key.Public().(ed25519.PublicKey))}
	db, err := store.Open(ctx, database, auditKey)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	event := func() string {
		t.Helper()
		session, id := uuid.NewString(), uuid.NewString()
		if _, err := db.DB.ExecContext(ctx, `INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
			VALUES(?,'node-01-http',?,'hidden-case-text','http',1,2,1,'observed',0,'unknown','[]','hidden-case-text','hidden-case-text','[]')`, session, rand.Text()); err != nil {
			t.Fatal(err)
		}
		if _, err := db.DB.ExecContext(ctx, `INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
			VALUES(?,?,1,2,'config','GET','[]','observed',0,'{"body":"hidden-case-text"}')`, id, session); err != nil {
			t.Fatal(err)
		}
		f.secrets = append(f.secrets, id, session)
		return id
	}
	anchor, peer := event(), event()
	main, err := db.OpenCase(ctx, anchor)
	if err != nil {
		t.Fatal(err)
	}
	other, err := db.OpenCase(ctx, peer)
	if err != nil {
		t.Fatal(err)
	}
	export := func(id, name string) string {
		t.Helper()
		b, err := db.ExportCase(ctx, id, key)
		if err != nil {
			t.Fatal(err)
		}
		body, err := json.MarshalIndent(b, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		f.secrets = append(f.secrets, b.KeyID, b.Signature, b.Digest, b.Snapshot.Case.ID, strconv.FormatInt(b.Snapshot.Case.Created, 10))
		path := filepath.Join(dir, name)
		if err := privatefile.WriteExclusive(path, body); err != nil {
			t.Fatal(err)
		}
		return path
	}
	receipt, err := db.ReviewCase(ctx, main.ID, store.CaseReviewInput{Operation: uuid.NewString(), Expected: 1, Action: "associate", Event: peer, Reason: "material_overlap"})
	if err != nil {
		t.Fatal(err)
	}
	f.left = export(main.ID, "selected-one.json")
	withdrawn, err := db.ReviewCase(ctx, main.ID, store.CaseReviewInput{Operation: uuid.NewString(), Expected: 2, Action: "withdraw", Withdraws: receipt.ID, Reason: "independent_activity"})
	if err != nil {
		t.Fatal(err)
	}
	f.secrets = append(f.secrets, receipt.ID, receipt.Reason, withdrawn.ID, withdrawn.Reason)
	f.right = export(main.ID, "selected-two.json")
	f.other = export(other.ID, "different.json")
	return f
}

func TestCaseCompareCommand(t *testing.T) {
	f := syntheticCaseExports(t)
	before := storageFiles(t, f.dir)
	output := filepath.Join(siteSnapshotFolder(t), "review.case-compare.html")
	raw := f.command(t, nil, "--json", "--html", output)
	var r casework.Comparison
	if json.Unmarshal(raw, &r) != nil || !r.BothVerified || !r.Comparable || r.Relation != "review_extension" || r.Details == nil ||
		r.Details.Left.Revision != 2 || r.Details.Right.Revision != 3 || len(r.Details.Reviews) != 1 ||
		r.Details.Reviews[0].Action != "withdraw" || r.Details.Reviews[0].WithdrawnRevision != 2 || len(r.Details.Events) != 1 ||
		r.Details.Events[0].Left != "reviewed" || r.Details.Events[0].Right != "absent" || r.Details.Events[0].Event != r.Details.Reviews[0].Event {
		t.Fatal("actual withdrawal was not distinguished from missing coverage")
	}
	html, err := readUpdateFile(output, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	f.redacted(t, html)
	for _, want := range []string{"案件导出对照", "撤回人工关联", "复核证据不可用", "default-src 'none'", "原关联", "R2"} {
		if !bytes.Contains(html, []byte(want)) {
			t.Fatal("missing HTML detail", want)
		}
	}
	f.command(t, errCaseCompareOutput, "--html", output)
	if preserved, err := os.ReadFile(output); err != nil || !bytes.Equal(preserved, html) {
		t.Fatal("existing file changed")
	}
	en := f.command(t, nil, "--language", "en")
	if !bytes.Contains(en, []byte("Association withdrawn")) || !bytes.Contains(en, []byte("Absence does not prove deletion")) {
		t.Fatal("missing human-readable interpretation")
	}
	reverse := f
	reverse.left, reverse.right = f.right, f.left
	var rejected casework.Comparison
	if json.Unmarshal(reverse.command(t, errCaseCompareMismatch, "--json"), &rejected) != nil || rejected.Reason != "reverse_revision" || rejected.Details != nil {
		t.Fatal("reverse order silently accepted")
	}
	mismatch := f
	mismatch.right = f.other
	stop := filepath.Join(siteSnapshotFolder(t), "stop.case-compare.html")
	out := mismatch.command(t, errCaseCompareMismatch, "--html", stop, "--json")
	if json.Unmarshal(out, &rejected) != nil || rejected.Reason != "different_case" || rejected.Details != nil || bytes.Contains(out, []byte("event_ref")) {
		t.Fatal("unrelated reports merged")
	}
	message, err := readUpdateFile(stop, 1<<20)
	if err != nil || !bytes.Contains(message, []byte("案件编号不同")) || bytes.Contains(message, []byte("<table")) {
		t.Fatal("incompatible case details appeared")
	}
	f.redacted(t, message)
	if !reflect.DeepEqual(before, storageFiles(t, f.dir)) {
		t.Fatal("offline command changed source files")
	}
	var help bytes.Buffer
	if err := Run(t.Context(), []string{"case-compare", "--help"}, &help, io.Discard); err != nil || !strings.Contains(help.String(), "LEFT.json") || !strings.Contains(help.String(), "验签") {
		t.Fatal("missing bilingual help")
	}
}

func TestCaseCompareFiles(t *testing.T) {
	f := syntheticCaseExports(t)
	dir := siteSnapshotFolder(t)
	out := filepath.Join(dir, "unpublished.case-compare.html")
	bad := f
	bad.right = f.left
	bad.command(t, errCaseCompareInput, "--html", out)
	bad = f
	bad.public = sitesPut(t, dir, "wrong.pub", []byte(strings.Repeat("aa", 32)))
	bad.command(t, casework.ErrLeftVerification, "--html", out)
	trustedInfo, err := caseVerificationKeyInfo(f.public)
	if err != nil {
		t.Fatal(err)
	}
	trustedRaw, err := os.ReadFile(f.public)
	if err != nil {
		t.Fatal(err)
	}
	replacement := sitesPut(t, dir, "replacement.pub", trustedRaw)
	if runtime.GOOS != "windows" && os.Chmod(replacement, trustedInfo.Mode().Perm()) != nil {
		t.Fatal("cannot set synthetic replacement permissions")
	}
	if err := os.Chtimes(replacement, trustedInfo.ModTime(), trustedInfo.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := readCaseVerificationKey(replacement, trustedInfo); !errors.Is(err, errCaseCompareKey) {
		t.Fatal("verification key identity was not enforced")
	}
	bad.public = sitesPut(t, dir, "malformed.pub", []byte("hidden-case-text"))
	bad.command(t, errCaseCompareKey)
	bad.public = filepath.Join(dir, "alias.pub")
	extra := sitesPut(t, dir, "separate.pub", []byte(strings.Repeat("ee", 32)))
	if err := os.Link(extra, bad.public); err == nil {
		bad.command(t, errCaseCompareKey)
	}
	bad = f
	var original casework.Bundle
	raw, err := os.ReadFile(f.right)
	if err != nil || json.Unmarshal(raw, &original) != nil {
		t.Fatal("cannot read synthetic right export")
	}
	_, unrelated, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(unrelated)
	different, err := casework.Sign(original.Snapshot, unrelated)
	if err != nil {
		t.Fatal(err)
	}
	resigned, err := json.Marshal(different)
	if err != nil {
		t.Fatal(err)
	}
	bad.right = sitesPut(t, dir, "different-key.json", resigned)
	bad.secrets = append(bad.secrets, different.KeyID, different.Signature, different.Digest)
	bad.command(t, casework.ErrRightVerification, "--html", out)
	bad.right = sitesPut(t, dir, "wrapped.json", []byte(`{"hidden-case-text":"<script>"}`))
	bad.command(t, casework.ErrRightVerification, "--html", out)
	bad.right = sitesPut(t, dir, "big.json", bytes.Repeat([]byte("!"), casework.MaxBundleBytes+1))
	bad.command(t, errCaseCompareInput)
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid signature produced an output")
	}
	for _, extra := range [][]string{{"--language", "other"}, {"--language", "zh", "--language", "en"}, {"--public", f.public}, {"--html", ""}, {"--json", "--json"}, {"--url", "hidden-case-text"}, {"unexpected"}} {
		f.command(t, errCaseCompareUsage, extra...)
	}
	f.command(t, errCaseCompareOutput, "--html", filepath.Join(dir, "misnamed.html"))
	managed := siteSnapshotFolder(t)
	sitesPut(t, managed, "control.db", []byte("synthetic-marker"))
	f.command(t, errCaseCompareOutput, "--html", filepath.Join(managed, "embedded.case-compare.html"))
	bad = f
	bad.right = sitesPut(t, managed, "unused.json", []byte("ignored"))
	bad.command(t, errCaseCompareInput)
	bad.right = filepath.Join(dir, "linked.json")
	if err := os.Link(f.right, bad.right); err == nil {
		bad.command(t, errCaseCompareInput)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(f.left, 0644); err != nil {
			t.Fatal(err)
		}
		f.command(t, errCaseCompareInput)
		if err := os.Chmod(f.public, 0666); err != nil {
			t.Fatal(err)
		}
		f.command(t, errCaseCompareKey)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := runCaseCompare(ctx, []string{"--public", f.public, "--html", out, f.left, f.right}, io.Discard, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatal("cancel ignored", err)
	}
}

func TestCaseCompareExecutable(t *testing.T) {
	if testing.Short() {
		t.Skip("requires a local candidate program")
	}
	if (os.Getenv("SAHARA_TEST_SITE_EXECUTABLE") == "") != (os.Getenv("SAHARA_TEST_SITE_SHA256") == "") {
		t.Fatal("provide candidate and digest together")
	}
	binary := testSiteExecutable(t)
	f := syntheticCaseExports(t)
	home := siteSnapshotFolder(t)
	run := func(success bool, args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Dir = home
		configureSiteCommand(cmd)
		cmd.Env = []string{"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "WINDIR=" + os.Getenv("WINDIR"),
			"HOME=" + home, "USERPROFILE=" + home, "TEMP=" + home, "TMP=" + home, "TMPDIR=" + home,
			"TRAP_CONTROL_URL=invalid", "TRAP_CASE_SIGNING_KEY_FILE=invalid", "GOMAXPROCS=2"}
		var out, diag bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &diag
		err := cmd.Run()
		if (err == nil) != success || cmd.ProcessState == nil || !success && cmd.ProcessState.ExitCode() != 1 || success && diag.Len() != 0 {
			t.Fatal("candidate returned unexpected status", err)
		}
		if args[0] == "case-compare" {
			f.redacted(t, out.Bytes())
			f.redacted(t, diag.Bytes())
		}
		return out.Bytes()
	}
	for _, name := range []string{f.left, f.right} {
		if !bytes.Contains(run(true, "case-verify", "--public", f.public, name), []byte("Verified")) {
			t.Fatal("case-verify regression")
		}
	}
	html := filepath.Join(home, "offline.case-compare.html")
	raw := run(true, "case-compare", "--public", f.public, "--json", "--html", html, f.left, f.right)
	var report casework.Comparison
	if json.Unmarshal(raw, &report) != nil || report.Relation != "review_extension" || report.Details == nil {
		t.Fatal("candidate report")
	}
	page, err := readUpdateFile(html, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	f.redacted(t, page)
	other := run(false, "case-compare", "--public", f.public, "--json", f.left, f.other)
	if !bytes.Contains(other, []byte("different_case")) || bytes.Contains(other, []byte("details")) {
		t.Fatal("incompatible pair was not separated")
	}
	bad := sitesPut(t, home, "malformed.json", []byte("hidden-case-text"))
	if len(run(false, "case-compare", "--public", f.public, "--json", bad, f.right)) != 0 {
		t.Fatal("verification error published data")
	}
}
