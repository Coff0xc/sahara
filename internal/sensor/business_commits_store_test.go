package sensor

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestBusinessCommitOutboxRestart(t *testing.T) {
	cfg := simulationConfig(t)
	cfg.NodeID, cfg.SensorID = "edge", "edge-http"
	path := filepath.Join(cfg.SimFlowDir, "outbox.db")
	now := time.Unix(1800000500, 0)
	open := func(site string, generation int) *Runtime {
		t.Helper()
		box, err := delivery.OpenOutbox(t.Context(), path, 100)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = box.Close() })
		v := &Runtime{Config: cfg, Outbox: box, now: func() time.Time { return now }}
		v.Config.EnterpriseSite = site
		v.swarm.apply(&swarm.Program{Generation: generation, Revision: 1, Services: []string{"hospitality-linen-inventory"}}, now)
		return v
	}
	const site = "tenant-a/region-a/lab-a/region-a"
	a := open(site, 3)
	// Emulate the previous release with no feedback table.
	if _, err := a.Outbox.DB.Exec("DROP TABLE IF EXISTS business_commit_outbox"); err != nil {
		t.Fatal(err)
	}
	first, second := testBusinessFlow(), testBusinessFlow()
	second.Entry = "mcp"
	a.confirmBusiness(first, 3)
	a.confirmBusiness(first, 3)
	a.confirmBusiness(second, 3)
	replayed := testBusinessFlow()
	replayed.Replayed = true
	a.confirmBusiness(replayed, 3)
	if err := a.Outbox.Close(); err != nil {
		t.Fatal(err)
	}
	if open("tenant-b/region-a/lab-a/region-a", 3).businessCommitBatch() != nil {
		t.Fatal("another site inherited receipts")
	}
	b := open(site, 3)
	pending := b.businessCommitBatch()
	if pending == nil || !pending.Valid() || !slices.Equal(pending.Events, []string{first.AdmittedEvent, second.AdmittedEvent}) {
		t.Fatal("missing, duplicated or reordered recovered commits")
	}
	// Losing the acknowledgement and restarting must not consume the batch.
	if err := b.Outbox.Close(); err != nil {
		t.Fatal(err)
	}
	c := open(site, 3)
	if again := c.businessCommitBatch(); again == nil || !slices.Equal(again.Events, pending.Events) {
		t.Fatal("read consumed pending receipt")
	}
	later := testBusinessFlow()
	c.confirmBusiness(later, 3)
	c.acknowledgeBusinessCommits(pending)
	c.acknowledgeBusinessCommits(pending)
	if err := c.Outbox.Close(); err != nil {
		t.Fatal(err)
	}
	d := open(site, 3)
	if got := d.businessCommitBatch(); got == nil || !slices.Equal(got.Events, []string{later.AdmittedEvent}) {
		t.Fatal("ack lost a concurrent event or left stale rows")
	}
	now = now.Add(59 * time.Minute)
	d.confirmBusiness(later, 3)
	now = now.Add(time.Minute)
	if d.businessCommitBatch() != nil {
		t.Fatal("duplicate extended the one-hour TTL")
	}
	d.confirmBusiness(testBusinessFlow(), 3)
	if open(site, 4).businessCommitBatch() != nil || d.businessCommitBatch() != nil {
		t.Fatal("generation change retained old feedback")
	}
	var count int
	if err := d.Outbox.DB.QueryRow("SELECT count(*) FROM business_commit_outbox").Scan(&count); err != nil || count != 0 {
		t.Fatal("expired rows retained")
	}
}

func TestBusinessCommitOutboxFailure(t *testing.T) {
	v := newSensorFixture(t, false, 120).runtime
	v.swarm.apply(&swarm.Program{Generation: 1, Revision: 1, Services: []string{"hospitality-linen-inventory"}}, v.now())
	first, second := testBusinessFlow(), testBusinessFlow()
	v.confirmBusiness(first, 1)
	// Fail only the confirmation insert, leaving the ordinary outbox usable.
	if _, err := v.Outbox.DB.Exec(`CREATE TRIGGER reject_commit BEFORE INSERT ON business_commit_outbox
 BEGIN SELECT RAISE(ABORT,'read-only fixture'); END`); err != nil {
		t.Fatal(err)
	}
	v.confirmBusiness(second, 1)
	b := v.businessCommitBatch()
	if b == nil || !slices.Equal(b.Events, []string{first.AdmittedEvent, second.AdmittedEvent}) {
		t.Fatal("fallback failed to merge memory and durable events")
	}
	v.acknowledgeBusinessCommits(b)
	if v.businessCommitBatch() != nil {
		t.Fatal("ack failed to clear both queues")
	}
}
