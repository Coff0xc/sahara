package federation

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/analytics"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/google/uuid"
)

type summaryLab struct {
	now     time.Time
	window  SummaryWindow
	trust   analytics.Trust
	entries []SignedSummary
	keys    []ed25519.PrivateKey
}

func summaryFixture(t testing.TB) summaryLab {
	t.Helper()
	now := time.Unix(1700000000, 0).UTC()
	lab := summaryLab{now: now, trust: analytics.Trust{}, window: SummaryWindow{Tenant: "tenant-a", From: now.Add(-time.Hour), Until: now.Add(-5 * time.Minute)}}
	for i, home := range []string{"tenant-a/asia/site-a/local", "tenant-a/europe/site-b/europe", "tenant-a/americas/site-c/americas"} {
		b, err := enterprise.ParseBinding(home)
		if err != nil {
			t.Fatal(err)
		}
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		lineage, stream := uuid.NewString(), uuid.NewString()
		lab.keys = append(lab.keys, key)
		lab.trust[stream] = analytics.SitePin{PublicKey: hex.EncodeToString(pub), Lineage: lineage, Expires: now.Add(400 * 24 * time.Hour)}
		lab.window.Sites = append(lab.window.Sites, SummarySite{Binding: b, Lineage: lineage, RetentionDays: 1 + i, MaxAgeSeconds: 120})
		age := int64(i)
		message := Summary{Binding: b, Stream: stream, From: lab.window.From, Until: lab.window.Until, Revision: 1,
			Generated: now.Add(-30 * time.Second), Heartbeat: now.Add(-40 * time.Second), Registered: 8, Healthy: 8 - i, Requests: int64(i * 100), Rejected: int64(i), QueueAgeSeconds: &age}
		envelope, err := message.Sign(key)
		age = 99
		if err != nil || *envelope.Summary.QueueAgeSeconds != int64(i) {
			t.Fatal("signer did not snapshot age", err)
		}
		lab.entries = append(lab.entries, envelope)
	}
	return lab
}

