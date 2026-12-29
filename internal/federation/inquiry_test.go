package federation

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

func TestInquiryRetainedEvidence(t *testing.T) {
	l, err := NewInquiryLab()
	if err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct {
		v, reason, session, sharing string
		notify                      int
	}{
		{"complete", "retained_chain", "linked", "summary_only", 0},
		{"shared_exit", "conflicting_mapping", "unknown", "summary_only", 0},
		{"changed_address", "retained_chain", "linked", "summary_only", 0},
		{"shared_account", "retained_chain", "linked", "summary_only", 0},
		{"clock_skew", "clock_boundary", "unknown", "summary_only", 0},
		{"missing", "missing_gateway", "unknown", "summary_only", 0},
		{"withdrawn", "withdrawn_endpoint", "unknown", "summary_only", 2},
		{"denied", "retained_chain", "linked", "denied", 0},
		{"handoff_revoked", "retained_chain", "linked", "withheld", 2},
	} {
		got, err := l.Review(i+1, tc.v)
		if err != nil || len(got.Levels) != 4 || got.PersonConfirmed || got.Levels[0].Status != "observed" || got.Levels[2].Reason != tc.reason ||
			got.Levels[3].Status != tc.session || got.Sharing != tc.sharing || got.Affected != tc.notify || len(got.Notify) != tc.notify ||
			(got.Levels[1].Status == "unknown") != (tc.v == "handoff_revoked") {
			t.Fatal(tc.v, err, got)
		}
		if tc.v == "withdrawn" && (got.Replayed != 1 || got.Revision != 2) {
			t.Fatal("duplicate correction")
		}
		if tc.v == "shared_account" && !reflect.DeepEqual(got.Levels[3].References, []int{4}) {
			t.Fatal("account linked another device")
		}
	}
}

func TestInquiryIndependentAuthorizationAndWithdrawal(t *testing.T) {
	l, err := NewInquiryLab()
	if err != nil {
		t.Fatal(err)
	}
	p, e, edge, now, err := l.fixture(17, "complete")
	if err != nil {
		t.Fatal(err)
	}
	first, err := ReviewInquiry(p, e, edge, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*InquiryPermit){
		func(x *InquiryPermit) { x.EvidenceSHA = "" },
		func(x *InquiryPermit) { x.Analyst.Revision++ },
		func(x *InquiryPermit) { x.Reviewer = x.Analyst },
		func(x *InquiryPermit) { x.Home.Site = "other" },
		func(x *InquiryPermit) { x.Until = now },
	} {
		bad := p
		mutate(&bad)
		if _, err := ReviewInquiry(bad, e, edge, nil, now); !errors.Is(err, ErrInquiry) {
			t.Fatal("approval", err)
		}
	}
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	restricted := p
	restricted.Coordinator.Status = "suspended"
	local, err := ReviewInquiry(restricted, e, edge, nil, now)
	if err != nil || local.Sharing != "denied" || !reflect.DeepEqual(local.Levels, first.Levels) {
		t.Fatal("local independence")
	}
	if _, err = local.SignNotice(key, now); err == nil {
		t.Fatal("unauthorized export")
	}
	raw, _ := json.Marshal(edge)
	var shown enterprise.AssociationEdge
	if json.Unmarshal(raw, &shown) != nil {
		t.Fatal("edge")
	}
	untrusted, err := ReviewInquiry(p, e, shown, nil, now)
	if err != nil || untrusted.Levels[1].Status != "unknown" || untrusted.Sharing != "withheld" {
		t.Fatal("display row trusted")
	}
	notice, err := first.SignNotice(key, now)
	if err != nil || notice.Verify(pub, p.CaseReference(), 0, now) != nil {
		t.Fatal("verify", err)
	}
	for _, bad := range []string{"references", "References", "site", "session_key", "evidence", "analyst", "local_review", "operator", "UsedBy"} {
		wire, _ := json.Marshal(notice)
		if bytes.Contains(wire, []byte(bad)) {
			t.Fatal("raw fields", bad)
		}
	}
	if notice.Verify(pub, p.CaseReference(), 1, now) == nil || notice.Verify(pub, p.CaseReference(), 0, p.Until) == nil ||
		notice.Verify(pub, summaryHash([]byte("other")), 0, now) == nil {
		t.Fatal("duplicate, expired or wrong case")
	}
	change := InquiryChange{2, 3, now, first.Audit}
	second, err := ReviewInquiry(p, e, edge, []InquiryChange{change}, now)
	if err != nil || !reflect.DeepEqual(second.Notify, e.UsedBy) || second.Audit == first.Audit {
		t.Fatal("notify")
	}
	correction, err := second.SignNotice(key, now)
	if err != nil || correction.Verify(pub, p.CaseReference(), 1, now) != nil || !correction.Notice.Withdrawn {
		t.Fatal("correction")
	}
	correction.Notice.Device = "linked"
	if correction.Verify(pub, p.CaseReference(), 1, now) == nil {
		t.Fatal("modified summary")
	}
	for _, bad := range []InquiryChange{
		{3, 3, now, first.Audit}, {2, 9, now, first.Audit}, {2, 3, now, ""}, {2, 3, now.Add(time.Second), first.Audit},
	} {
		if _, err = ReviewInquiry(p, e, edge, []InquiryChange{bad}, now); err == nil {
			t.Fatal("invalid correction")
		}
	}
	// Change address exactly at the half-open boundary. The old mapping
	// expires and the new one is usable only if all clock bounds permit it.
	e.Links[0].End = e.Observed
	e.Links[0].ErrorMS = 0
	e.Links = append(e.Links, InquiryLink{8, "mapping", 11, 21, e.Observed, p.Until, 0})
	e.ErrorMS = 0
	if _, err = ReviewInquiry(p, e, edge, nil, now); err == nil {
		t.Fatal("old inventory pin")
	}
	p.EvidenceSHA = e.Digest()
	exact, err := ReviewInquiry(p, e, edge, nil, now)
	if err != nil || exact.Levels[2].Status != "linked" || exact.Levels[2].References[0] != 8 {
		t.Fatal("half open interval")
	}
	e.ErrorMS = -1
	p.EvidenceSHA = e.Digest()
	missing, err := ReviewInquiry(p, e, edge, nil, now)
	if err != nil || missing.Levels[2].Reason != "unknown_clock" {
		t.Fatal("missing clock")
	}
}

func BenchmarkInquiry(b *testing.B) {
	l, err := NewInquiryLab()
	if err != nil {
		b.Fatal(err)
	}
	p, e, edge, now, err := l.fixture(42, "complete")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err = ReviewInquiry(p, e, edge, nil, now); err != nil {
			b.Fatal(err)
		}
	}
}
