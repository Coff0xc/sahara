package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/quarantine"
	"github.com/google/uuid"
)

func TestQuarantineExecutable(t *testing.T) {
	vault := filepath.Join(siteSnapshotFolder(t), "audit #21")
	key := filepath.Join(siteSnapshotFolder(t), "separate.qkey")
	input := filepath.Join(siteSnapshotFolder(t), "internal-reference.sample")
	fixture := []byte("approved synthetic file for a local review exercise")
	if privatefile.WriteExclusive(input, fixture) != nil {
		t.Fatal("cannot prepare input")
	}
	hash := sha256.Sum256(fixture)
	digest := hex.EncodeToString(hash[:])
	event := uuid.NewString()
	program := testSiteExecutable(t)
	work := siteSnapshotFolder(t)
	run := func(success bool, action string, extra ...string) quarantine.Report {
		t.Helper()
		args := []string{"quarantine", action, "--directory", vault, "--key", key}
		cmd := exec.CommandContext(t.Context(), program, append(args, extra...)...)
		configureSiteCommand(cmd)
		cmd.Dir = work
		cmd.Env = []string{"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "WINDIR=" + os.Getenv("WINDIR"),
			"HOME=" + work, "USERPROFILE=" + work, "TEMP=" + work, "TMP=" + work, "TMPDIR=" + work,
			"TRAP_STATE_DIR=unrelated", "TRAP_AUDIT_KEY=irrelevant", "GOMAXPROCS=2"}
		var out, diagnostic bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &diagnostic
		err := cmd.Run()
		var r quarantine.Report
		if (err == nil) != success || (!success && out.Len() != 0) || success && (json.Unmarshal(out.Bytes(), &r) != nil ||
			r.Action != action || r.Format != "sahara-quarantine-v1" || len(r.Head) != 64 || diagnostic.Len() != 0) {
			t.Fatalf("unexpected %s response, wanted success %v, exit %v", action, success, err)
		}
		for _, forbidden := range []string{input, vault, key, filepath.Base(input), filepath.Base(key), string(fixture), "unrelated", "irrelevant"} {
			if strings.Contains(out.String()+diagnostic.String(), forbidden) {
				t.Fatal("sensitive output")
			}
		}
		return r
	}
	init := run(true, "init", "--retain-days", "3", "--capacity-mib", "2")
	if init.Capacity != 2<<20 || init.Retention != 3 {
		t.Fatal("limits")
	}
	run(false, "init")
	add := run(true, "import", "--head", init.Head, "--file", input, "--event-id", event, "--sha256", digest)
	if add.Sample == nil || add.Sample.EventID != event || add.Sample.SHA256 != digest || add.RetainedBytes != int64(len(fixture)) || add.Pending != 1 {
		t.Fatal("missing intake")
	}
	id := add.Sample.ID
	run(false, "review", "--id", id, "--head", init.Head, "--decision", "benign")
	reviewed := run(true, "review", "--id", id, "--head", add.Head, "--decision", "suspicious")
	held := run(true, "hold", "--id", id, "--head", reviewed.Head)
	listed := run(true, "list", "--event-id", event, "--filter", "held", "--sha256", digest)
	if listed.Matches != 1 || len(listed.Items) != 1 || listed.Items[0].ID != id || !listed.Items[0].Hold ||
		listed.AsOf == nil || listed.Head != held.Head || listed.Items[0].Review != "suspicious" {
		t.Fatal("listing")
	}
	clear := run(true, "unhold", "--id", id, "--head", held.Head)
	run(false, "expire", "--id", id, "--head", clear.Head, "--confirm-sha256", digest)
	details := run(true, "show", "--id", id, "--head", clear.Head)
	if details.Sample == nil || details.Sample.Hold || details.Sample.Eligible || len(details.History) != 4 ||
		details.History[0].Operation != "import" || details.History[3].Operation != "unhold" {
		t.Fatal("change history")
	}
	fresh := run(true, "verify", "--head", details.Head)
	if fresh.BodiesVerified != 1 || fresh.LedgerEntries != 5 || fresh.Sample != nil || len(fresh.Items) != 0 {
		t.Fatal("verification")
	}
	run(false, "verify", "--head", held.Head)
	run(false, "list", "--offset", "1", "--head", fresh.Head)
	run(false, "expire", "--id", id, "--head", clear.Head)
	analysis := casework.AnalysisReport{Format: "sahara-static-analysis-v1", ID: uuid.NewString(), Case: uuid.NewString(), Event: event, Analyst: uuid.NewString(), At: add.Sample.Imported.UnixMilli(), Sample: digest, Result: "benign"}
	reportPath := filepath.Join(siteSnapshotFolder(t), "approved.analysis.json")
	reportRaw, err := json.Marshal(analysis)
	if err != nil || privatefile.WriteExclusive(reportPath, reportRaw) != nil {
		t.Fatal("analysis fixture")
	}
	reportSum := sha256.Sum256(reportRaw)
	attached := run(true, "analysis", "--id", id, "--head", fresh.Head, "--file", reportPath, "--sha256", hex.EncodeToString(reportSum[:]), "--custodian", uuid.NewString())
	if attached.Sample.LatestAnalysis == nil || attached.Sample.LatestAnalysis.Report != analysis || attached.Sample.Review != "suspicious" {
		t.Fatal("analysis overrode review or was lost")
	}
	if b, err := os.ReadFile(input); err != nil || !bytes.Equal(b, fixture) {
		t.Fatal("intake file changed")
	}
}

