package enterprise

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func associationLabForTest(t testing.TB) AssociationLaboratory {
	t.Helper()
	lab, err := NewAssociationLaboratory()
	if err != nil {
		t.Fatal(err)
	}
	return lab
}

func TestAssociationProofLifetime(t *testing.T) {
	l := associationLabForTest(t)
	at := time.Date(2027, 2, 22, 14, 0, 0, 0, time.UTC)
	reconcile := func(v string) AssociationEdge {
		t.Helper()
		e, err := l.Reconcile(AssociationTrial{33, "artifact-search", "http_ssh", v, true})
		if err != nil {
			t.Fatal(v, err)
		}
		return e
	}
	e := reconcile("confirmed")
	if len(e.Reference()) != 64 || !e.InScope(l.from, l.to) || e.InScope(l.to, l.from) ||
		e.VerifiedAt(at.Add(time.Minute)) || !e.VerifiedAt(at.Add(2*time.Minute)) || e.VerifiedAt(at.Add(10*time.Minute)) ||
		e.AssociationPair("http", "ssh") != "linked" || e.AssociationPair("ssh", "mcp") != "unknown" ||
		e.Gap != nil || !e.NearTimeHint || !e.SameSourceHint {
		t.Fatalf("bad proof %v", e)
	}
	for _, mutate := range []func(*AssociationEdge){
		func(x *AssociationEdge) { x.ValidUntil = x.ValidUntil.Add(time.Hour) },
		func(x *AssociationEdge) { x.OriginRef = x.DestinationRef },
		func(x *AssociationEdge) { x.toScope.Lineage = "synthetic-copy" },
		func(x *AssociationEdge) { x.SameSourceHint = false },
		func(x *AssociationEdge) { x.History = []AssociationRevision{} },
	} {
		x := e
		mutate(&x)
		if x.Reference() != "" || x.VerifiedAt(at.Add(4*time.Minute)) || x.InScope(x.fromScope, x.toScope) {
			t.Fatal("edited proof usable")
		}
	}
	raw, err := json.Marshal(e)
	var decoded AssociationEdge
	if err != nil || json.Unmarshal(raw, &decoded) != nil || decoded.Reference() != "" || strings.Contains(string(raw), e.OriginRef) || strings.Contains(string(raw), l.from.Lineage) {
		t.Fatal("transferable proof or leaked reference")
	}
	replay := reconcile("repeated")
	if replay.Replayed != 1 || replay.Reference() != e.Reference() || len(replay.History) != 1 {
		t.Fatal("replay changed approval")
	}
	revoked := reconcile("withdrawn")
	if revoked.RevokedAt != 2 || len(revoked.History) != 2 || revoked.History[1].Previous != e.Reference() || revoked.History[0] != e.History[0] ||
		revoked.Reference() != "" || revoked.VerifiedAt(at.Add(4*time.Minute)) || revoked.Gap == nil || revoked.Gap.Recoverable || revoked.Decision != "unknown" {
		t.Fatal("withdrawal did not invalidate evidence")
	}
	before, after := reconcile("late_before"), reconcile("late_after")
	if len(before.History) != 0 || before.Decision != "unknown" || !before.NearTimeHint || !before.SameSourceHint || before.Gap == nil || !before.Gap.Recoverable ||
		after.VerifiedAt(at.Add(4*time.Minute)) || !after.VerifiedAt(at.Add(5*time.Minute)) {
		t.Fatal("late evidence changed history")
	}
}

