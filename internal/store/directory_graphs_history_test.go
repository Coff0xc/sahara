package store

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

func TestInventoryHistoryWithdrawnEvidenceNotConfirmed(t *testing.T) {
	f := investigationLab(t)
	ctx := t.Context()
	searchExec(t, f.Store, "UPDATE nodes SET label='site-node'")
	b, _ := enterprise.ParseBinding("one/east/workshop/east")
	zones, _ := enterprise.Zones("")
	confirmLabNode(t, f.Store, b, "node-01")
	f.issue()
	f.redeem(true)
	check := func(want int) {
		t.Helper()
		view, err := f.InventoryGraphs(ctx, b, zones, true)
		if err != nil || view.Graphs == nil || !view.Graphs.ObservationsAvailable || len(view.Graphs.Observations) != want {
			t.Fatal("current inventory observations", view.Graphs, err)
		}
		var total int
		var complete bool
		if err := f.InventoryHandoffHistory(ctx, b, func(page HandoffHistoryPage) error {
			total += len(page.Observations)
			complete = page.Complete
			return nil
		}); err != nil || total != want || !complete {
			t.Fatal("current retained relationship export", total, complete, err)
		}
	}
	check(1)
	if err := f.WithdrawWorkflowEvidence(ctx, f.h.Origin, 1, time.Unix(110, 0)); err != nil {
		t.Fatal(err)
	}
	check(0)
	f.history("destination_missing", "evidence_supplemented", "evidence_withdrawn")
}

func TestInventoryHandoffHistorySnapshot(t *testing.T) {
	s, session := searchFixture(t)
	ctx := t.Context()
	searchExec(t, s, "UPDATE nodes SET label='site-node'")
	b, _ := enterprise.ParseBinding("one/east/workshop/east")
	zones, _ := enterprise.Zones("")
	confirmLabNode(t, s, b, "node-01")
	searchExec(t, s, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<258)
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 SELECT 'origin-'||i,?,i,i,'config','GET','[]','observed',0,'{}' FROM n`, session)
	searchExec(t, s, `INSERT INTO event_evidence SELECT id,'node-01','sealed-hidden','ref-hidden' FROM events`)
	searchExec(t, s, `INSERT INTO workflow_handoffs
 SELECT 'proof-'||seq,'node-01','ssh','synthetic',id,'origin-'||(seq+1),310,1
 FROM events WHERE seq%2=1 ORDER BY seq`)
	quick, err := s.InventoryGraphs(ctx, b, zones, true)
	if err != nil || !quick.Graphs.SampleLimited || len(quick.Graphs.Observations) != 128 {
		t.Fatal("expected bounded sample", err)
	}
	var pages []HandoffHistoryPage
	err = s.InventoryHandoffHistory(ctx, b, func(p HandoffHistoryPage) error {
		pages = append(pages, p)
		if p.Page == 1 {
			// Prune the oldest evidence via a second connection between pages.
			_, err := s.DB.ExecContext(ctx, "DELETE FROM event_evidence WHERE event_id='origin-1'")
			return err
		}
		return nil
	})
	if err != nil || len(pages) != 2 || pages[0].Complete || !pages[1].Complete ||
		pages[0].Page != 1 || pages[1].Page != 2 || pages[0].DirectoryRevision != 1 || pages[1].DirectoryRevision != 1 ||
		pages[0].Retained != 128 || pages[1].Retained != 129 || len(pages[1].Observations) != 1 ||
		!reflect.DeepEqual(quick.Graphs.Observations, pages[0].Observations) {
		t.Fatal("history did not preserve the snapshot", len(pages), err)
	}
	seen := make(map[string]bool)
	for _, page := range pages {
		for _, item := range page.Observations {
			if seen[item.Reference] || item.Kind != "redeemed" {
				t.Fatal("duplicate or invalid relation")
			}
			seen[item.Reference] = true
		}
	}
	raw, _ := json.Marshal(pages)
	if len(seen) != 129 || strings.Contains(string(raw), "origin-") || strings.Contains(string(raw), "hidden") || strings.Contains(string(raw), "proof-") {
		t.Fatal("missing edge or raw identifier")
	}
	count := 0
	err = s.InventoryHandoffHistory(ctx, b, func(p HandoffHistoryPage) error {
		count++
		if !p.Complete || len(p.Observations) != 128 {
			t.Error("pruned evidence still returned or unnecessary extra page")
		}
		return nil
	})
	if err != nil || count != 1 {
		t.Fatal(count, err)
	}
	other, _ := enterprise.ParseBinding("other/east/workshop/east")
	if err = s.InventoryHandoffHistory(ctx, other, func(HandoffHistoryPage) error {
		t.Fatal("foreign scope")
		return nil
	}); !errors.Is(err, enterprise.ErrScope) {
		t.Fatal(err)
	}
	searchExec(t, s, "INSERT INTO event_evidence VALUES('origin-1','node-01','sealed-hidden','ref-hidden')")
	count = 0
	err = s.InventoryHandoffHistory(ctx, b, func(p HandoffHistoryPage) error {
		count++
		if p.Complete {
			t.Fatal("truncated export declared complete")
		}
		return context.Canceled
	})
	if !errors.Is(err, context.Canceled) || count != 1 {
		t.Fatal(count, err)
	}
}
