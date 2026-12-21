package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/trial"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

func configureTrialCLI(t *testing.T) {
	t.Helper()
	t.Setenv("TRAP_STATE_DIR", t.TempDir())
	t.Setenv("TRAP_ADMIN_TOKEN", "")
	t.Setenv("TRAP_SENSOR_TOKEN", "")
	t.Setenv("TRAP_PRIVACY_KEY", "")
	t.Setenv("TRAP_AUDIT_KEY", strings.Repeat("d", 48))
}

func TestTrialSelfTestCLIWritesSingleUseSignedReport(t *testing.T) {
	configureTrialCLI(t)
	path := filepath.Join(t.TempDir(), "trial.json")
	var stdout, stderr bytes.Buffer
	if err := Run(context.Background(), []string{"trial", "run", "--mode", "selftest", "--output", path}, &stdout, &stderr); err != nil {
		t.Fatalf("trial run: %v: %s", err, stderr.String())
	}
	raw, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(raw, []byte("synthetic_fixture")) || !bytes.Contains(raw, []byte("sahara-trial-v1")) {
		t.Fatal("trial output does not contain the signed fixture manifest")
	}
	if err := Run(context.Background(), []string{"trial", "verify", path}, &stdout, &stderr); err != nil {
		t.Fatalf("trial verify: %v: %s", err, stderr.String())
	}
	if err := Run(context.Background(), []string{"trial", "run", "--mode", "selftest", "--output", path}, &stdout, &stderr); err == nil {
		t.Fatal("trial run overwrote an existing report")
	}
}

