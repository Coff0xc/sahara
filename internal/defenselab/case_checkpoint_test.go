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
