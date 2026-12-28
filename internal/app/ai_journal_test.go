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
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/aidecoy"
	"github.com/Coff0xc/sahara/internal/decoyjournal"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/google/uuid"
)

func TestAIJournalCommandsEncryptedRecoveryAndRestart(t *testing.T) {
	ctx := t.Context()
	root, err := privatefile.MkdirTemp(t.TempDir(), "private-journal")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := privatefile.MkdirTemp(root, "synthetic")
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRAP_AIDECOY_EVIDENCE_KEY", evidence)
	t.Setenv("TRAP_AIDECOY_TRUSTED_PROXY", "")
	key := filepath.Join(root, "original.key")
	if err = Run(ctx, []string{"site-snapshot", "keygen", "--key", key}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(root, "protected"+aiArchiveSuffix)
	source := filepath.Join(dir, "ai-events.db")
	target := filepath.Join(root, "new journal #%")
	protected := filepath.Join(dir, "must-not-copy.env")
	if err = privatefile.WriteExclusive(protected, []byte("synthetic-only")); err != nil {
		t.Fatal(err)
	}
	e := aidecoy.Event{
		EventID: uuid.NewString(), ScenarioID: "synthetic-only", ScenarioRevision: 2, PlacementID: "private-location", CredentialID: "synthetic-credential", Operation: "inference_requested", Outcome: "accepted",
		RequestModel: "synthetic-model", MessageCount: 1, PeerIP: "192.0.2.5", RawRequestSHA256: strings.Repeat("b", 64), OccurredAt: time.Now().UTC(),
	}
	run := func(success bool, args ...string) aiJournalReport {
		t.Helper()
		var out, stderr bytes.Buffer
		err := Run(ctx, append([]string{"ai-journal"}, args...), &out, &stderr)
		for _, secret := range []string{e.EventID, e.ScenarioID, e.CredentialID, e.PlacementID, e.RequestModel, e.PeerIP, evidence, dir, key, "sensitive-argument"} {
			if strings.Contains(out.String()+stderr.String()+fmt.Sprint(err), secret) {
				t.Fatal("leaked journal or path metadata")
			}
		}
		if success != (err == nil) || !success && out.Len() != 0 {
			t.Fatal("unexpected journal command result", args[0], err)
		}
		var report aiJournalReport
		if success && json.Unmarshal(out.Bytes(), &report) != nil {
			t.Fatal("missing transfer summary")
		}
		return report
	}
	create := []string{"archive", "--state-dir", dir, "--archive", archive, "--key", key}
	run(false, create...)
	if _, err = os.Stat(source); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("source was silently created")
	}
	run(false, "archive", "--sensitive-argument")
	j, err := decoyjournal.Open(source, evidence, 5)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if err = j.Record(ctx, e); err != nil {
		t.Fatal(err)
	}
	run(false, create...)
	if _, err = os.Stat(archive); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("archive created while writer active")
	}
	if err = j.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	run(false, "archive", "--state-dir", dir, "--archive", filepath.Join(dir, "unsafe"+aiArchiveSuffix), "--key", key)
	sameKey := filepath.Join(root, "same.key")
	if err = privatefile.WriteExclusive(sameKey, []byte(strings.TrimSuffix(evidence, "=")+"\n")); err != nil {
		t.Fatal(err)
	}
	run(false, "archive", "--state-dir", dir, "--archive", archive, "--key", sameKey)
	report := run(true, create...)
	if report.Status != "archived" || len(report.SHA256) != 64 || report.Version != 1 || report.Events != 1 || report.Sequence != 1 || report.Capacity != 5 || report.Remaining != 4 || !report.Compared {
		t.Fatal("incorrect backup summary")
	}
	run(false, create...)
	sealed, err := os.ReadFile(archive)
	sum := sha256.Sum256(sealed)
	if err != nil || !bytes.HasPrefix(sealed, []byte("age-encryption.org/v1")) || hex.EncodeToString(sum[:]) != report.SHA256 {
		t.Fatal("archive checksum")
	}
	for _, field := range []string{e.EventID, e.ScenarioID, e.CredentialID, e.PlacementID, e.RequestModel, e.PeerIP, evidence, "SQLite format"} {
		if bytes.Contains(sealed, []byte(field)) {
			t.Fatal("plaintext in backup")
		}
	}
	check := []string{"verify", "--archive", archive, "--key", key, "--sha256", report.SHA256}
	if verified := run(true, check...); verified.Compared || verified.Status != "verified" || verified.SHA256 != report.SHA256 {
		t.Fatal("independent integrity check")
	}
	if verified := run(true, append(check, "--state-dir", dir)...); !verified.Compared || verified.Events != 1 {
		t.Fatal("missing source comparison")
	}
	run(false, append(check, "--sha256", report.SHA256)...)
	run(false, "verify", "--archive", archive, "--key", key)
	run(false, "verify", "--archive", archive, "--key", key, "--sha256", strings.Repeat("0", 64))
	restore := []string{"restore", "--archive", archive, "--key", key, "--sha256", report.SHA256, "--restore-to", target}
	nested := filepath.Join(dir, "nested-restore")
	run(false, "restore", "--archive", archive, "--key", key, "--sha256", report.SHA256, "--restore-to", nested)
	if _, err := os.Stat(nested); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("restored inside an existing state directory")
	}
	run(false, append(restore, "--max-events", "0")...)
	run(false, append(restore, "--max-events", "10000001")...)
	run(false, append(restore, "--max-events", "3")...)
	trailing := filepath.Join(root, "trailing"+aiArchiveSuffix)
	withTrailing := append(bytes.Clone(sealed), 0)
	if err = privatefile.WriteExclusive(trailing, withTrailing); err != nil {
		t.Fatal(err)
	}
	trailingSum := sha256.Sum256(withTrailing)
	run(false, "verify", "--archive", trailing, "--key", key, "--sha256", hex.EncodeToString(trailingSum[:]))
	broken := filepath.Join(root, "broken"+aiArchiveSuffix)
	sealed[len(sealed)-1] ^= 1
	if err = privatefile.WriteExclusive(broken, sealed); err != nil {
		t.Fatal(err)
	}
	wrong := sha256.Sum256(sealed)
	run(false, "restore", "--archive", broken, "--key", key, "--sha256", hex.EncodeToString(wrong[:]), "--restore-to", target)
	if _, err = os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed recovery left a published folder")
	}
	restored := run(true, append(restore, "--max-events", "8")...)
	if restored.Status != "restored" || restored.EffectiveCapacity != 8 || restored.Capacity != 5 || restored.Remaining != 7 || !restored.Compared {
		t.Fatal("capacity metadata")
	}
	run(false, restore...)
	if again := run(true, append(check, "--state-dir", target)...); !again.Compared || again.EffectiveCapacity != 8 {
		t.Fatal("expanded target comparison")
	}
	if privatefile.CheckDirectory(target) != nil {
		t.Fatal("non-private destination")
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if name := entry.Name(); name != "ai-events.db" && name != "ai-events.db-wal" && name != "ai-events.db-shm" {
			t.Fatal("unexpected restored artifact")
		}
	}
	f, err := storage.OpenPrivate(filepath.Join(target, "ai-events.db"))
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if got, err := os.ReadFile(source); err != nil || !bytes.Equal(got, before) {
		t.Fatal("source altered")
	}
	if err = Run(ctx, []string{"ai-verify", "--database", filepath.Join(target, "ai-events.db")}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	testRecoveredAIGateway(t, root, target)
	run(false, append(check, "--state-dir", target)...)
	original, err := decoyjournal.ReadOnly(source, evidence)
	if err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	if n, err := original.Verify(ctx); err != nil || n != 1 {
		t.Fatal("original changed")
	}
}

