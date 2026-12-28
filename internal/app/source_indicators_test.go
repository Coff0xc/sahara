package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sourcecontext"
)

func TestSourceIndicatorsExecutable(t *testing.T) {
	state := siteSnapshotFolder(t)
	dir := siteSnapshotFolder(t)
	file := filepath.Join(dir, "internal-label.indicators.json")
	const ip, expiredIP, withdrawnIP = "13.14.15.16", "13.14.15.17", "13.14.15.18" // static fixtures only
	now := time.Now().UTC().Truncate(time.Second)
	from, until := now.Add(-time.Hour), now.Add(time.Hour)
	entries := []map[string]any{
		{"address": ip, "category": "automation", "status": "active", "confidence": "low", "valid_from": from, "valid_until": until},
		{"address": expiredIP, "category": "abuse_report", "status": "active", "confidence": "moderate", "valid_from": from, "valid_until": now.Add(-time.Minute)},
		{"address": withdrawnIP, "category": "shared_egress", "status": "withdrawn", "confidence": "high", "valid_from": from, "valid_until": now.Add(-time.Minute)},
	}
	raw, err := json.Marshal(map[string]any{"format": sourcecontext.IndicatorFormat, "published_at": from, "expires_at": until, "entries": entries})
	if err != nil || privatefile.WriteExclusive(file, raw) != nil {
		t.Fatal("cannot write synthetic record")
	}
	pin := sha256.Sum256(raw)
	digest := hex.EncodeToString(pin[:])
	args := []string{"source-indicators", "--state-dir", state, "--file", file, "--sha256", digest}
	if (os.Getenv("SAHARA_TEST_SITE_EXECUTABLE") == "") != (os.Getenv("SAHARA_TEST_SITE_SHA256") == "") {
		t.Fatal("provide candidate and digest together")
	}
	binary := testSiteExecutable(t)
	work := siteSnapshotFolder(t)
	run := func(success bool, arguments []string, forbidden ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), binary, arguments...)
		configureSiteCommand(cmd)
		cmd.Dir = work
		cmd.Env = []string{"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "WINDIR=" + os.Getenv("WINDIR"),
			"HOME=" + work, "USERPROFILE=" + work, "TEMP=" + work, "TMP=" + work, "TMPDIR=" + work,
			"TRAP_CONTROL_URL=invalid", "TRAP_SOURCE_INDICATORS_FILE=invalid", "GOMAXPROCS=2"}
		var out, diag bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &diag
		err := cmd.Run()
		if success != (err == nil) || cmd.ProcessState == nil || success && diag.Len() != 0 ||
			!success && (out.Len() != 0 || cmd.ProcessState.ExitCode() != 1) {
			t.Fatal("unexpected local candidate status", err)
		}
		for _, value := range forbidden {
			if strings.Contains(out.String()+diag.String(), value) {
				t.Fatal("private reference output")
			}
		}
		return out.Bytes()
	}
	secrets := []string{file, state, ip, expiredIP, withdrawnIP, "internal-label", "automation", "abuse_report", "shared_egress"}
	out := run(true, args, secrets...)
	var result sourcecontext.IndicatorSummary
	if json.Unmarshal(out, &result) != nil || result.Active != 1 || result.Expired != 1 || result.Withdrawn != 1 || result.Entries != 3 ||
		result.SHA256 != digest || result.Format != sourcecontext.IndicatorFormat || result.PublishedAt != from.Unix() || result.ExpiresAt != until.Unix() ||
		result.CheckedAt < now.Unix() || result.CheckedAt >= until.Unix() {
		t.Fatal("offline indicator summary")
	}
	for _, dates := range [][2]time.Time{{now.Add(-2 * time.Hour), now.Add(-time.Hour)}, {now.Add(time.Hour), now.Add(2 * time.Hour)}} {
		window := filepath.Join(siteSnapshotFolder(t), "window.indicators.json")
		data, err := json.Marshal(map[string]any{"format": sourcecontext.IndicatorFormat, "published_at": dates[0], "expires_at": dates[1], "entries": []any{}})
		if err != nil || privatefile.WriteExclusive(window, data) != nil {
			t.Fatal("cannot write synthetic publication window")
		}
		pin := sha256.Sum256(data)
		windowDigest := hex.EncodeToString(pin[:])
		run(false, []string{"source-indicators", "--state-dir", state, "--file", window, "--sha256", windowDigest}, state, window, windowDigest)
	}
	for _, bad := range [][]string{
		append(args, "--file", file), args[:len(args)-1], append(args, "--lookup", ip), append(args, "unexpected"),
		{"source-indicators", "--state-dir", state, "--file", file, "--sha256", strings.Repeat("0", 64)},
		{"source-indicators", "--state-dir", state, "--file", file, "--sha256", strings.Repeat("A", 64)},
		{"source-indicators", "--state-dir", state, "--file", file, "--sha256", strings.Repeat("x", 64)},
		{"source-indicators", "--state-dir", dir, "--file", file, "--sha256", digest},
	} {
		var stdout, stderr bytes.Buffer
		err := Run(t.Context(), bad, &stdout, &stderr)
		if err == nil || stdout.Len() != 0 {
			t.Fatal("bad arguments accepted")
		}
		for _, secret := range []string{file, state, ip, digest, "internal-label"} {
			if strings.Contains(stderr.String()+err.Error(), secret) {
				t.Fatal("private reference diagnostic")
			}
		}
	}
	var stdout, stderr bytes.Buffer
	if err := Run(t.Context(), []string{"source-indicators", "--state-dir", state, "--file", filepath.Join(dir, "missing.indicators.json"),
		"--sha256", strings.Repeat("x", 64)}, &stdout, &stderr); !errors.Is(err, sourcecontext.ErrIndicatorPin) || stdout.Len() != 0 || stderr.Len() != 0 {
		t.Fatal("invalid digest did not stop before file validation")
	}
	if files, err := os.ReadDir(state); err != nil || len(files) != 0 {
		t.Fatal("check changed control state")
	}
	if after, err := os.ReadFile(file); err != nil || !bytes.Equal(after, raw) {
		t.Fatal("check changed approved publication")
	}
}