type brokenQuarantineOutput struct{}

func (brokenQuarantineOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestQuarantinePathsAndOutput(t *testing.T) {
	root := siteSnapshotFolder(t)
	dir := filepath.Join(root, "new")
	other := siteSnapshotFolder(t)
	key := filepath.Join(other, "vault.qkey")
	normal := []string{"quarantine", "init", "--directory", dir, "--key", key}
	try := func(args []string, success bool) string {
		t.Helper()
		var out, diag bytes.Buffer
		err := Run(t.Context(), args, &out, &diag)
		if (err == nil) != success || !success && (out.Len() != 0 || diag.Len() != 0) {
			t.Fatalf("unexpected argument validation result: %v", err)
		}
		if err != nil && (strings.Contains(err.Error(), key) || strings.Contains(err.Error(), dir)) {
			t.Fatal("leaked path")
		}
		return out.String()
	}
	if !strings.Contains(try([]string{"quarantine", "--help"}, true), "--confirm-sha256") {
		t.Fatal("help")
	}
	for _, bad := range [][]string{
		normal[:1], normal[:2], normal[:4], append(slices.Clone(normal), "--key", key),
		append(slices.Clone(normal), "--directory="+dir), append(slices.Clone(normal), "extra"),
		append(slices.Clone(normal), "--retain-days", "0"), append(slices.Clone(normal), "--capacity-mib", "257"),
		append(slices.Clone(normal), "--head", "unexpected"), append(slices.Clone(normal), "--retain-days", ""),
		{"quarantine", "init", "--directory", dir, "--key", filepath.Join(dir, "vault.qkey")},
		{"quarantine", "init", "--directory", dir, "--key", filepath.Join(other, "wrong.key")},
		{"quarantine", "init", "--directory", "relative", "--key", key},
		{"quarantine", "init", "--directory", dir, "--key", "relative.qkey"},
		{"quarantine", "verify", "--directory", dir, "--key", key},
		{"quarantine", "retrieve", "--directory", dir, "--key", key},
	} {
		try(bad, false)
	}
	for _, p := range []string{dir, key} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("unexpected writes")
		}
	}
	if err := Run(t.Context(), normal, brokenQuarantineOutput{}, io.Discard); err == nil {
		t.Fatal("missing output failure")
	}
	if out := try([]string{"quarantine", "verify", "--directory", dir, "--key", key}, true); !strings.Contains(out, `"ledger_entries":1`) {
		t.Fatal("reconcile committed operation after lost output")
	}
	history := siteSnapshotFolder(t)
	if privatefile.WriteExclusive(filepath.Join(history, historyPlanName), []byte("{}")) != nil {
		t.Fatal("history marker")
	}
	historyVault := filepath.Join(history, "new-vault")
	try([]string{"quarantine", "init", "--directory", historyVault, "--key", filepath.Join(siteSnapshotFolder(t), "new.qkey")}, false)
	historyReport := filepath.Join(history, "new.quarantine.html")
	try([]string{"quarantine", "verify", "--directory", dir, "--key", key, "--html", historyReport}, false)
	for _, p := range []string{historyVault, historyReport} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("unexpected write inside history inventory")
		}
	}
	marker := filepath.Join(root, "site.json")
	if privatefile.WriteExclusive(marker, []byte("{}")) != nil {
		t.Fatal("site marker")
	}
	try([]string{"quarantine", "verify", "--directory", dir, "--key", key}, false)
}

