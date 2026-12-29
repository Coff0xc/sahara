package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/swarm"
	"github.com/google/uuid"
)

func TestSwarmReadReplicaAndRetention(t *testing.T) {
	ctx := t.Context()
	seed := seedCredentials(t)
	key := string(seed.AuditKey)
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	secondary := filepath.Join(t.TempDir(), "replica.db")
	db, err := OpenWriter(ctx, seed.Path, key, secondary)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const node = "edge-01"
	const sensor = node + "-http"
	release := emptyRelease(0)
	release.Cards = []ReleaseCard{{Node: node, Generation: 1, Services: []string{"crm"}}}
	if err = db.CommitRelease(ctx, release); err != nil {
		t.Fatal(err)
	}
	k, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	batch := swarm.ReadBatch{SensorID: sensor, Generation: 1}
	item, _ := swarm.Lookup("crm")
	for i, outcome := range []swarm.ReadOutcome{
		{State: "write_failed", Reason: "short_write"},
		{State: "result_unknown", Reason: "interrupted"},
		{State: "write_succeeded", Reason: "receipt_unknown"},
	} {
		id := uuid.New()
		outcome.EventID, outcome.Method, outcome.Service, outcome.Revision = id.String(), "GET", "crm", 1
		batch.Outcomes = append(batch.Outcomes, outcome)
		summary := "GET " + item.Path + " · crm"
		sealed, err := evidence.Capture(k, "192.0.2.1", "http", summary, swarm.ReadEvidenceInput(summary, 1, 1), id, sensor, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			at := float64(i + 1)
			session := Session{ID: uuid.NewString(), SensorID: sensor, SessionKey: id.String(),
				PeerRef: strings.Repeat("a", 24), Transport: "http", FirstSeen: at, LastSeen: at, Steps: 1, State: "observed", CWD: "/"}
			if err := db.SaveSession(ctx, tx, session); err != nil {
				return err
			}
			return db.InsertEvent(ctx, tx, Event{ID: id.String(), SessionID: session.ID, Seq: 1, Created: at,
				Target: "status", Method: "GET", State: "observed"}, uuid.NewString(), node, sealed, strings.Repeat("b", 32))
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []int{3, 0} {
		if added, err := db.StoreSwarmReads(ctx, "", node, k, batch); err != nil || added != n {
			t.Fatal(added, err)
		}
	}
	page, err := db.SwarmReadHistory(ctx, "", node, 0, 2)
	if err != nil || len(page.Items) != 2 || page.NextBefore != 2 || page.Total != 3 || page.Missing != 0 {
		t.Fatal(page, err)
	}
	if err = db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM events WHERE id=?", batch.Outcomes[0].EventID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.StoreSwarmReads(ctx, "", node, k, batch); !errors.Is(err, ErrSwarmReadMissing) {
		t.Fatal("removed original accepted", err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	check := func(s *Store) {
		t.Helper()
		page, err := s.SwarmReadHistory(ctx, "", node, 0, 50)
		if err != nil || len(page.Items) != 2 || page.Total != 3 || page.Missing != 1 ||
			page.Items[0].ReadOutcome != batch.Outcomes[2] || page.Items[1].ReadOutcome != batch.Outcomes[1] {
			t.Fatal(page, err)
		}
		if ok, err := s.VerifyAudit(ctx); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	reopened, err := OpenWriter(ctx, seed.Path, key, secondary)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	check(reopened)
	if err = reopened.Close(); err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(t.TempDir(), "restored.db")
	if err = MaterializeReplica(ctx, secondary, restored, key); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, restored, key)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	check(s)
	if _, err = s.DB.ExecContext(ctx, "DELETE FROM event_evidence"); err != nil {
		t.Fatal(err)
	}
	if page, err = s.SwarmReadHistory(ctx, "", node, 0, 2); err != nil || len(page.Items) != 0 || page.Missing != page.Total || page.Total != 3 {
		t.Fatal(page, err)
	}
}
