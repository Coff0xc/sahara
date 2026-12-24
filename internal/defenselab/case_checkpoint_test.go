package defenselab

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/job"
)

func TestSignedBusinessCheckpointDoesNotHideSubsequentGaps(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	fact := func(revision int) casework.Fact {
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", revision)
		f := casework.ProjectEvent(id, "00000000-0000-4000-8000-000000000001", "http", revision, int64(revision*1000), job.Open, nil)
		f.ScenarioVersion = "artifact-search@2"
		f.Business = &casework.BusinessProof{Site: "northwind", Asset: "asset-index", Generation: 1, Revision: revision,
			State: "approved", InventorySHA256: strings.Repeat("a", 64), SourceEvent: fmt.Sprintf("%064x", revision),
			PreviousRevision: fmt.Sprintf("%064x", revision-1), ReplyStatus: 200, EffectiveMS: f.Received, SnapshotMS: f.Received}
		return f
	}
	first, later := fact(81), fact(83)
	snapshot := casework.Snapshot{
		Case:  casework.Case{ID: "00000000-0000-4000-8000-000000000002", Anchor: first.ID, Created: later.Received, Revision: 1},
		Facts: []casework.Fact{first, later},
	}
	snapshot.Findings = casework.Evaluate(snapshot.Facts, snapshot.Edges, snapshot.Gaps)
	replay := func(selected string) HistoryReport {
		t.Helper()
		bundle, err := casework.Sign(snapshot, private)
		if err != nil {
			t.Fatal(err)
		}
		wire, err := json.Marshal(bundle)
		if err != nil {
			t.Fatal(err)
		}
		bundle, err = casework.Verify(bytes.NewReader(wire), public)
		if err != nil {
			t.Fatal(err)
		}
		report, err := ReplayVerifiedCase(bundle, selected)
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	if report := replay(first.ID); report.AsKnown.Objects[0].State != "unknown" || len(report.Missing) == 0 {
		t.Fatalf("legacy case implied an origin: %+v", report)
	}
	checkpoint := casework.BusinessCheckpoint{Event: first.ID, Bundle: strings.Repeat("b", 64), Workflow: strings.Repeat("c", 64)}
	snapshot.Checkpoints = []casework.BusinessCheckpoint{checkpoint}
	if report := replay(first.ID); report.AsKnown.Objects[0].State != "approved" || len(report.Missing) != 0 ||
		report.SignedCase.BusinessCheckpoint == nil || *report.SignedCase.BusinessCheckpoint != checkpoint {
		t.Fatalf("signed checkpoint did not establish its exact revision: %+v", report)
	}
	if report := replay(later.ID); report.AsKnown.Objects[0].State != "unknown" || len(report.Missing) == 0 {
		t.Fatalf("signed checkpoint hid a missing successor: %+v", report)
	}
	snapshot.Checkpoints[0].Event = later.ID
	if _, err := casework.Sign(snapshot, private); err == nil {
		t.Fatal("a later checkpoint skipped primary lineage")
	}
}

func TestLateSSHWatermarkSurvivesNewerLiveView(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	fact := func(n, revision int, protocol string, snapshot int64) casework.Fact {
		f := casework.ProjectEvent(fmt.Sprintf("00000000-0000-4000-8000-%012d", n),
			"00000000-0000-4000-8000-000000000099", protocol, n, int64(n)*1000, job.Open, nil)
		f.ScenarioVersion = "artifact-search@1"
		f.Business = &casework.BusinessProof{Site: "northwind", Asset: "asset-index", Generation: 1,
			Revision: revision, State: "approved", InventorySHA256: strings.Repeat("a", 64),
			SourceEvent: fmt.Sprintf("%064x", revision), ReplyStatus: 200, EffectiveMS: int64(revision) * 1000, SnapshotMS: snapshot}
		if revision > 1 {
			f.Business.PreviousRevision = fmt.Sprintf("%064x", revision-1)
		}
		return f
	}
	early, live, delayed := fact(1, 1, "http", 1000), fact(2, 2, "http", 2000), fact(3, 1, "ssh", 1500)
	verified := func() casework.Bundle {
		s := casework.Snapshot{Case: casework.Case{ID: "00000000-0000-4000-8000-000000000008", Anchor: delayed.ID, Revision: 1, Created: 4000},
			Facts: []casework.Fact{early, live, delayed}}
		s.Findings = casework.Evaluate(s.Facts, nil, nil)
		b, err := casework.Sign(s, private)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		b, err = casework.Verify(bytes.NewReader(raw), public)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	b := verified()
	for id, rev := range map[string]uint64{early.ID: 1, live.ID: 2, delayed.ID: 1} {
		r, err := ReplayVerifiedCase(b, id)
		if err != nil || len(r.Missing) != 0 || len(r.AsKnown.Objects) != 1 || r.AsKnown.Objects[0].Revision != rev ||
			len(r.Corrected.Objects) != 1 || r.Corrected.Objects[0].Revision != rev {
			t.Fatalf("snapshot %s: %+v, %v", id, r, err)
		}
	}
	delayed.Business.State = "reapproved"
	if _, err := ReplayVerifiedCase(verified(), delayed.ID); err == nil {
		t.Fatal("different state on one source ID hidden by policy projection")
	}
}
