package store

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/world"
)

func confirmLabNode(t *testing.T, s *Store, b enterprise.Binding, nodes ...string) enterprise.Inventory {
	t.Helper()
	ctx := t.Context()
	c := enterprise.DirectoryChange{Operation: "confirm", Approval: "lab"}
	for _, node := range nodes {
		c.Assignments = append(c.Assignments, enterprise.Assignment{Node: node, Generation: 1, Zone: "dmz"})
	}
	p, err := s.Inventory(ctx, b, &c, false)
	if err != nil {
		t.Fatal(err)
	}
	c.Digest = p.Digest
	v, err := s.Inventory(ctx, b, &c, true)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestInventoryGraphEvidence(t *testing.T) {
	db, session := searchFixture(t)
	searchExec(t, db, "UPDATE nodes SET label=\x27site-node\x27")
	ctx := t.Context()
	b, _ := enterprise.ParseBinding("one/east/workshop/east")
	zones, _ := enterprise.Zones("")
	confirmLabNode(t, db, b, "node-01")
	first, second := searchInsert(t, db, session, 1, 100), searchInsert(t, db, session, 2, 120)
	for _, id := range []string{first, second} {
		searchExec(t, db, "INSERT INTO event_evidence VALUES(?,'node-01','retained','hidden')", id)
	}
	searchExec(t, db, "INSERT INTO workflow_handoffs VALUES('synthetic','node-01','ssh','test',?,'',130,1)", first)
	check := func(count int, permission bool) {
		t.Helper()
		v, err := db.InventoryGraphs(ctx, b, zones, permission)
		if err != nil || v.Graphs == nil || len(v.Graphs.Observations) != count || v.Graphs.ObservationsAvailable != permission {
			t.Fatal(v.Graphs, err)
		}
		raw, _ := json.Marshal(v)
		if strings.Contains(string(raw), first) || strings.Contains(string(raw), "hidden") || strings.Contains(string(raw), "synthetic") {
			t.Fatal("leak")
		}
	}
	check(0, true)
	searchExec(t, db, "UPDATE workflow_handoffs SET redeemed_event=?", second)
	check(1, true)
	check(0, false)
	searchExec(t, db, "DELETE FROM event_evidence WHERE event_id=?", second)
	check(0, true)
}

func TestInventoryGraphAppliedDependencies(t *testing.T) {
	s, spec, _ := impactFixture(t)
	b, _ := enterprise.ParseBinding("one/east/workshop/east")
	zones, _ := enterprise.Zones("")
	searchExec(t, s, "INSERT INTO nodes(id,label,token_hash,persona_seed,version,created,revoked,evidence_key) VALUES('edge-02','other','unused2','sample',1,1,0,'')")
	confirmLabNode(t, s, b, "edge-01", "edge-02")
	raw, err := os.ReadFile("../../docs/scenarios/enterprise-device-inventory.json")
	if err != nil {
		t.Fatal(err)
	}
	var in world.Input
	if err = json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	next, _, err := scenario.PrepareInventory(spec, in, b.Site)
	if err != nil {
		t.Fatal(err)
	}
	bundle := strings.Repeat("c", 64)
	if _, err = s.PublishWorkflow(t.Context(), next, bundle); err != nil {
		t.Fatal(err)
	}
	for _, node := range []string{"edge-01", "edge-02"} {
		searchExec(t, s, "INSERT INTO scenario_assignments(scenario_id,node_id,desired_revision,desired_sha256,version,updated) VALUES(?,?,?,?,1,100)", spec.ID, node, next.Revision, bundle)
	}
	check := func(count int) {
		t.Helper()
		v, err := s.InventoryGraphs(t.Context(), b, zones, true)
		if err != nil || v.Graphs == nil || len(v.Graphs.Dependencies) != count || len(v.Graphs.Observations) != 0 {
			t.Fatal(v.Graphs, err)
		}
	}
	check(0)
	searchExec(t, s, "UPDATE scenario_assignments SET applied_revision=desired_revision, applied_sha256=desired_sha256, applied_at=101")
	if len(in.Dependencies) == 0 {
		t.Fatal("empty fixture")
	}
	check(2 * len(in.Dependencies))
	searchExec(t, s, "INSERT INTO scenario_deployments VALUES(?,'edge-01','cleanup',?,102)", spec.ID, next.Revision)
	check(len(in.Dependencies))
	searchExec(t, s, "INSERT INTO scenario_deployments VALUES(?,'edge-02','cleanup',?,103)", spec.ID, next.Revision)
	check(0)
}

func TestInventoryReplicaContinuation(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	key := strings.Repeat("a", 48)
	replica := filepath.Join(dir, "replica.db")
	s, err := OpenWriter(ctx, filepath.Join(dir, "state", "control.db"), key, replica)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO nodes(id,label,token_hash,persona_seed,version,created,revoked,evidence_key) VALUES('edge-01','demo','unused','lab',1,1,0,'')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	b, _ := enterprise.ParseBinding("one/east/workshop/east")
	confirmLabNode(t, s, b, "edge-01")
	c := enterprise.DirectoryChange{Expected: 1, Operation: "noop", Approval: "lab", Assignments: []enterprise.Assignment{{Node: "edge-01", Generation: 1, Zone: "dmz"}}}
	p, err := s.Inventory(ctx, b, &c, false)
	if err != nil {
		t.Fatal(err)
	}
	c.Digest = p.Digest
	if v, err := s.Inventory(ctx, b, &c, true); err != nil || v.Changed {
		t.Fatal(v, err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(dir, "restored.db")
	if err = MaterializeReplica(ctx, replica, restored, key); err != nil {
		t.Fatal(err)
	}
	r, err := Open(ctx, restored, key)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if v, err := r.Inventory(ctx, b, &c, true); err != nil || v.Changed || v.Revision != 1 {
		t.Fatal(v, err)
	}
	c.Assignments[0].Zone = "office"
	for _, name := range []string{"noop", "after"} {
		c.Operation = name
		c.Digest = ""
		p, err = r.Inventory(ctx, b, &c, false)
		if err != nil {
			t.Fatal(err)
		}
		c.Digest = p.Digest
		v, err := r.Inventory(ctx, b, &c, true)
		if name == "noop" && err != enterprise.ErrRevision || name == "after" && (err != nil || v.Revision != 2) {
			t.Fatal(name, v, err)
		}
	}
	if ok, err := r.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal(ok, err)
	}
}