func TestSourceIndicatorsStandaloneOnly(t *testing.T) {
	file := filepath.Join(siteSnapshotFolder(t), "source.indicators.json")
	pin := strings.Repeat("1", 64)
	env := "\nTRAP_SOURCE_INDICATORS_FILE=" + file + "\nTRAP_SOURCE_INDICATORS_SHA256=" + pin + "\n"
	dir := siteSnapshotFolder(t)
	if err := privatefile.WriteExclusive(filepath.Join(dir, ".env"), []byte(env)); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadDirectory(dir)
	if err != nil || cfg.SourceIndicatorsFile != file || cfg.SourceIndicatorsSHA256 != pin {
		t.Fatalf("environment %v", err)
	}
	for _, wrong := range [][2]string{{"", pin}, {file, ""}, {file, strings.Repeat("A", 64)}, {file, strings.Repeat("1", 65)}, {"relative.indicators.json", pin}, {file + ".bak", pin}, {file + ":foo.indicators.json", pin}} {
		bad := cfg
		bad.SourceIndicatorsFile, bad.SourceIndicatorsSHA256 = wrong[0], wrong[1]
		if err := bad.Validate(); err == nil || strings.Contains(err.Error(), file) || strings.Contains(err.Error(), pin) {
			t.Fatal("settings rejected incorrectly")
		}
	}
	cfg.NodeID = "edge"
	if cfg.Validate() == nil || cfg.RequireSecrets("control") == nil {
		t.Fatal("node indicators")
	}
	cfg.NodeID = ""
	for _, role := range []string{"agent", "terminal", "sensor", "publicai"} {
		if err := cfg.RequireSecrets(role); err == nil || !strings.Contains(err.Error(), "indicators") {
			t.Fatal("non-control role")
		}
	}
	root, site := testLocalSite(t)
	managed, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	managed.SourceIndicatorsFile, managed.SourceIndicatorsSHA256 = file, pin
	if srv, err := control.New(t.Context(), managed); err == nil {
		srv.Close()
		t.Fatal("direct managed control accepted file")
	}
	f, err := os.OpenFile(filepath.Join(root, "control", ".env"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(env)
	if closeErr := f.Close(); err != nil || closeErr != nil {
		t.Fatal("fixture")
	}
	if _, err := site.roleConfig(root, "control"); err == nil {
		t.Fatal("accepted managed role")
	}
	key := filepath.Join(siteSnapshotFolder(t), "site.key")
	archive := filepath.Join(siteSnapshotFolder(t), "site.tar.age")
	runSnapshotTest(t, true, "keygen", "--key", key)
	runSnapshotTest(t, false, "create", "--site", root, "--key", key, "--output", archive)
	if _, err := os.Lstat(archive); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("snapshot published with external indicator configuration")
	}
}