func TestSummaryVerifiedCoverage(t *testing.T) {
	f := summaryFixture(t)
	review, err := ReviewSummaries(f.window, f.entries[:2], f.trust, f.now)
	if err != nil || len(review.Sites) != 3 || review.Sites[0].Status != "current" || review.Sites[0].Data == nil ||
		review.Sites[0].Data.Requests != 0 || review.Sites[2].Status != "missing" || review.Sites[2].Data != nil {
		t.Fatal(review, err)
	}
	*review.Sites[0].Data.QueueAgeSeconds = 88
	if *f.entries[0].Summary.QueueAgeSeconds != 0 {
		t.Fatal("mutable report changed the source")
	}
	review, err = ReviewSummaries(f.window, f.entries, f.trust, f.now.Add(80*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range review.Sites {
		if r.Status != "stale" || r.Data != nil {
			t.Fatal(r)
		}
	}
	later := f.window.Until.Add(24 * time.Hour)
	if _, err = ReviewSummaries(f.window, f.entries, f.trust, later); err == nil {
		t.Fatal("accepted expired data")
	}
	if _, err = ReviewSummaries(f.window, f.entries[1:], f.trust, later); err != nil {
		t.Fatal("retention crossed sites", err)
	}
}

func TestSummaryRestoreCorrections(t *testing.T) {
	f := summaryFixture(t)
	original := f.entries[1]
	alias := original.Summary
	alias.Stream = uuid.NewString()
	f.trust[alias.Stream] = f.trust[original.Summary.Stream]
	copy, err := alias.Sign(f.keys[1])
	if err != nil {
		t.Fatal(err)
	}
	change := alias
	change.Revision = 2
	change.Previous = copy.Digest
	change.Generated = change.Generated.Add(time.Second)
	change.Rejected = 2
	corrected, err := change.Sign(f.keys[1])
	if err != nil {
		t.Fatal(err)
	}
	all := append(slices.Clone(f.entries), copy, original, corrected, corrected)
	r, err := ReviewSummaries(f.window, all, f.trust, f.now)
	if err != nil || r.Duplicates != 3 || r.Corrections != 1 || r.Sites[1].Data == nil || r.Sites[1].Data.Rejected != 2 || r.Sites[1].Data.Requests != 100 {
		t.Fatal(r, err)
	}
	slices.Reverse(all)
	reordered, err := ReviewSummaries(f.window, all, f.trust, f.now)
	if err != nil || !reflect.DeepEqual(reordered, r) {
		t.Fatal(reordered, err)
	}
	for _, mutate := range []func(*Summary){
		func(s *Summary) { s.Revision = 3 },
		func(s *Summary) { s.Previous = strings.Repeat("e", 64) },
		func(s *Summary) { s.Revision = 1; s.Previous = "" },
		func(s *Summary) { s.Generated = alias.Generated },
	} {
		rev := change
		mutate(&rev)
		entry, err := rev.Sign(f.keys[1])
		if err != nil {
			t.Fatal(err)
		}
		set := append(slices.Clone(f.entries), copy, entry)
		res, err := ReviewSummaries(f.window, set, f.trust, f.now)
		if err != nil || res.Sites[1].Status != "conflict" || res.Sites[1].Data != nil || res.Sites[0].Data == nil {
			t.Fatal("conflicting correction leaked", res, err)
		}
	}
}

func TestSummaryUntrustedInput(t *testing.T) {
	for _, change := range []func(*summaryLab){
		func(f *summaryLab) { f.entries[1].Summary.Requests++ },
		func(f *summaryLab) { f.entries[1].Signature = f.entries[0].Signature },
		func(f *summaryLab) { f.entries[1].Digest = f.entries[0].Digest },
		func(f *summaryLab) { delete(f.trust, f.entries[1].Summary.Stream) },
		func(f *summaryLab) {
			id := f.entries[1].Summary.Stream
			p := f.trust[id]
			p.Expires = f.now
			f.trust[id] = p
		},
		func(f *summaryLab) { f.window.Sites[1].Residency = "other" },
		func(f *summaryLab) { f.window.Sites[1].Lineage = f.window.Sites[0].Lineage },
		func(f *summaryLab) { f.window.From = f.window.From.Add(time.Minute) },
		func(f *summaryLab) { f.window.Tenant = "other" },
		func(f *summaryLab) { f.window.Sites[1].Region = "other" },
		func(f *summaryLab) {
			s := f.entries[1].Summary
			s.Generated = f.now.Add(2 * time.Minute)
			f.entries[1], _ = s.Sign(f.keys[1])
		},
		func(f *summaryLab) {
			s := f.entries[1].Summary
			s.From = s.From.Add(time.Minute)
			f.entries[1], _ = s.Sign(f.keys[1])
		},
		func(f *summaryLab) {
			s := f.entries[1].Summary
			p := f.trust[s.Stream]
			p.PublicKey = f.trust[f.entries[0].Summary.Stream].PublicKey
			f.trust[s.Stream] = p
			f.entries[1], _ = s.Sign(f.keys[0])
		},
	} {
		f := summaryFixture(t)
		change(&f)
		review, err := ReviewSummaries(f.window, f.entries, f.trust, f.now)
		if err == nil || len(review.Sites) != 0 {
			t.Fatal("untrusted batch disclosed data", review)
		}
	}
}

func TestSummaryClosedFields(t *testing.T) {
	f := summaryFixture(t)
	raw, err := json.Marshal(f.entries)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ReadSignedSummaries(bytes.NewReader(raw)); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"node_id", "address", "evidence_ref", "identity_map", "model_input", "body", "actor", "REQUESTS", "requests"} {
		candidate := strings.Replace(string(raw), `"summary":{`, `"summary":{"`+field+`":0,`, 1)
		if _, err := ReadSignedSummaries(strings.NewReader(candidate)); err == nil {
			t.Fatal("forbidden field accepted", field)
		}
	}
	for _, value := range []string{
		strings.Replace(string(raw), `"requests":0,`, "", 1),
		strings.Replace(string(raw), `"requests":0,`, `"requests":null,`, 1),
		string(raw) + "[]", "null", strings.Repeat(" ", 1<<20) + "[]",
	} {
		if _, err := ReadSignedSummaries(strings.NewReader(value)); err == nil {
			t.Fatal("incomplete or unbounded input accepted")
		}
	}
	message := f.entries[0].Summary
	message.Rejected = 1
	if _, err := message.Sign(f.keys[0]); err == nil {
		t.Fatal("invalid denominator accepted")
	}
}

func BenchmarkSummaryVerifyThreeSites(b *testing.B) {
	f := summaryFixture(b)
	for b.Loop() {
		if _, err := ReviewSummaries(f.window, f.entries, f.trust, f.now); err != nil {
			b.Fatal(err)
		}
	}
}
