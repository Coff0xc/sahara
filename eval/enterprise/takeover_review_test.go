package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/regional"
	"github.com/google/uuid"
)

func TestTakeoverReviewCLIInput(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	cut := regional.Cut{
		Control: regional.Control{
			Writer: regional.Writer{
				Scope: enterprise.EventScope{
					Binding: enterprise.Binding{Tenant: "synthetic", Region: "apac", Site: "site-a", Residency: "local"}, Lineage: "recovery-a",
				},
				Owner: uuid.NewString(), Term: 1,
			},
			Target: uuid.NewString(), Revision: 2, Head: strings.Repeat("1", 64),
		},
		Summary:     regional.Summary{Events: 1, Sessions: 1, Head: strings.Repeat("2", 64)},
		ReceiptHead: strings.Repeat("3", 64), Position: 1, Epoch: 3,
	}
	cutJSON, err := json.Marshal(cut)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := runTakeoverReview([]string{"cut-digest"}, bytes.NewReader(cutJSON), &out, now); code != 0 {
		t.Fatal("cut digest status", code)
	}
	var pin struct {
		Digest          string `json:"cut_sha256"`
		FieldAuthorized bool   `json:"field_authorized"`
	}
	if err := json.Unmarshal(out.Bytes(), &pin); err != nil || len(pin.Digest) != 64 || pin.FieldAuthorized {
		t.Fatal("cut digest response", err)
	}
	out.Reset()
	alias := bytes.Replace(cutJSON, []byte(`"epoch"`), []byte(`"Epoch"`), 1)
	if code := runTakeoverReview([]string{"cut-digest"}, bytes.NewReader(alias), &out, now); code != 2 || out.Len() != 0 {
		t.Fatal("case alias accepted", code)
	}

	sourceKey := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, ed25519.SeedSize))
	candidateKey := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{2}, ed25519.SeedSize))
	source := regional.TakeoverObservation{
		Format: regional.TakeoverObservationFormat, ReviewID: uuid.NewString(), Role: regional.TakeoverSourceFenced,
		Placement: cut.Control.Owner, FaultDomainSHA256: strings.Repeat("4", 64), EvidenceSHA256: strings.Repeat("5", 64),
		ObservedAt: now.Unix() - 20, ValidUntil: now.Unix() + 100, WritesDisabled: true, Cut: cut,
	}
	candidate := source
	candidate.Role, candidate.Placement = regional.TakeoverCandidateReadOnly, cut.Control.Target
	candidate.FaultDomainSHA256, candidate.EvidenceSHA256 = strings.Repeat("6", 64), strings.Repeat("7", 64)
	sign := func(o regional.TakeoverObservation, key ed25519.PrivateKey) regional.SignedTakeoverObservation {
		t.Helper()
		msg, err := o.SigningBytes()
		if err != nil {
			t.Fatal(err)
		}
		return regional.SignedTakeoverObservation{Observation: o, Signature: hex.EncodeToString(ed25519.Sign(key, msg))}
	}
	review := regional.TakeoverReview{Source: sign(source, sourceKey), Candidate: sign(candidate, candidateKey)}
	args := []string{"verify", source.ReviewID, pin.Digest, strconv.FormatInt(now.Unix()-30, 10),
		hex.EncodeToString(sourceKey.Public().(ed25519.PublicKey)), hex.EncodeToString(candidateKey.Public().(ed25519.PublicKey)),
		source.FaultDomainSHA256, candidate.FaultDomainSHA256}
	input, err := json.Marshal(review)
	if err != nil {
		t.Fatal(err)
	}
	if code := runTakeoverReview(args, bytes.NewReader(input), &out, now); code != 0 {
		t.Fatal("review status", code)
	}
	var report regional.TakeoverReviewReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || !report.ReviewReady || report.FieldAuthorized || report.Cut == nil || *report.Cut != cut {
		t.Fatal("review report", err, report)
	}
	out.Reset()
	args[2] = strings.Repeat("8", 64)
	if code := runTakeoverReview(args, bytes.NewReader(input), &out, now); code != 1 {
		t.Fatal("blocked review status", code)
	}
}
