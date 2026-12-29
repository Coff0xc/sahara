package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/engine"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/persona"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

// E18 component exercise. This runs six independent SQLite installations on
// one host. It makes no claim about WAN behavior or elapsed outage duration.
func TestEventMultisiteRecovery(t *testing.T) {
	ctx := t.Context()
	type site struct {
		home                     enterprise.Binding
		db                       *store.Store
		key, secondary, restored string
		inventory                enterprise.Directory
		events                   []enterprise.EventEnvelope
		stream                   string
	}
	var sites []*site
	ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	lineages := make(map[string]bool)
	keys := make(map[string]bool)
	ledger := enterprise.NewEventLedger(24)
	var original, replayed, conflicts, denied, recovered int
	deliver := func(s *site, restart bool) {
		t.Helper()
		for i, node := range s.inventory.Nodes {
			o := model.Observation{EventID: ids[i], SensorID: node.Node + "-http", SessionKey: strings.Repeat("a", 64),
				PeerRef: strings.Repeat("b", 24), Target: "status", Transport: "http", Method: "GET", Respond: true}
			eng := engine.Engine{Store: s.db, MaxEvents: 100, NodeID: node.Node, Persona: persona.FromSeed(strings.Repeat("x", 64), 2222, 8080)}
			first, _, retry, err := eng.InteractDelivery(ctx, o, "", false)
			if err != nil || retry != restart {
				t.Fatal("delivery", retry, err)
			}
			if restart {
				replayed++
			} else {
				original++
			}
			reply, _, retry, err := eng.InteractDelivery(ctx, o, "", false)
			if err != nil || !retry || reply != first {
				t.Fatal("retry", retry, err)
			}
			replayed++
			different := o
			different.Target = "root"
			if _, _, _, err = eng.InteractDelivery(ctx, different, "", false); !errors.Is(err, engine.ErrDuplicateContent) {
				t.Fatal("conflict", err)
			}
			conflicts++
			event, err := s.db.EnterpriseEvent(ctx, s.home, o.EventID.String())
			if err != nil || event.Binding != s.home || event.ID != o.EventID.String() || event.Action != "status" || event.Origin != "unknown" || !event.EventScope.Valid() {
				t.Fatal("projection", err)
			}
			raw, err := json.Marshal(o)
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := ledger.Replay(event.EventScope, raw)
			if err != nil || receipt.Event.Fingerprint != event.Fingerprint {
				t.Fatal("fingerprint mismatch", err)
			}
			if restart {
				if receipt.Status != "replayed" || event != s.events[i] {
					t.Fatal("restore changed original")
				}
			} else {
				if receipt.Status != "accepted" {
					t.Fatal("incorrect cross-site dedup")
				}
				s.events = append(s.events, event)
				if i == 0 {
					if lineages[event.Lineage] {
						t.Fatal("lineage reused")
					}
					lineages[event.Lineage] = true
				} else if event.Lineage != s.events[0].Lineage {
					t.Fatal("multiple lineages for one site")
				}
			}
			if receipt, err = ledger.Replay(event.EventScope, raw); err != nil || receipt.Status != "replayed" {
				t.Fatal("reconcile retry", err)
			}
			raw, err = json.Marshal(different)
			if err != nil {
				t.Fatal(err)
			}
			if receipt, err = ledger.Replay(event.EventScope, raw); err != nil || receipt.Status != "quarantined" {
				t.Fatal("conflict not isolated", err)
			}
		}
	}
	for _, region := range []string{"apac", "eu", "na"} {
		for slot := range 2 {
			dir := t.TempDir()
			s := &site{home: enterprise.Binding{Tenant: "synthetic", Region: region, Site: fmt.Sprintf("%s-%d", region, slot), Residency: region},
				key: strings.Repeat("m", 48), secondary: filepath.Join(dir, "pair.db"), restored: filepath.Join(dir, "restored.db")}
			db, err := store.OpenWriter(ctx, filepath.Join(dir, "state", "control.db"), s.key, s.secondary)
			if err != nil {
				t.Fatal(err)
			}
			s.db = db
			t.Cleanup(func() { s.db.Close() })
			sites = append(sites, s)
			wrap, err := fernet.GenerateKey()
			if err != nil {
				t.Fatal(err)
			}
			reg := nodes.Registry{Store: db, Limit: 4, Wrapping: wrap}
			d := enterprise.DirectoryChange{Approval: "synthetic", Operation: "bind"}
			for i := range 4 {
				id := fmt.Sprintf("edge-%02d", i+1)
				if _, err = reg.Create(ctx, nodes.CreateInput{ID: id, Label: id, ControlURL: "https://hub.example"}); err != nil {
					t.Fatal(err)
				}
				d.Assignments = append(d.Assignments, enterprise.Assignment{Node: id, Generation: 1, Zone: "office"})
			}
			view, err := db.Inventory(ctx, s.home, &d, false)
			if err != nil {
				t.Fatal(err)
			}
			d.Digest = view.Digest
			if view, err = db.Inventory(ctx, s.home, &d, true); err != nil || len(view.Nodes) != 4 {
				t.Fatal("directory", err)
			}
			s.inventory = view.Directory
			for _, node := range view.Nodes {
				if _, err = view.Resolve(s.home, node.Node, 1); err != nil || keys[node.Key] {
					t.Fatal("node ownership", err)
				}
				keys[node.Key] = true
			}
			deliver(s, false)
			if err = db.DB.QueryRow("SELECT uuid FROM siem_stream WHERE id=1").Scan(&s.stream); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, s := range sites {
		for _, other := range sites {
			if s == other {
				continue
			}
			if ev, err := s.db.EnterpriseEvent(ctx, other.home, ids[0].String()); !errors.Is(err, enterprise.ErrScope) || ev.ID != "" {
				t.Fatal("cross-site read", err)
			}
			denied++
		}
	}
	selected := sites[0]
	move := enterprise.DirectoryChange{Expected: 1, Operation: "move", Approval: "synthetic", Assignments: []enterprise.Assignment{{Node: "edge-01", Generation: 1, Zone: "dmz"}}}
	view, err := selected.db.Inventory(ctx, selected.home, &move, false)
	if err != nil {
		t.Fatal(err)
	}
	move.Digest = view.Digest
	if view, err = selected.db.Inventory(ctx, selected.home, &move, true); err != nil || view.Revision != 2 || view.Nodes[0].Zone != "dmz" {
		t.Fatal("selected site", err)
	}
	selected.inventory = view.Directory
	for _, s := range sites {
		if s.home.Region == "eu" {
			if err = s.db.Close(); err != nil {
				t.Fatal(err)
			}
			if err = store.MaterializeReplica(ctx, s.secondary, s.restored, s.key); err != nil {
				t.Fatal(err)
			}
			db, err := store.Open(ctx, s.restored, s.key)
			if err != nil {
				t.Fatal(err)
			}
			s.db = db
			// MaterializeReplica creates a private staging image, preserving
			// the old cursor. Validate it before the normal restore reset.
			if ok, err := db.VerifyAudit(ctx); err != nil || !ok {
				t.Fatal("staged audit", err)
			}
			if err = db.ResetRestoredIdentity(ctx); err != nil {
				t.Fatal(err)
			}
			var fresh string
			if err = s.db.DB.QueryRow("SELECT uuid FROM siem_stream WHERE id=1").Scan(&fresh); err != nil || fresh == s.stream {
				t.Fatal("stream not rotated", err)
			}
			recovered++
			deliver(s, true)
		}
		current, err := s.db.Inventory(ctx, s.home, nil, false)
		if err != nil || !reflect.DeepEqual(current.Directory, s.inventory) {
			t.Fatal("unexpected scope change", s.home.Site, err)
		}
		var count int
		if err = s.db.DB.QueryRow("SELECT count(*) FROM events").Scan(&count); err != nil || count != 4 {
			t.Fatal("event count", count, err)
		}
		if ok, err := s.db.VerifyAudit(ctx); err != nil || !ok {
			t.Fatal("audit failure", err)
		}
	}
	c := ledger.Counts()
	if len(keys) != 24 || len(lineages) != 6 || original != 24 || replayed != 40 || conflicts != 32 || denied != 30 || recovered != 2 ||
		c.Accepted != original || c.Replayed != replayed || c.Quarantined != conflicts || c.Visitors != 0 || c.Alerts != 0 {
		t.Fatal(len(keys), len(lineages), original, replayed, conflicts, denied, recovered, c)
	}
	t.Logf("regions=3 sites=%d nodes=%d selected_sites=1 unchanged_sites=5 restored_sites=%d denied_cross_site=%d accepted=%d replays=%d quarantined=%d visitors=%d alerts=%d", len(sites), len(keys), recovered, denied, c.Accepted, c.Replayed, c.Quarantined, c.Visitors, c.Alerts)
}