func testRecoveredAIGateway(t *testing.T, root, target string) {
	t.Helper()
	now := time.Now()
	bundle, err := scenario.Generate(appScenarioSpec(now, false), now)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "gateway.json")
	saveAppScenarioJSON(t, file, bundle.Gateway())
	// Locally generated synthetic test material, used only on the loopback server.
	synthetic := appArtifactKey(t, bundle.Artifacts[0])
	for launch := range 2 {
		listener := wizardPort(t)
		port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
		listener.Close()
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			done <- Run(ctx, []string{"serve", "aidecoy", "--host", "127.0.0.1", "--port", port, "--state-dir", target, "--max-events", "8", "--gateway", file}, io.Discard, io.Discard)
		}()
		func() {
			defer func() {
				cancel()
				select {
				case err := <-done:
					if err != nil {
						t.Error("restart failed", err)
					}
				case <-time.After(7 * time.Second):
					t.Error("shutdown timeout")
				}
			}()
			c := &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			defer c.CloseIdleConnections()
			origin := "http://127.0.0.1:" + port
			limit := time.Now().Add(6 * time.Second)
			var response *http.Response
			var err error
			for time.Now().Before(limit) {
				response, err = c.Get(origin + "/_aidecoy/healthz")
				if err == nil {
					break
				}
				time.Sleep(30 * time.Millisecond)
			}
			if err != nil {
				t.Fatal("missing recovered health")
			}
			defer response.Body.Close()
			var stats decoyjournal.Stats
			if response.StatusCode != 200 || json.NewDecoder(response.Body).Decode(&stats) != nil || stats.Events != 1+launch || stats.Capacity != 8 {
				t.Fatal("recovered gateway state")
			}
			if launch == 0 {
				req, err := http.NewRequestWithContext(ctx, "GET", origin+"/v1/models", nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+synthetic)
				result, err := c.Do(req)
				if err != nil {
					t.Fatal("synthetic model directory")
				}
				result.Body.Close()
				if result.StatusCode != 200 {
					t.Fatal("synthetic response", result.StatusCode)
				}
			}
		}()
	}
}
