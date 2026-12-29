package store

import (
	"database/sql"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/swarm"
	"github.com/google/uuid"
)

func readRetentionFixture(t *testing.T) (*Store, string, swarm.ReadBatch) {
	t.Helper()
	s, session := searchFixture(t)
	ctx := t.Context()
	const node = "node-01"
	c := emptyRelease(0)
	c.Cards = []ReleaseCard{{Node: node, Generation: 1, Services: []string{"crm"}}}
	if err := s.CommitRelease(ctx, c); err != nil {
		t.Fatal(err)
	}
	k, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	b := swarm.ReadBatch{SensorID: node + "-http", Generation: 1, Outcomes: []swarm.ReadOutcome{{
		EventID: id.String(), Method: "GET", Revision: 1, Service: "crm", State: "result_unknown", Reason: "interrupted",
	}}}
	const summary = "GET /crm/api/accounts · crm"
	sealed, err := evidence.Capture(k, "192.0.2.1", "http", summary, swarm.ReadEvidenceInput(summary, 1, 1), id, b.SensorID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		return s.InsertEvent(ctx, tx, Event{ID: id.String(), SessionID: session, Seq: 1, Created: 2,
			Target: "status", Method: "GET", State: "observed"}, uuid.NewString(), node, sealed, strings.Repeat("b", 32))
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.StoreSwarmReads(ctx, "", node, k, b); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	return s, k, b
}

func TestSwarmReadPruneAudit(t *testing.T) {
	s, _, _ := readRetentionFixture(t)
	ctx := t.Context()
	if _, err := s.Prune(ctx, 7); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.DB.QueryRowContext(ctx, "SELECT json_extract(detail,'$.swarm_read_results') FROM audit WHERE action='retention_pruned' ORDER BY id DESC LIMIT 1").Scan(&count); err != nil || count != 1 {
		t.Fatal("missing automatic prune count", count, err)
	}
	if ok, err := s.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal("invalid audit after cleanup", err)
	}
}

func TestSwarmReadRetentionPlan(t *testing.T) {
	ctx := t.Context()
	at := time.Now().UTC()
	legacy, _ := searchFixture(t)
	if p, err := legacy.SwarmReadHistory(ctx, "", "node-01", 0, 2); err != nil || p.Total != 0 {
		t.Fatal(p, err)
	}
	plan, err := RetentionPlan(ctx, legacy.DB, at, 7)
	if _, exists := plan["swarm_read_results"]; err != nil || exists {
		t.Fatal("legacy retention changed", plan, err)
	}
	s, _, b := readRetentionFixture(t)
	searchExec(t, s, `INSERT INTO evidence_access_requests
 (id,requester,session_ref,resource,object_id,reason,state,requested,expires,version)
 SELECT 'req','operator','p','session',session_id,'triage','pending',1,?,1 FROM events WHERE id=?`,
		at.Add(time.Hour).Unix(), b.Outcomes[0].EventID)
	plan, err = RetentionPlan(ctx, s.DB, at, 7)
	if n, exists := plan["swarm_read_results"]; err != nil || !exists || n != 0 {
		t.Fatal("held row not counted correctly", plan, err)
	}
	if n, err := s.Prune(ctx, 7); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	at = at.Add(2 * time.Hour)
	plan, err = RetentionPlan(ctx, s.DB, at, 7)
	if err != nil || plan["swarm_read_results"] != 1 || plan["event_evidence"] != 1 || plan["events"] != 1 {
		t.Fatal("expected matching evidence and outcome", plan, err)
	}
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		got, err := s.PruneArchived(ctx, tx, at, 7, plan, strings.Repeat("a", 64))
		if err == nil && !maps.Equal(got, plan) {
			t.Fatal(got, plan)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	p, err := s.SwarmReadHistory(ctx, "", "node-01", 0, 2)
	if err != nil || p.Total != 1 || p.Missing != 1 || len(p.Items) != 0 {
		t.Fatal(p, err)
	}
}

func TestSwarmReadHistoryLayoutLoss(t *testing.T) {
	for name, drop := range map[string]string{
		"results": "DROP TABLE swarm_read_results",
		"totals":  "DROP TABLE swarm_read_totals",
		"both":    "DROP TABLE swarm_read_results; DROP TABLE swarm_read_totals",
		"counter": "DROP TRIGGER swarm_read_removed",
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s, k, b := readRetentionFixture(t)
			searchExec(t, s, drop)
			if _, err := s.SwarmReadHistory(ctx, "", "node-01", 0, 2); err == nil {
				t.Error("read silently reset damaged history")
			}
			if _, err := s.StoreSwarmReads(ctx, "", "node-01", k, b); err == nil {
				t.Error("replay silently rebuilt missing journal")
			}
			if _, err := RetentionPlan(ctx, s.DB, time.Now(), 7); err == nil {
				t.Error("planned prune with missing journal")
			}
			if _, err := s.Prune(ctx, 7); err == nil {
				t.Error("pruned with missing journal")
			}
			var n int
			if err := s.DB.QueryRow("SELECT count(*) FROM events").Scan(&n); err != nil || n != 1 {
				t.Fatal("removed original", n, err)
			}
		})
	}
}

func TestSwarmReadRejectMalformedHistory(t *testing.T) {
	s, k, b := readRetentionFixture(t)
	b.Outcomes[0].State = "write_succeeded"
	if n, err := s.StoreSwarmReads(t.Context(), "", "node-01", k, b); n != 0 || !errors.Is(err, ErrSwarmReadInvalid) {
		t.Fatal("inconsistent outcome", n, err)
	}
	searchExec(t, s, "UPDATE swarm_read_results SET state='write_succeeded'")
	if _, err := s.SwarmReadHistory(t.Context(), "", "node-01", 0, 2); err == nil {
		t.Fatal("malformed stored outcome presented as success")
	}
}
