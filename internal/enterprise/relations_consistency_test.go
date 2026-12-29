package enterprise

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

// R03. Replay the same two recorded decisions at three independent read
// watermarks. The transferred history is descriptive, never a fresh grant.
func TestAssociationRevisionWatermarks(t *testing.T) {
	lab, err := NewAssociationLaboratory()
	if err != nil {
		t.Fatal(err)
	}
	for _, template := range []string{"purchase-review", "artifact-search"} {
		f, err := lab.prepare(AssociationTrial{Slot: 42, Template: template, Route: "http_ssh", Variant: "withdrawn"})
		if err != nil {
			t.Fatal(err)
		}
		at := func(known time.Time, changes []AssociationChange) AssociationEdge {
			t.Helper()
			e, err := ReviewAssociation(f.permit, f.source, f.target, lab.calendar, f.batch, changes, known)
			if err != nil {
				t.Fatal(err)
			}
			return e
		}
		before := f.permit.Start.Add(time.Minute)
		confirmed := f.permit.Start.Add(2 * time.Minute)
		withdrawn := f.permit.Start.Add(3 * time.Minute)
		first := at(before, f.revisions)
		if first.Decision != "unknown" || first.EvidenceState != "missing" || len(first.History) != 0 ||
			first.Gap == nil || first.Gap.Needed != "verified_handoff" || first.VerifiedAt(before) {
			t.Fatal("missing evidence was treated as confirmed")
		}
		past := at(confirmed, f.revisions)
		if !past.VerifiedAt(confirmed) || len(past.History) != 1 || past.History[0].Operation != "supplement" {
			t.Fatal("the supplement did not establish the recorded link")
		}
		now := at(withdrawn, f.revisions)
		if now.VerifiedAt(withdrawn) || now.Decision != "unknown" || now.EvidenceState != "withdrawn" ||
			now.Gap == nil || now.Gap.Needed != "independent_review" || len(now.History) != 2 ||
			now.History[0] != past.History[0] || now.History[1].Previous != past.Reference() || now.RevokedAt != 2 {
			t.Fatal("withdrawal lost the history or allowed the old link")
		}
		raw, err := json.Marshal(now.History)
		if err != nil {
			t.Fatal(err)
		}
		var history []AssociationRevision
		if err := json.Unmarshal(raw, &history); err != nil || len(history) != 2 {
			t.Fatal("invalid revision history")
		}
		changes := []AssociationChange{history[0].AssociationChange, history[1].AssociationChange}
		for _, point := range []struct {
			known time.Time
			want  AssociationEdge
		}{{before, first}, {confirmed, past}, {withdrawn, now}} {
			if !reflect.DeepEqual(at(point.known, changes), point.want) {
				t.Fatalf("%s: historical decision changed at %s", template, point.known)
			}
		}
	}
}

// R02. Colliding local names, event IDs and labels are intentional.
func TestTenantGraphsAfterDeviceRotation(t *testing.T) {
	build := func(tenant string, generation int) Inventory {
		t.Helper()
		b, err := ParseBinding(tenant + "/east/store/resident")
		if err != nil {
			t.Fatal(err)
		}
		live := []Registration{{ID: "node-1", Label: "PO-000042", Generation: generation, Services: []string{"erp"}}}
		change := DirectoryChange{Operation: "assign", Approval: "review", Assignments: []Assignment{{Node: "node-1", Generation: generation, Zone: "dmz"}}}
		v, err := Project(b, Directory{}, 0, live, &change)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	approved := func(v Inventory) Graphs {
		t.Helper()
		g := SiteGraphs(v, v.Directory, []string{"dmz"})
		g.AddHandoff(v.Binding, "same-origin", "same-receipt")
		if len(g.Placements) != 1 || len(g.Observations) != 1 || g.Observations[0].Node != "" {
			t.Fatal(g)
		}
		return g
	}
	a, b := build("alpha", 1), build("beta", 1)
	history, other := approved(a), approved(b)
	if history.Observations[0].Reference == other.Observations[0].Reference || history.Placements[0].To == other.Placements[0].To {
		t.Fatal("cross-tenant relation collision")
	}
	rotated := build("alpha", 2)
	for _, v := range []Inventory{b, rotated} {
		got := SiteGraphs(v, a.Directory, []string{"dmz"})
		if len(got.Placements) != 0 || len(got.Observations) != 0 || got.Unassigned != 1 {
			t.Fatalf("stale approval applied: %+v", got)
		}
	}
	if approved(rotated).Placements[0].To == history.Placements[0].To || !reflect.DeepEqual(approved(a), history) {
		t.Fatal("generation reused or historical graph changed")
	}
}

// D09. The underlying SSH business snapshot is identical on both sides of a
// role revocation. The later read must still use the changed role revision.
func TestSnapshotRoleWithdrawalKeepsPriorProof(t *testing.T) {
	b := SyntheticIdentityBatch()
	b.Events = b.Events[:14]
	prefix := b
	prefix.Events = b.Events[:11]
	prior, err := ReplayIdentity(prefix)
	if err != nil {
		t.Fatal(err)
	}
	before := prior.History[10]
	if before.Status != "allowed" || before.ObjectRevision < 1 || before.ObjectDigest == "" {
		t.Fatalf("expected a retained manifest preview: %+v", before)
	}
	after, err := CheckIdentityPrefix(b, len(prefix.Events), prior.Head)
	if err != nil || len(after.History) != 14 {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(after.History[:11], prior.History) {
		t.Fatal("withdrawal changed historical access proof")
	}
	for i, want := range []string{"revoked", "stale_revision"} {
		got := after.History[12+i]
		if got.Status != want || got.ObjectDigest != "" || got.ObjectRevision != 0 {
			t.Fatalf("old snapshot granted new access: %+v", got)
		}
	}
}
