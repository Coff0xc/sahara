package regional

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestRegionalTakeoverReview(t *testing.T) {
	ctx := t.Context()
	scope, event := syntheticCommit()
	ledger, err := Open(ctx, sqliteDB(t), SQLite)
	if err != nil {
		t.Fatal(err)
	}
	control, err := ledger.Enroll(ctx, scope, ownerA, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	source := boundLedger(t, ledger, control.Writer)
	if _, err := source.Accept(ctx, scope, event); err != nil {
		t.Fatal(err)
	}
	event.Input.Observation.EventID[15] = 2
	event.Case = nil
	if _, err := source.Accept(ctx, scope, event); err != nil {
		t.Fatal(err)
	}
	lease, err := source.Acquire(ctx, scope, ownerA, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := source.Apply(ctx, lease, 1); err != nil {
		t.Fatal(err)
	}
	unfrozen, err := ledger.Snapshot(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := FrozenCutDigest(unfrozen); err == nil {
		t.Fatal("unfrozen cut accepted")
	}
	cut, err := source.Freeze(ctx, unfrozen, ownerB, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	digest, err := FrozenCutDigest(cut)
	if err != nil || cut.Position != 1 || cut.Summary.Pending != 1 {
		t.Fatal("frozen watermarks", err, cut)
	}
	impossible := cut
	impossible.Epoch = 2 * cut.Control.Term
	if _, err := FrozenCutDigest(impossible); err == nil {
		t.Fatal("receipt accepted without a delivery lease epoch")
	}
	impossible = cut
	impossible.Control.Rules = cut.Control.Revision
	if _, err := FrozenCutDigest(impossible); err == nil {
		t.Fatal("rule cursor accepted without corresponding edits")
	}

	// Independent keys and domains are synthetic review materials. No private
	// key, observation or fence assertion is read from a real site.
	sourceKey := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, ed25519.SeedSize))
	candidateKey := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{2}, ed25519.SeedSize))
	trust := TakeoverTrust{
		ReviewID: uuid.NewString(), CutSHA256: digest,
		SourceKey: sourceKey.Public().(ed25519.PublicKey), CandidateKey: candidateKey.Public().(ed25519.PublicKey),
		SourceFaultDomainSHA256: strings.Repeat("1", 64), CandidateFaultDomainSHA256: strings.Repeat("2", 64),
	}
	now := time.Unix(1800000000, 0).UTC()
	trust.FrozenAt = now.Unix() - 30
	sign := func(o TakeoverObservation, key ed25519.PrivateKey) SignedTakeoverObservation {
		t.Helper()
		message, err := o.SigningBytes()
		if err != nil {
			t.Fatal(err)
		}
		return SignedTakeoverObservation{Observation: o, Signature: hex.EncodeToString(ed25519.Sign(key, message))}
	}
	observation := TakeoverObservation{
		Format: TakeoverObservationFormat, ReviewID: trust.ReviewID, Role: TakeoverSourceFenced, Placement: ownerA,
		FaultDomainSHA256: trust.SourceFaultDomainSHA256, ObservedAt: now.Unix() - 20, ValidUntil: now.Unix() + 120,
		EvidenceSHA256: strings.Repeat("3", 64), WritesDisabled: true, Cut: cut,
	}
	candidate := observation
	candidate.Role, candidate.Placement = TakeoverCandidateReadOnly, ownerB
	candidate.FaultDomainSHA256, candidate.EvidenceSHA256 = trust.CandidateFaultDomainSHA256, strings.Repeat("4", 64)
	candidate.ObservedAt, candidate.ValidUntil = now.Unix()-10, now.Unix()+100
	input := TakeoverReview{Source: sign(observation, sourceKey), Candidate: sign(candidate, candidateKey)}
	report, err := VerifyTakeoverReview(input, trust, now)
	if err != nil || !report.ReviewReady || report.FieldAuthorized || report.Cut == nil || *report.Cut != cut || report.CutSHA256 != digest || report.FrozenAt != trust.FrozenAt || report.ValidUntil != candidate.ValidUntil || len(report.Blockers) != 0 {
		t.Fatalf("valid review: %+v, %v", report, err)
	}

	tests := []struct {
		name, blocker string
		change        func(*TakeoverReview, *TakeoverTrust)
	}{
		{"different receipts", "frozen_cut_mismatch", func(r *TakeoverReview, _ *TakeoverTrust) {
			o := candidate
			o.Cut.ReceiptHead = strings.Repeat("a", 64)
			r.Candidate = sign(o, candidateKey)
		}},
		{"unconfirmed fence", "write_fence_unconfirmed", func(r *TakeoverReview, _ *TakeoverTrust) {
			o := observation
			o.WritesDisabled = false
			r.Source = sign(o, sourceKey)
		}},
		{"expired observation", "observation_window_invalid", func(r *TakeoverReview, _ *TakeoverTrust) {
			o := observation
			o.ValidUntil = now.Unix()
			r.Source = sign(o, sourceKey)
		}},
		{"candidate observed too early", "observation_window_invalid", func(r *TakeoverReview, _ *TakeoverTrust) {
			o := candidate
			o.ObservedAt = observation.ObservedAt - 1
			r.Candidate = sign(o, candidateKey)
		}},
		{"source observed before freeze", "observation_window_invalid", func(_ *TakeoverReview, pinned *TakeoverTrust) {
			pinned.FrozenAt = observation.ObservedAt + 1
		}},
		{"wrong domain", "independent_evidence_missing", func(r *TakeoverReview, _ *TakeoverTrust) {
			o := candidate
			o.FaultDomainSHA256 = observation.FaultDomainSHA256
			r.Candidate = sign(o, candidateKey)
		}},
		{"different review", "review_binding_mismatch", func(r *TakeoverReview, _ *TakeoverTrust) {
			o := candidate
			o.ReviewID = uuid.NewString()
			r.Candidate = sign(o, candidateKey)
		}},
		{"untrusted signature", "candidate_observation_invalid", func(r *TakeoverReview, _ *TakeoverTrust) {
			r.Candidate = sign(candidate, sourceKey)
		}},
		{"invalid pending", "candidate_observation_invalid", func(r *TakeoverReview, _ *TakeoverTrust) {
			r.Candidate.Observation.Cut.Summary.Pending++
		}},
		{"independent cut differs", "frozen_cut_mismatch", func(_ *TakeoverReview, pinned *TakeoverTrust) {
			pinned.CutSHA256 = strings.Repeat("b", 64)
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			changed, pinned := input, trust
			tc.change(&changed, &pinned)
			got, err := VerifyTakeoverReview(changed, pinned, now)
			if err != nil || got.ReviewReady || got.FieldAuthorized || got.Cut != nil || !slices.Contains(got.Blockers, tc.blocker) {
				t.Fatalf("expected blocker %s: %+v, %v", tc.blocker, got, err)
			}
		})
	}
	badTrust := trust
	badTrust.CandidateKey = badTrust.SourceKey
	if _, err := VerifyTakeoverReview(input, badTrust, now); err == nil {
		t.Fatal("one observer key accepted for both roles")
	}
	if after, err := ledger.Snapshot(ctx, scope); err != nil || after != cut {
		t.Fatal("read-only review changed ledger", err)
	}
}
