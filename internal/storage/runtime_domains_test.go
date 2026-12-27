package storage_test

import (
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/agentstate"
	"github.com/Coff0xc/sahara/internal/decoyjournal"
	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/trial"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

func TestStorageRuntimeDomains(t *testing.T) {
	ctx := t.Context()
	opts := storage.SampleOptions(t)
	cfg := opts.Settings["state"]
	key := base64.URLEncoding.EncodeToString(make([]byte, 32))
	now := time.Now().UTC()
	state, err := agentstate.Open(ctx, filepath.Join(opts.Root, "agent-state.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = state.DB.Exec("INSERT INTO agent_executions VALUES('hidden-value',x'01',0); INSERT INTO agent_objects VALUES('orphan','hidden-value',x'01','text/plain',4,1,1,1,9999999999)"); err != nil {
		t.Fatal(err)
	}
	if err := state.Close(); err != nil {
		t.Fatal(err)
	}
	q, err := delivery.OpenAgentOutbox(ctx, filepath.Join(opts.Root, "agent-outbox.db"), cfg.SpoolLimit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = q.DB.Exec("INSERT INTO agent_deadletter VALUES('id','hidden-value','reason',?1-200,?1-100)", model.Epoch(now)); err != nil {
		t.Fatal(err)
	}
	if err := q.Close(); err != nil {
		t.Fatal(err)
	}
	journal, err := decoyjournal.Open(filepath.Join(opts.Root, "ai-events.db"), key, 555)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	trials, err := trial.OpenController(ctx, filepath.Join(opts.Root, "trials.db"), []byte(cfg.AuditKey))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = trials.CreateTrial(ctx, trial.CreateInput{HarnessID: "hidden-value", EvidenceSource: trialprotocol.SourceShellProxy, ExpectedBoundary: "hidden-value", Endpoint: "http://127.0.0.1:9085", TTL: time.Minute}); err != nil {
		t.Fatal(err)
	}
	if err := trials.Close(); err != nil {
		t.Fatal(err)
	}
	reg := operator.Registry{StateDir: opts.Root, AuditKey: cfg.AuditKey}
	if _, err := reg.Apply(ctx, operator.Mutation{ID: "hidden-value", Action: "create", Role: operator.Analyst, Output: filepath.Join(storage.PrivateDir(t), "logon.token"), Lifetime: time.Hour, Password: []byte("synthetic-password-for-tests")}, now); err != nil {
		t.Fatal(err)
	}
	report, err := storage.InspectAt(ctx, opts, now.Add(2*time.Minute))
	raw, _ := json.Marshal(report)
	if err != nil || !report.Complete || len(report.Domains) != 5 || strings.Contains(string(raw), "hidden-value") {
		t.Fatalf("domain report error %v: %s", err, string(raw))
	}
	domains := map[string]*storage.Statistics{}
	for _, d := range report.Domains {
		domains[d.Kind] = d.Statistics
	}
	if *domains["agent_state"].Buckets["executions"].Expired != 1 || *domains["agent_state"].Buckets["objects"].Expired != 1 || domains["agent_state"].Buckets["object_bytes"].Count != 4 || *domains["agent_outbox"].Buckets["dead_letter"].OldestAge < 215 || *domains["ai_journal"].Buckets["events"].Capacity != 555 || *domains["trials"].Buckets["open_trials"].Expired != 1 || domains["operators"].Counters["changes"] != 1 || domains["operators"].Buckets["accounts"].Count != 1 {
		t.Fatal(string(raw))
	}
}
