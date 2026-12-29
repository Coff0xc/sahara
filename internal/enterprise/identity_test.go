package enterprise

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestIdentityHistoryAndBoundaries(t *testing.T) {
	b := SyntheticIdentityBatch()
	r, err := ReplayIdentity(b)
	if err != nil || r.Authorized || r.Clock != "simulated" || len(r.History) != 16 || r.Allowed != 5 || r.Denied != 6 {
		t.Fatalf("counts %+v %v", r, err)
	}
	expected := []string{"recorded", "allowed", "role_denied", "recorded", "allowed", "recorded", "other_organization", "allowed", "recorded", "role_denied", "allowed", "recorded", "revoked", "stale_revision", "allowed", "expired"}
	previous := ""
	for i, h := range r.History {
		if h.Status != expected[i] || h.Previous != previous || !calendarDigest(h.Digest) {
			t.Fatal(i, h)
		}
		previous = h.Digest
		if h.Status == "allowed" {
			if h.ObjectRevision < 1 || !calendarDigest(h.Calendar) || !calendarDigest(h.ObjectDigest) {
				t.Fatal("missing E25 revision", i)
			}
		} else if h.Calendar != "" || h.ObjectDigest != "" || h.ObjectRevision != 0 {
			t.Fatal("unapproved disclosure", i)
		}
	}
	if r.History[7].Alias != r.History[4].Alias || r.History[7].Calendar == r.History[4].Calendar || previous != r.Head {
		t.Fatal("same alias in independent organizations")
	}
	prefix := b
	prefix.Events = b.Events[:5]
	original, err := ReplayIdentity(prefix)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = CheckIdentityPrefix(b, 5, original.Head); err != nil {
		t.Fatal("lost prior approval", err)
	}
	altered := b
	altered.Events = slices.Clone(b.Events)
	altered.Events[0].Maker = 3
	if _, err = CheckIdentityPrefix(altered, 5, original.Head); err == nil {
		t.Fatal("rewritten prefix")
	}
	b.Events = append(b.Events, b.Events[1])
	retried, err := ReplayIdentity(b)
	if err != nil || retried.Replayed != 1 || r.Head != retried.Head || !reflect.DeepEqual(r.History, retried.History) {
		t.Fatal("retry granted a new read")
	}
}

func TestIdentityInvalidJournalAndRecovery(t *testing.T) {
	for _, edit := range []func(*IdentityBatch){
		func(b *IdentityBatch) { b.Events[0].Board = 2 },
		func(b *IdentityBatch) { b.Events[0].Maker = b.Events[0].Checker },
		func(b *IdentityBatch) { b.Events[0].Role = "operator" },
		func(b *IdentityBatch) { b.Events[0].Department = "corp.invalid" },
		func(b *IdentityBatch) { b.Events[0].Member = 0 },
		func(b *IdentityBatch) { b.Events[0].Until = b.Events[0].At },
		func(b *IdentityBatch) { b.Events[1].Step = "directory_login" },
		func(b *IdentityBatch) { b.Events[1].At = b.Events[0].At.Add(-time.Second) },
		func(b *IdentityBatch) { b.Events[3].Expected = 0 },
		func(b *IdentityBatch) { b.Events[11].ID = 1 },
		func(b *IdentityBatch) { b.Events[11].Kind = "transfer" },
		func(b *IdentityBatch) { b.Source = "directory" },
	} {
		b := SyntheticIdentityBatch()
		edit(&b)
		if bad, err := ReplayIdentity(b); err == nil || len(bad.History) != 0 {
			t.Fatal("partial journal accepted")
		}
	}
	b := SyntheticIdentityBatch()
	b.Events = b.Events[:2]
	b.Events[1].Member = 2
	if r, err := ReplayIdentity(b); err != nil || r.History[1].Status != "unassigned" {
		t.Fatal("unassigned read", err)
	}
	b.Events[1].Member = 1
	b.Events[0].Until = b.Events[0].At.Add(60 * 24 * time.Hour)
	b.Events[1].At = b.Events[0].At.Add(50 * 24 * time.Hour)
	if r, err := ReplayIdentity(b); err != nil || r.History[1].Status != "unavailable" {
		t.Fatal("outside business horizon", err)
	}
}

func BenchmarkIdentity(b *testing.B) {
	sample := SyntheticIdentityBatch()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		report, err := ReplayIdentity(sample)
		if err != nil || report.Allowed != 5 || report.Denied != 6 {
			b.Fatal(err)
		}
	}
}