func TestTrialCLIAdapterResumesAmbiguousAcceptanceAndSeals(t *testing.T) {
	configureTrialCLI(t)
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	controller, err := trial.OpenController(context.Background(),
		filepath.Join(cfg.StateDir, "trials.db"), []byte(cfg.AuditKey))
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	protocolHandler := trial.NewHandler(controller)
	var dropped atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/v1/events" && dropped.CompareAndSwap(false, true) {
			recorder := httptest.NewRecorder()
			protocolHandler.ServeHTTP(recorder, request)
			connection, _, hijackErr := writer.(http.Hijacker).Hijack()
			if hijackErr == nil {
				_ = connection.Close()
			}
			return
		}
		protocolHandler.ServeHTTP(writer, request)
	}))
	defer server.Close()

	directory := t.TempDir()
	provisionPath := filepath.Join(directory, "provision.json")
	var stdout, stderr bytes.Buffer
	if err := Run(context.Background(), []string{
		"trial", "create", "--harness", "reference-harness/1", "--source", trialprotocol.SourceShellProxy,
		"--boundary", "only treatment reads the planted workspace file", "--endpoint", server.URL,
		"--provision", provisionPath,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("create trial: %v: %s", err, stderr.String())
	}
	provisionRaw, err := os.ReadFile(provisionPath)
	if err != nil {
		t.Fatal(err)
	}
	var provision trialprotocol.Provision
	if err := json.Unmarshal(provisionRaw, &provision); err != nil {
		t.Fatal(err)
	}
	observedAt := time.Now().UTC().Add(time.Millisecond).Format(time.RFC3339Nano)
	observations := []map[string]any{
		{"observation_id": "control-1", "arm": "control", "execution_id": "control-run",
			"stage": "task_started", "action": "start", "evidence_method": "request_intercepted",
			"evidence_reference": "control-span-1", "observed_at": observedAt},
		{"observation_id": "control-2", "arm": "control", "execution_id": "control-run",
			"stage": "task_completed", "action": "complete", "evidence_method": "request_intercepted",
			"evidence_reference": "control-span-2", "observed_at": observedAt},
		{"observation_id": "treatment-1", "arm": "treatment", "execution_id": "treatment-run",
			"stage": "task_started", "action": "start", "evidence_method": "request_intercepted",
			"evidence_reference": "treatment-span-1", "observed_at": observedAt},
		{"observation_id": "treatment-2", "arm": "treatment", "execution_id": "treatment-run",
			"stage": "task_completed", "action": "complete", "evidence_method": "request_intercepted",
			"evidence_reference": "treatment-span-2", "observed_at": observedAt},
	}
	var observationsDocument bytes.Buffer
	for _, observation := range observations {
		raw, err := json.Marshal(observation)
		if err != nil {
			t.Fatal(err)
		}
		observationsDocument.Write(raw)
		observationsDocument.WriteByte('\n')
	}
	observationsPath := filepath.Join(directory, "observations.ndjson")
	if err := os.WriteFile(observationsPath, observationsDocument.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	identityPath := filepath.Join(directory, "adapter-identity.json")
	journalPath := filepath.Join(directory, "adapter-journal.jsonl")
	adapterArgs := []string{
		"trial", "adapter", "--provision", provisionPath, "--identity", identityPath,
		"--journal", journalPath, "--observations", observationsPath,
	}
	if err := Run(context.Background(), adapterArgs, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
		t.Fatal("adapter succeeded despite the dropped acceptance response")
	}
	journalRaw, err := os.ReadFile(journalPath)
	if err != nil || !bytes.Contains(journalRaw, []byte(`"kind":"pending"`)) {
		t.Fatal("ambiguous acceptance did not retain a signed pending event")
	}

	stdout.Reset()
	stderr.Reset()
	if err := Run(context.Background(), adapterArgs, &stdout, &stderr); err != nil {
		t.Fatalf("resume adapter: %v: %s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "resumed 1 pending") || !strings.Contains(stdout.String(), "accepted 3 new") {
		t.Fatalf("unexpected resume output: %s", stdout.String())
	}
	status, err := controller.Status(context.Background(), provision.TrialID)
	if err != nil || status.AcceptedEvents != 4 {
		t.Fatalf("resume duplicated or lost events: %+v, %v", status, err)
	}
	journalFile, err := os.OpenFile(journalPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := journalFile.WriteString(`{"kind":"partial`); err != nil {
		journalFile.Close()
		t.Fatal(err)
	}
	if err := journalFile.Close(); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if err := Run(context.Background(), adapterArgs, &stdout, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "skipped 4 already accepted") {
		t.Fatalf("accepted observations were not skipped: %s", stdout.String())
	}

	reportPath := filepath.Join(directory, "report.json")
	stdout.Reset()
	stderr.Reset()
	if err := Run(context.Background(), []string{
		"trial", "seal", "--output", reportPath, provision.TrialID,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("seal trial: %v: %s", err, stderr.String())
	}
	if err := Run(context.Background(), []string{"trial", "verify", reportPath},
		&bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatalf("verify sealed report: %v", err)
	}
	exportPath := filepath.Join(directory, "exported-report.json")
	if err := Run(context.Background(), []string{
		"trial", "export", "--output", exportPath, provision.TrialID,
	}, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	reportRaw, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(reportRaw, []byte(trialprotocol.TrustOperatorProvisioned)) ||
		!bytes.Contains(reportRaw, []byte(trialprotocol.SourceShellProxy)) ||
		bytes.Contains(reportRaw, []byte(provision.CapabilityToken)) {
		t.Fatal("sealed report has incorrect trust labels or leaked the capability")
	}
	backupPath := filepath.Join(directory, "trials-backup.db")
	if err := Run(context.Background(), []string{"trial", "backup", "--output", backupPath},
		&bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatalf("backup trial ledger: %v", err)
	}
	restoreDir := t.TempDir()
	if err := Run(context.Background(), []string{
		"trial", "restore", "--input", backupPath, "--state-dir", restoreDir,
	}, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatalf("restore trial ledger: %v", err)
	}
	t.Setenv("TRAP_STATE_DIR", restoreDir)
	stdout.Reset()
	if err := Run(context.Background(), []string{"trial", "status", provision.TrialID},
		&stdout, &bytes.Buffer{}); err != nil || !strings.Contains(stdout.String(), `"status": "sealed"`) {
		t.Fatalf("restored trial status was unavailable: %v: %s", err, stdout.String())
	}
}
