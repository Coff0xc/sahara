package enterprise

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

func reviewCheckpoints(t testing.TB, b IdentityBatch, n, read int) IdentityReviewRequest {
	t.Helper()
	h, err := ReplayIdentity(b)
	if err != nil {
		t.Fatal(err)
	}
	return IdentityReviewRequest{
		Approved: IdentityCheckpoint{n, h.History[n-1].Digest},
		Current:  IdentityCheckpoint{len(h.History), h.Head},
		ReadID:   read, AsOf: h.History[len(h.History)-1].Event.At,
	}
}

func TestIdentityReviewHistoryAndRevocation(t *testing.T) {
	b := SyntheticIdentityBatch()
	for _, tc := range []struct {
		read, grant, end, revision int
		state, now                 string
	}{
		{2, 1, 4, 4, "role_changed", "revoked"},
		{5, 4, 9, 4, "transferred", "revoked"},
		{8, 6, 0, 1, "expired", "expired"},
		{11, 9, 12, 4, "revoked", "revoked"},
	} {
		req := reviewCheckpoints(t, b, tc.read, tc.read)
		r, err := ReviewIdentityRead(b, req)
		if err != nil || r.Authorized || r.AtRead != "allowed" || r.GrantID != tc.grant || r.Proposer == r.Approver ||
			r.EndedBy != tc.end || r.OriginalState != tc.state || r.CurrentStatus != tc.now || r.CurrentGrant != 0 ||
			r.CurrentRevision != tc.revision || r.ReadDigest != req.Approved.Head || r.EndedAt.IsZero() {
			t.Fatal("historical approval or current state", tc, r, err)
		}
	}
	// A later appointment can allow the same action. It cannot revive or
	// erase the revoked grant. Another member changes the directory revision.
	at := b.Events[15].At.Add(time.Second)
	appoint := IdentityEvent{ID: 17, Org: 1, Member: 1, Expected: 4, At: at, Kind: "appoint", Department: "artifacts", Role: "reader", Until: at.Add(time.Minute), Board: 1, Maker: 3, Checker: 4}
	sibling := appoint
	sibling.ID, sibling.Member, sibling.Expected = 18, 2, 5
	b.Events = append(b.Events, appoint, sibling, b.Events[10])
	req := reviewCheckpoints(t, b, 11, 11)
	saved := slices.Clone(b.Events)
	r, err := ReviewIdentityRead(b, req)
	if err != nil || r.Authorized || r.OriginalState != "revoked" || r.EndedBy != 12 || r.GrantID != 9 ||
		r.CurrentGrant != 17 || r.CurrentRevision != 6 || r.CurrentStatus != "allowed" || !slices.Equal(b.Events, saved) {
		t.Fatal("review mixed historical and current grants", r, err)
	}
	req.AsOf = appoint.Until
	if current, err := ReviewIdentityRead(b, req); err != nil || current.CurrentStatus != "expired" || current.CurrentGrant != 0 {
		t.Fatal("end boundary", current, err)
	}
}

func TestIdentityReviewRequiresBothCheckpoints(t *testing.T) {
	b := SyntheticIdentityBatch()
	ok := reviewCheckpoints(t, b, 11, 11)
	for _, edit := range []func(*IdentityBatch, *IdentityReviewRequest){
		func(_ *IdentityBatch, r *IdentityReviewRequest) { r.ReadID = 3 },
		func(_ *IdentityBatch, r *IdentityReviewRequest) { r.ReadID = 12 },
		func(_ *IdentityBatch, r *IdentityReviewRequest) { r.ReadID = 15 },
		func(_ *IdentityBatch, r *IdentityReviewRequest) { r.Approved.Head = r.Current.Head },
		func(_ *IdentityBatch, r *IdentityReviewRequest) { r.Current.Head = r.Approved.Head },
		func(_ *IdentityBatch, r *IdentityReviewRequest) { r.Current.Count-- },
		func(_ *IdentityBatch, r *IdentityReviewRequest) { r.AsOf = r.AsOf.Add(-time.Second) },
		func(b *IdentityBatch, _ *IdentityReviewRequest) { b.Events = b.Events[:11] },
		func(b *IdentityBatch, _ *IdentityReviewRequest) { b.Events[11].Checker = 8 },
		func(b *IdentityBatch, _ *IdentityReviewRequest) { b.Events[8].Maker = 7 },
	} {
		copy := b
		copy.Events = slices.Clone(b.Events)
		req := ok
		edit(&copy, &req)
		if r, err := ReviewIdentityRead(copy, req); err == nil || !reflect.DeepEqual(r, IdentityReviewReport{}) {
			t.Fatal("partial review accepted", r, err)
		}
	}
	if r, err := ReviewIdentityRead(b, ok); err != nil || r.CurrentStatus != "revoked" {
		t.Fatal("original replay did not recover", err)
	}
}

func BenchmarkIdentityReview(b *testing.B) {
	batch := SyntheticIdentityBatch()
	req := reviewCheckpoints(b, batch, 11, 11)
	b.ResetTimer()
	for range b.N {
		if r, err := ReviewIdentityRead(batch, req); err != nil || r.CurrentStatus != "revoked" {
			b.Fatal(err)
		}
	}
}