func TestAssociationIntegrity(t *testing.T) {
	l := associationLabForTest(t)
	for _, tc := range []struct {
		name string
		edit func(*associationFixture)
		want error
		gap  string
	}{
		{"wrong lineage", func(f *associationFixture) { f.source.Scope.Lineage = "synthetic-copy" }, ErrScope, ""},
		{"wrong mapping", func(f *associationFixture) { f.target.Version = "old" }, ErrScope, ""},
		{"wrong approval", func(f *associationFixture) { f.batch.Events[0].Revision++ }, ErrAssociation, ""},
		{"broken parent", func(f *associationFixture) { f.revisions[1].Previous = strings.Repeat("0", 64) }, ErrAssociation, ""},
		{"reordered", func(f *associationFixture) { f.revisions[0], f.revisions[1] = f.revisions[1], f.revisions[0] }, ErrAssociation, ""},
		{"contradictory retry", func(f *associationFixture) { f.revisions[1] = f.revisions[0]; f.revisions[1].Recorded = f.known }, ErrAssociation, ""},
		{"expired supplement", func(f *associationFixture) { f.revisions[0].Recorded = f.permit.Until }, ErrAssociation, ""},
		{"early supplement", func(f *associationFixture) { f.revisions[0].Recorded = f.permit.Start }, ErrAssociation, ""},
		{"identity conflict", func(f *associationFixture) { f.source.Groups[0].Conflict = true }, nil, "origin_missing"},
		{"ambiguous index", func(f *associationFixture) { f.target.Groups = append(f.target.Groups, f.target.Groups[0]) }, nil, "destination_missing"},
		{"evidence cleaned", func(f *associationFixture) { f.source.Groups[0].Index[0].EvidenceRef = "" }, nil, "origin_missing"},
		{"failed coverage", func(f *associationFixture) { f.target.Counts = nil }, nil, "destination_missing"},
		{"failed read", func(f *associationFixture) { f.target.Groups[0].Result = "failure" }, nil, "destination_missing"},
		{"future window", func(f *associationFixture) { f.source.Until = f.known.Add(time.Minute) }, nil, "origin_missing"},
		{"clock unknown", func(f *associationFixture) { f.source.Groups[0].Timing = "unknown" }, nil, "origin_missing"},
		{"received mismatch", func(f *associationFixture) {
			f.source.Groups[0].Index[0].Received = f.permit.Start.Add(20 * time.Second)
		}, nil, "unmatched"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := l.prepare(AssociationTrial{55, "artifact-search", "http_ssh", "withdrawn", false})
			if err != nil {
				t.Fatal(err)
			}
			if tc.gap != "" {
				f.revisions = f.revisions[:1]
			}
			tc.edit(&f)
			e, err := ReviewAssociation(f.permit, f.source, f.target, l.calendar, f.batch, f.revisions, f.known)
			if !errors.Is(err, tc.want) || e.Reference() != "" || e.EvidenceState != tc.gap || tc.gap != "" && (e.Gap == nil || e.Gap.Needed == "" || e.Gap.Owner == "" || !e.Gap.Due.Equal(f.permit.Until)) || err != nil && e.Version != "" {
				t.Fatalf("unexpected result %v %v", e, err)
			}
		})
	}
}

func TestAssociationSyntheticHoldout(t *testing.T) {
	l := associationLabForTest(t)
	linked, abstained := 0, 0
	for i, tc := range []struct{ line, route, variant, state string }{
		{"artifact-search", "http_ssh", "confirmed", "confirmed"},
		{"artifact-search", "ssh_mcp", "repeated", "confirmed"},
		{"purchase-review", "http_ssh", "late_after", "confirmed"},
		{"purchase-review", "ssh_mcp", "confirmed", "confirmed"},
		{"artifact-search", "http_mcp", "confirmed", "unsupported_edge"},
		{"artifact-search", "ssh_mcp", "removed", "unconfirmed"},
		{"purchase-review", "ssh_mcp", "bad_revision", "unconfirmed"},
		{"purchase-review", "http_ssh", "denied", "unconfirmed"},
		{"artifact-search", "ssh_mcp", "lost_origin", "origin_missing"},
		{"artifact-search", "http_ssh", "lost_destination", "destination_missing"},
		{"purchase-review", "http_ssh", "withdrawn", "withdrawn"},
		{"purchase-review", "ssh_mcp", "expired", "expired"},
		{"artifact-search", "http_ssh", "missing", "missing"},
		{"purchase-review", "http_ssh", "late_before", "missing"},
	} {
		e, err := l.Reconcile(AssociationTrial{801 + i, tc.line, tc.route, tc.variant, i%2 == 0})
		if err != nil || e.EvidenceState != tc.state {
			t.Fatalf("slot %d got %v %v", 801+i, e, err)
		}
		if tc.state == "confirmed" {
			if e.Decision != "linked" || e.Reference() == "" {
				t.Fatal("unconfirmed")
			}
			linked++
		} else {
			if e.Decision != "unknown" || e.Reference() != "" || e.Gap == nil {
				t.Fatal("unsupported conclusion")
			}
			abstained++
		}
		t.Logf("slot=%d line=%s route=%s variant=%s state=%s decision=%s", 801+i, tc.line, tc.route, tc.variant, e.EvidenceState, e.Decision)
	}
	t.Logf("separate development fixtures linked=%d unknown=%d", linked, abstained)
}

func BenchmarkAssociation(b *testing.B) {
	l := associationLabForTest(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e, err := l.Reconcile(AssociationTrial{(i % 65535) + 1, "artifact-search", "http_ssh", "confirmed", false})
		if err != nil || e.Reference() == "" {
			b.Fatal(err)
		}
	}
}