func exerciseQuarantineReports(t *testing.T) []string {
	t.Helper()
	dir := filepath.Join(siteSnapshotFolder(t), "data")
	target := siteSnapshotFolder(t)
	key := filepath.Join(siteSnapshotFolder(t), "hidden-key.qkey")
	input := filepath.Join(siteSnapshotFolder(t), "inert-exercise.sample")
	content := []byte("inert sample for testing static reports")
	if privatefile.WriteExclusive(input, content) != nil {
		t.Fatal("file fixture")
	}
	hash := sha256.Sum256(content)
	pin := hex.EncodeToString(hash[:])
	event := uuid.NewString()
	run := func(ok bool, action string, opts ...string) quarantine.Report {
		t.Helper()
		args := []string{"quarantine", action, "--directory", dir, "--key", key}
		var out bytes.Buffer
		err := Run(t.Context(), append(args, opts...), &out, io.Discard)
		var r quarantine.Report
		if ok != (err == nil) || ok && json.Unmarshal(out.Bytes(), &r) != nil || !ok && out.Len() > 0 {
			t.Fatalf("unexpected %s result: %v", action, err)
		}
		return r
	}
	head := run(true, "init").Head
	empty := filepath.Join(target, "empty.quarantine.html")
	run(true, "verify", "--html", empty)
	run(false, "verify", "--html", empty)
	run(false, "verify", "--html", filepath.Join(filepath.Dir(key), "same.quarantine.html"))
	run(false, "verify", "--html", filepath.Join(target, "report.html"))
	run(false, "import", "--head", head, "--file", input, "--sha256", pin, "--event-id", event, "--html", filepath.Join(target, "import.quarantine.html"))
	r := run(true, "import", "--head", head, "--file", input, "--sha256", pin, "--event-id", event)
	held := run(true, "hold", "--id", r.Sample.ID, "--head", r.Head)
	show := filepath.Join(target, "record.quarantine.html")
	run(true, "show", "--id", r.Sample.ID, "--head", held.Head, "--html", show)
	page := filepath.Join(target, "page.quarantine.html")
	run(true, "list", "--event-id", event, "--filter", "held", "--html", page)
	no := filepath.Join(target, "none.quarantine.html")
	run(true, "list", "--filter", "expired", "--html", no)
	for _, file := range []string{empty, show, page, no} {
		b, err := readUpdateFile(file, 1<<20)
		if err != nil || !bytes.Contains(b, []byte("Content-Security-Policy")) || bytes.Contains(b, []byte("ZgotmplZ")) ||
			!bytes.Contains(b, []byte("样本检疫")) || (file == show || file == page) != bytes.Contains(b, []byte(r.Sample.ID)) {
			t.Fatal("invalid generated page")
		}
		for _, v := range []string{event, pin, string(content), filepath.Base(key), filepath.Base(input), target, "<script", "<form", "<iframe", "http://", "https://"} {
			if bytes.Contains(b, []byte(v)) {
				t.Fatal("unwanted report content")
			}
		}
	}
	return []string{empty, show, page, no}
}

func TestQuarantinePrivateReports(t *testing.T) {
	exerciseQuarantineReports(t)
}

func TestQuarantineReportBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for offline report browser checks")
	}
	script, err := filepath.Abs(filepath.Join("testdata", "quarantine_report.py"))
	if err != nil {
		t.Fatal("test script unavailable")
	}
	runOfflineReportCheck(t, python, script, testPrivateParent(t), exerciseQuarantineReports(t)...)
}
