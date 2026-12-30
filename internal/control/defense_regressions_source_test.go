package control

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/risk"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/world"
	"github.com/google/uuid"
)

// Record an authorized, synthetic artifact-review fixture as ordinary
// retained observations. The case is subsequently reconstructed and signed
// through Store.ExportCase; there are no hand-written signed case facts.
func retainedRegressionCase(t *testing.T, f *controlFixture) (casework.Case, string) {
	t.Helper()
	ctx := t.Context()
	node, ok, err := f.server.Registry.Authenticate(ctx, f.node)
	if err != nil || !ok {
		t.Fatal("synthetic node registration", err)
	}
	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	day := time.Now().In(location).AddDate(0, 0, -21)
	start := time.Date(day.Year(), day.Month(), day.Day(), 9, 0, 0, 0, location)
	spec, err := scenario.SynthesizeEnterprise(job.EnterpriseInput{
		Version: job.EnterpriseVersion, Site: "parallel-review", Organization: "Synthetic Enterprise",
		Industry: "software", Size: "medium", Region: "test", Language: "en", Template: "artifact-search", Seed: 37,
		StartDate: start.Format(time.DateOnly), TimeZone: location.String(), BusinessDays: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"},
		ScheduleDays: 1, SnapshotMins: 6, MaxEvents: 10, PlacementUntil: start.AddDate(0, 0, 28), Rolling: true,
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../docs/scenarios/enterprise-inventory-r1.json")
	var inventory world.Input
	if err != nil || json.Unmarshal(raw, &inventory) != nil {
		t.Fatal("synthetic inventory fixture", err)
	}
	inventory.Site = "parallel-review"
	spec, _, err = scenario.PrepareInventory(spec, inventory, inventory.Site)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := scenario.Generate(spec, start)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := scenario.BundleDigest(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.server.Store.PublishWorkflow(ctx, spec, digest); err != nil {
		t.Fatal(err)
	}
	definition := spec.Workflow
	firstView, firstRevision := definition.Enterprise.ProjectAt("http", start)
	secondTime := start.Add(4 * time.Minute)
	secondView, secondRevision := definition.Enterprise.ProjectAt("http", secondTime)
	if firstRevision != 1 || secondRevision != 2 || firstView.Status != "approved" || secondView.Status != "withdrawn" {
		t.Fatal("unexpected actual synthetic calendar states", firstRevision, firstView.Status, secondRevision, secondView.Status)
	}
	session := uuid.NewString()
	version := fmt.Sprintf("%s@%d", spec.ID, spec.Revision)
	ids := []uuid.UUID{uuid.New(), uuid.New()}
	observations := []struct {
		at       time.Time
		view     job.BusinessView
		revision int
		target   string
		status   int
		signals  []string
	}{
		{start, firstView, firstRevision, job.Open, 200, []string{job.Offered}},
		{secondTime, secondView, secondRevision, job.Submit, 403, []string{job.Denied}},
	}
	if err := f.server.Store.Write(ctx, func(tx *sql.Tx) error {
		if err := f.server.Store.SaveSession(ctx, tx, store.Session{ID: session, SensorID: node.ID + "-http", SessionKey: strings.Repeat("c", 64),
			PeerRef: strings.Repeat("d", 24), Transport: "http", FirstSeen: model.Epoch(start), LastSeen: model.Epoch(secondTime), Steps: len(observations),
			State: "observed", Classification: "unknown", Signals: []string{job.Offered, job.Denied}, Targets: []string{job.Open, job.Submit}}); err != nil {
			return err
		}
		for i, observation := range observations {
			id := ids[i]
			object := job.Object{ID: definition.Enterprise.ObjectID, Kind: definition.ObjectKind, Name: definition.ObjectName,
				Revision: observation.revision, Scenario: version, Generation: node.Version, Business: &observation.view}
			body, err := json.Marshal(map[string]any{"object": object})
			if err != nil {
				return err
			}
			reply, err := json.Marshal(model.Reply{Status: observation.status, Body: string(body), MediaType: "application/json", Source: "rules", SessionID: session, ScenarioVersion: version})
			if err != nil {
				return err
			}
			sealed, err := evidence.Capture(node.EvidenceKey, "192.0.2.10", "http", "synthetic artifact review", "normal synthetic review", id, node.ID+"-http", nil)
			if err != nil {
				return err
			}
			fingerprint := sha256.Sum256([]byte(id.String()))
			method := "GET"
			if observation.target == job.Submit {
				method = "POST"
			}
			event := store.Event{ID: id.String(), SessionID: session, Seq: i + 1, Created: model.Epoch(observation.at), Target: observation.target,
				Method: method, State: "observed", Signals: observation.signals, Response: reply}
			if err := f.server.Store.InsertEvent(ctx, tx, event, hex.EncodeToString(fingerprint[:]), node.ID, sealed, ""); err != nil {
				return err
			}
			outcome := ""
			if observation.status == 403 {
				outcome = "unchanged"
			}
			if err := f.server.Store.StoreEventRiskTx(ctx, tx, event.ID, risk.Assess(event.ID, observation.status, outcome, observation.signals)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	record, err := f.server.Store.OpenCase(ctx, ids[0].String())
	if err != nil {
		t.Fatal(err)
	}
	return record, ids[1].String()
}
