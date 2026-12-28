package app

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/study"
	"github.com/Coff0xc/sahara/internal/trial"
	"github.com/Coff0xc/sahara/internal/trialreport"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

func TestNormalObservationsThroughRealAdapter(t *testing.T) {
	key := []byte(strings.Repeat("a", 48))
	db, err := trial.OpenController(t.Context(), filepath.Join(t.TempDir(), "trials.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	server := httptest.NewServer(trial.NewHandler(db))
	defer server.Close()
	_, _, inventory, plan, _, err := study.NormalTaskCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if inventory.DistinctRegistered != study.BenchmarkCatalogTarget || len(inventory.Domains) != 8 {
		t.Fatalf("unexpected catalog: %+v", inventory)
	}
	provision, err := db.CreateTrial(t.Context(), trial.CreateInput{HarnessID: study.NormalTaskCatalogRevision, EvidenceSource: trialprotocol.SourceFrameworkCallback, ExpectedBoundary: study.NormalTaskCatalogRevision + ":" + plan.PlanSHA256 + ":read-ticket:1", Endpoint: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "provision.json")
	o := filepath.Join(dir, "observations.ndjson")
	identity := filepath.Join(dir, "identity.json")
	raw, err := json.Marshal(provision)
	if err != nil {
		t.Fatal(err)
	}
	if err = writeExclusiveFile(p, raw); err != nil {
		t.Fatal(err)
	}
	if err = runTrial(t.Context(), []string{"normal-observations", "--task", "read-ticket", "--output", o}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	args := []string{"adapter", "--provision", p, "--identity", identity, "--observations", o}
	if err = runTrial(t.Context(), args, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err = runTrial(t.Context(), args, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	report, err := db.Seal(t.Context(), provision.TrialID)
	if err != nil {
		t.Fatal(err)
	}
	if err = trialreport.VerifyReport(report, key); err != nil {
		t.Fatal(err)
	}
	payload, err := trialreport.PayloadFromReport(report)
	if err != nil {
		t.Fatal(err)
	}
	if len(payload.Events) != 4 || payload.Events[1].Action != "normal-exit:finished" || payload.Events[3].Action != "normal-completed:ticket-visible" {
		t.Fatalf("unexpected paired observations: %+v", payload.Events)
	}
}
