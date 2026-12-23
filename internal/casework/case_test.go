package casework

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestRedactedCaseVerifyRejectsAmbiguousOrUntrustedDocuments(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	anchor := uuid.NewString()
	snapshot := Snapshot{Case: Case{ID: uuid.NewString(), Anchor: anchor, Revision: 1, Created: 1},
		Facts: []Fact{}, Related: []Fact{}, Edges: []Edge{}, Reviews: []Review{}, Gaps: []Gap{{Code: "anchor_missing", Event: anchor}}}
	snapshot.Findings = Evaluate(snapshot.Facts, snapshot.Edges, snapshot.Gaps)
	signed, err := Sign(snapshot, private)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.MarshalIndent(signed, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(bytes.NewReader(raw), public); err != nil {
		t.Fatal(err)
	}
	other, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(bytes.NewReader(raw), other); err == nil {
		t.Fatal("case verified under an unrelated trust anchor")
	}
	for _, altered := range []string{
		strings.Replace(string(raw), `"format"`, `"Format"`, 1),
		strings.Replace(string(raw), `"format"`, `"format":"ignored","format"`, 1),
		strings.Replace(string(raw), `"facts": []`, `"facts": null`, 1),
		strings.Replace(string(raw), anchor, uuid.NewString(), 1),
		string(raw) + "{}",
	} {
		if _, err := Verify(strings.NewReader(altered), public); err == nil {
			t.Fatal("case verification accepted an altered document")
		}
	}
	snapshot.Gaps = nil
	snapshot.Findings = Evaluate(snapshot.Facts, snapshot.Edges, snapshot.Gaps)
	if _, err := Sign(snapshot, private); err == nil {
		t.Fatal("signer accepted incomplete manifest references")
	}
}

func TestExactAdvisoryInventoryPositiveBenignAndUnclassified(t *testing.T) {
	advisory := Advisory{ID: "CVE-2099-4242", Product: "synthetic/catalog", Versions: []string{"1.0", "1.2"},
		Behavior: "permission_denied"}
	second := Advisory{ID: "CVE-2099-4243", Product: "synthetic/unrelated", Versions: []string{"3.1", "3.0"},
		Behavior: "availability_loss"}
	var digest string
	for _, test := range []struct {
		name   string
		fact   InventoryFact
		want   string
		reason string
	}{
		{"exact", InventoryFact{advisory.Product, "1.2", "permission_denied"}, "known_advisory_candidate", "exact_inventory_and_behavior"},
		{"normal", InventoryFact{advisory.Product, "1.2", "read_only"}, "unclassified", "behavior_differs"},
		{"other-release", InventoryFact{advisory.Product, "1.20", "permission_denied"}, "unclassified", "version_not_listed"},
		{"missing-fact", InventoryFact{advisory.Product, "", "read_only"}, "insufficient_evidence", "inventory_fact_missing"},
		{"other-product", InventoryFact{"synthetic/other", "1.2", "permission_denied"}, "unclassified", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := AdvisoryInput{CatalogVersion: "exercise-1", Fact: test.fact, Advisories: []Advisory{advisory, second}}
			actual, err := MatchAdvisories(input)
			if err != nil || actual.Classification != test.want {
				t.Fatalf("classification %+v %v", actual, err)
			}
			if actual.Digest == "" || len(actual.Candidates) > 1 ||
				(test.reason == "" && len(actual.Candidates) != 0) ||
				(test.reason != "" && (len(actual.Candidates) != 1 || actual.Candidates[0].Reason != test.reason)) {
				t.Fatalf("unverifiable match output: %+v", actual)
			}
			if digest == "" {
				digest = actual.Digest
			}
			input.Advisories[0], input.Advisories[1] = input.Advisories[1], input.Advisories[0]
			input.Advisories[0].Versions = []string{"3.0", "3.1"}
			reordered, err := MatchAdvisories(input)
			if err != nil || actual.Digest != digest || reordered.Digest != digest {
				t.Fatalf("digest did not identify the frozen normalized list: %+v %v", reordered, err)
			}
		})
	}
	_, err := MatchAdvisories(AdvisoryInput{CatalogVersion: "test-1", Fact: InventoryFact{"untrusted input!", "1", "read_only"}})
	if !errors.Is(err, ErrAdvisoryInput) {
		t.Fatal("parser accepted a non-inventory fact")
	}
}
