package casework

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/workflow"
	"github.com/google/uuid"
)

func compareTestKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func compareTestSnapshot() Snapshot {
	a, b, c := uuid.NewString(), uuid.NewString(), uuid.NewString()
	session := uuid.NewString()
	return Snapshot{
		Case: Case{ID: uuid.NewString(), Anchor: a, Revision: 1, Created: 2700000000123},
		Facts: []Fact{
			{ID: a, Session: uuid.NewString(), Protocol: "http", Sequence: 1, Received: 100, Stages: []string{workflow.Issuance}, Action: "private-do-not-copy"},
			{ID: b, Session: session, Protocol: "mcp", Sequence: 1, Received: 110, Stages: []string{workflow.Redemption}},
			{ID: c, Session: session, Protocol: "mcp", Sequence: 2, Received: 120, Stages: []string{workflow.Attempt}, Decision: "validated_write_denied"},
		},
		Edges:   []Edge{{Origin: a, Destination: b}},
		Related: []Fact{}, Gaps: []Gap{}, Reviews: []Review{},
	}
}

func compareTestRaw(t *testing.T, s Snapshot, k ed25519.PrivateKey) []byte {
	t.Helper()
	s.Findings = Evaluate(s.Facts, s.Edges, s.Gaps)
	b, err := Sign(s, k)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func compareTestPair(t *testing.T, a, b Snapshot) Comparison {
	t.Helper()
	k := compareTestKey(t)
	left := compareTestRaw(t, a, k)
	right := compareTestRaw(t, b, k)
	result, err := Compare(bytes.NewReader(left), bytes.NewReader(right), k.Public().(ed25519.PublicKey))
	if err != nil || result.Format != ComparisonFormat || !result.BothVerified {
		t.Fatal("verification of synthetic pair", err)
	}
	out, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"private-do-not-copy", a.Case.ID, b.Case.ID, a.Case.Anchor, b.Case.Anchor, "2700000000123", hex.EncodeToString(k.Seed()),
		hex.EncodeToString(k.Public().(ed25519.PublicKey)), "operation_id", "snapshot_sha256", "signature", "key_id"} {
		if bytes.Contains(out, []byte(s)) {
			t.Fatal("sensitive or source field in comparison")
		}
	}
	return result
}

func requireCaseBand(t *testing.T, rows []SetCoverage, category string, both, left, right int) {
	t.Helper()
	for _, row := range rows {
		if row.Category == category {
			if row.Both != both || row.LeftOnly != left || row.RightOnly != right || row.Left != both+left || row.Right != both+right {
				t.Fatal("incorrect set comparison", row)
			}
			return
		}
	}
	t.Fatal("missing set category", category)
}

func TestCaseCompareVerifiedChanges(t *testing.T) {
	t.Run("HistoryOutlivesEvidence", func(t *testing.T) {
		a := compareTestSnapshot()
		b := a
		event, op := uuid.NewString(), uuid.NewString()
		b.Case.Revision = 3
		b.Reviews = []Review{
			{ID: op, Action: "associate", Revision: 2, At: 2700000000900, Event: event},
			{ID: uuid.NewString(), Action: "withdraw", Revision: 3, At: 2700000000901, Withdraws: op},
		}
		b.Gaps = []Gap{{Code: "review_evidence_unavailable", Event: event}}
		out := compareTestPair(t, a, b)
		d := out.Details
		if !out.Comparable || len(d.Reviews) != 2 || d.Reviews[0].Event != d.Reviews[1].Event ||
			len(d.Events) != 1 || d.Events[0].Left != "absent" || d.Events[0].Right != "absent" ||
			!slices.Contains(d.Events[0].Fields, "review_reference_only") {
			t.Fatal("withdrawn historical reference was treated as a fact")
		}
		requireCaseBand(t, d.Sets, "all_facts", 3, 0, 0)
		requireCaseBand(t, d.Sets, "active_associations", 0, 0, 0)
	})
	t.Run("AssociationReplaced", func(t *testing.T) {
		a := compareTestSnapshot()
		f := Fact{ID: uuid.NewString(), Session: uuid.NewString(), Sequence: 1, Received: 251}
		op := uuid.NewString()
		a.Case.Revision = 2
		a.Related = []Fact{f}
		a.Reviews = []Review{{ID: op, Action: "associate", Revision: 2, At: 2700000000900, Event: f.ID}}
		b := a
		b.Case.Revision = 4
		b.Reviews = append(slices.Clone(a.Reviews),
			Review{ID: uuid.NewString(), Action: "withdraw", Revision: 3, At: 2700000000901, Withdraws: op},
			Review{ID: uuid.NewString(), Action: "associate", Revision: 4, At: 2700000000902, Event: f.ID})
		d := compareTestPair(t, a, b).Details
		requireCaseBand(t, d.Sets, "all_facts", 4, 0, 0)
		requireCaseBand(t, d.Sets, "reviewed", 1, 0, 0)
		requireCaseBand(t, d.Sets, "active_associations", 0, 1, 1)
		if len(d.Reviews) != 2 || d.Reviews[0].Event != d.Reviews[1].Event || d.Reviews[0].WithdrawnRevision != 2 ||
			len(d.Events) != 1 || len(d.Events[0].Fields) != 0 {
			t.Fatal("replacement association changed evidence identity")
		}
	})
	a := compareTestSnapshot()
	related := Fact{ID: uuid.NewString(), Session: uuid.NewString(), Sequence: 1, Received: 200, Protocol: "ssh"}
	associate := Review{ID: uuid.NewString(), Revision: 2, Action: "associate", At: 2700000000200, Event: related.ID, Reason: "private-do-not-copy"}
	a.Case.Revision = 2
	a.Reviews = []Review{associate}
	a.Related = []Fact{related}
	a.Gaps = []Gap{{Code: "sealed_excerpt_unavailable", Event: related.ID}}
	b := a
	b.Case.Revision = 5
	b.Related = []Fact{}
	b.Facts = slices.Clone(a.Facts[1:])
	b.Facts[1].Decision = "read_only_action"
	b.Edges = []Edge{}
	b.Gaps = []Gap{{Code: "anchor_missing", Event: b.Case.Anchor},
		{Code: "review_evidence_unavailable", Event: related.ID},
		{Code: "handoff_origin_missing", Event: b.Facts[0].ID}}
	b.Reviews = append(slices.Clone(a.Reviews),
		Review{ID: uuid.NewString(), Revision: 3, At: 2700000000300, Action: "withdraw", Withdraws: associate.ID, Reason: "independent_activity"},
		Review{ID: uuid.NewString(), Revision: 4, At: 2700000000301, Action: "associate", Event: b.Facts[0].ID, Reason: "material_overlap"},
		Review{ID: uuid.NewString(), Revision: 5, At: 2700000000302, Action: "revoke_decoy", Event: b.Facts[1].ID, Decoy: uuid.NewString(), DecoyVersion: 2})
	result := compareTestPair(t, a, b)
	if !result.Comparable || result.Relation != "review_extension" || result.Details == nil {
		t.Fatal("compatible extension rejected")
	}
	d := result.Details
	if !d.Left.AnchorPresent || d.Right.AnchorPresent || d.Left.RuleResult != "matched" || d.Right.RuleResult != "insufficient_evidence" || len(d.Reviews) != 3 {
		t.Fatal("loss of supporting evidence not visible")
	}
	requireCaseBand(t, d.Sets, "primary", 2, 1, 0)
	requireCaseBand(t, d.Sets, "all_facts", 2, 2, 0)
	requireCaseBand(t, d.Sets, "reviewed", 0, 1, 0)
	requireCaseBand(t, d.Sets, "active_associations", 0, 1, 1)
	requireCaseBand(t, d.Sets, "support", 0, 3, 0)
	requireCaseBand(t, d.Sets, "counterexamples", 0, 0, 1)
	requireCaseBand(t, d.Sets, "handoffs", 0, 1, 0)
	requireCaseBand(t, d.Gaps, "sealed_excerpt_unavailable", 0, 1, 0)
	requireCaseBand(t, d.Gaps, "review_evidence_unavailable", 0, 0, 1)
	if len(d.Handoffs) != 1 || d.Handoffs[0] != (HandoffDifference{"left", 1, 2}) ||
		d.Reviews[0] != (ReviewExtension{Revision: 3, Event: 4, Action: "withdraw", WithdrawnRevision: 2}) ||
		d.Reviews[1].Event != 2 || d.Reviews[2].Action != "revoke_decoy" || len(d.Events) != 4 {
		t.Fatal("handoff or review cross-references lost")
	}
	if !d.Events[0].Anchor || d.Events[0].Right != "absent" || d.Events[3].Left != "reviewed" || d.Events[3].LeftIndex != 1 ||
		!slices.Contains(d.Events[2].Fields, "counter_right") || !slices.Contains(d.Events[2].Fields, "decision") ||
		!slices.Contains(d.Events[3].Fields, "review_evidence_unavailable_right") {
		t.Fatal("missing scope or coverage change")
	}
	body, _ := json.Marshal(result)
	for _, value := range []string{associate.ID, related.ID, related.Session, b.Reviews[2].ID, b.Reviews[3].Decoy, "2700000000302", "independent_activity", "read_only_action"} {
		if bytes.Contains(body, []byte(value)) {
			t.Fatal("source details leaked")
		}
	}
}

func TestCaseCompareSameRevision(t *testing.T) {
	a := compareTestSnapshot()
	peer := Fact{ID: uuid.NewString(), Session: uuid.NewString(), Sequence: 1, Received: 220}
	a.Reviews = []Review{{ID: uuid.NewString(), Revision: 2, At: 2700000000200, Event: peer.ID, Action: "associate"}}
	a.Case.Revision = 2
	a.Related = []Fact{peer}
	a.Gaps = []Gap{{Code: "graph_limit"}, {Code: "sequence_missing", Session: a.Facts[0].Session}}
	if identical := compareTestPair(t, a, a); !identical.Comparable || identical.Relation != "identical" || len(identical.Details.Events) > 0 || identical.Details.Left.GapCount != 2 {
		t.Fatal("identical export treated as complete or changed")
	}
	b := a
	b.Related = []Fact{}
	b.Facts = append(slices.Clone(a.Facts), peer)
	b.Facts[0].Action = "changed-private-do-not-copy"
	b.Gaps = []Gap{{Code: "graph_limit"}, {Code: "sequence_missing", Session: a.Facts[1].Session}}
	result := compareTestPair(t, a, b)
	d := result.Details
	if result.Relation != "same_revision" || len(d.Reviews) > 0 || len(d.Events) != 2 || !slices.Equal(d.Events[0].Fields, []string{"action"}) ||
		d.Events[1].Left != "reviewed" || d.Events[1].Right != "primary" || !slices.Contains(d.Events[1].Fields, "scope_changed") {
		t.Fatal("same-revision projection or scope change lost")
	}
	requireCaseBand(t, d.Sets, "active_associations", 1, 0, 0)
	requireCaseBand(t, d.Sets, "all_facts", 4, 0, 0)
	requireCaseBand(t, d.Gaps, "sequence_missing", 0, 1, 1)
	requireCaseBand(t, d.Gaps, "graph_limit", 1, 0, 0)
	slices.Reverse(b.Facts)
	slices.Reverse(b.Gaps)
	reordered := compareTestPair(t, b, b)
	if reordered.Relation != "identical" {
		t.Fatal("same input changed")
	}
	c := b
	c.Facts = slices.Clone(b.Facts)
	slices.Reverse(c.Facts)
	reordered = compareTestPair(t, b, c)
	if reordered.Relation != "same_revision" || len(reordered.Details.Events) != 0 {
		t.Fatal("array order treated as a fact change")
	}
}

func TestCaseCompareRefusals(t *testing.T) {
	for _, tc := range []struct {
		reason string
		mutate func(*Snapshot)
	}{
		{"different_case", func(s *Snapshot) { s.Case.ID = uuid.NewString() }},
		{"different_anchor", func(s *Snapshot) { s.Case.Anchor = s.Facts[1].ID }},
		{"different_creation", func(s *Snapshot) { s.Case.Created++ }},
		{"event_identity_changed", func(s *Snapshot) { s.Facts[0].Received++ }},
		{"divergent_reviews", func(s *Snapshot) { s.Reviews[0].At++ }},
		{"divergent_reviews", func(s *Snapshot) { s.Reviews[0].Reason = "private-do-not-copy" }},
		{"reverse_revision", func(s *Snapshot) { s.Reviews = []Review{}; s.Case.Revision = 1 }},
		{"unsupported_gap", func(s *Snapshot) { s.Gaps = []Gap{{Code: "private-do-not-copy"}} }},
		{"unsupported_gap", func(s *Snapshot) { s.Gaps = []Gap{{Code: "graph_limit"}, {Code: "graph_limit"}} }},
		{"ambiguous_scope", func(s *Snapshot) { s.Gaps = []Gap{{Code: "anchor_missing", Event: s.Case.Anchor}} }},
		{"ambiguous_scope", func(s *Snapshot) {
			s.Case.Revision++
			s.Reviews = append(s.Reviews, Review{ID: uuid.NewString(), Revision: 3, At: 2700000000201, Action: "associate", Event: s.Case.Anchor})
		}},
		{"ambiguous_scope", func(s *Snapshot) {
			s.Related = []Fact{s.Facts[1]}
			s.Facts = append(slices.Clone(s.Facts[:1]), s.Facts[2])
		}},
	} {
		a := compareTestSnapshot()
		a.Reviews = []Review{{ID: uuid.NewString(), Revision: 2, At: 2700000000200, Action: "associate", Event: a.Facts[1].ID}}
		a.Case.Revision = 2
		b := a
		b.Reviews = slices.Clone(a.Reviews)
		b.Facts = slices.Clone(a.Facts)
		tc.mutate(&b)
		c := compareTestPair(t, a, b)
		if c.Comparable || c.Relation != "incomparable" || c.Reason != tc.reason || c.Details != nil {
			t.Fatal("incompatible histories were merged", tc.reason, c.Reason)
		}
	}
}

func TestCaseCompareBusinessCoverage(t *testing.T) {
	a := compareTestSnapshot()
	b := a
	b.Facts = slices.Clone(a.Facts)
	b.Facts[0].ScenarioVersion = "data-catalog@1"
	b.Facts[0].Business = &BusinessProof{Site: "sensitive-private-site", Asset: "asset-internal", Generation: 1, Revision: 2, State: "held", ReplyStatus: 200,
		InventorySHA256: strings.Repeat("1", 64), SourceEvent: strings.Repeat("2", 64), PreviousRevision: strings.Repeat("3", 64), SnapshotMS: 80, EffectiveMS: 50}
	v2 := compareTestPair(t, a, b)
	if v2.Details.Left.BundleFormat != Format || v2.Details.Right.BundleFormat != BusinessFormat || !slices.Contains(v2.Details.Events[0].Fields, "business_evidence_right") {
		t.Fatal("v1 to v2 coverage")
	}
	c := b
	c.Checkpoints = []BusinessCheckpoint{{Event: c.Facts[0].ID, Bundle: strings.Repeat("4", 64), Workflow: strings.Repeat("5", 64)}}
	v3 := compareTestPair(t, b, c)
	if v3.Details.Right.BundleFormat != CheckpointFormat || !slices.Contains(v3.Details.Events[0].Fields, "checkpoint_right") {
		t.Fatal("v3 boundary")
	}
	d := c
	d.Checkpoints = slices.Clone(c.Checkpoints)
	d.Checkpoints[0].Workflow = strings.Repeat("6", 64)
	changed := compareTestPair(t, c, d)
	requireCaseBand(t, changed.Details.Sets, "checkpoints", 0, 1, 1)
	if !slices.Equal(changed.Details.Events[0].Fields, []string{"checkpoint_changed"}) {
		t.Fatal("changed checkpoint treated as stable")
	}
	body, _ := json.Marshal(changed)
	for _, word := range []string{"asset-internal", "sensitive-private-site", d.Checkpoints[0].Workflow, c.Checkpoints[0].Bundle, c.Facts[0].Business.SourceEvent} {
		if bytes.Contains(body, []byte(word)) {
			t.Fatal("business identifier exposed")
		}
	}
	proof := *c.Facts[0].Business
	proof.Generation++
	d.Facts = slices.Clone(c.Facts)
	d.Facts[0].Business = &proof
	if conflict := compareTestPair(t, c, d); conflict.Reason != "business_scope_changed" || conflict.Details != nil {
		t.Fatal("different business generations compared")
	}
}

func TestCaseCompareVerifier(t *testing.T) {
	key := compareTestKey(t)
	public := key.Public().(ed25519.PublicKey)
	s := compareTestSnapshot()
	raw := compareTestRaw(t, s, key)
	reject := func(a, b []byte, expected error) {
		t.Helper()
		out, err := Compare(bytes.NewReader(a), bytes.NewReader(b), public)
		if !errors.Is(err, expected) || out != (Comparison{}) {
			t.Fatal("verification did not fail closed", expected, err)
		}
	}
	reject(compareTestRaw(t, s, compareTestKey(t)), raw, ErrLeftVerification)
	reject(raw, compareTestRaw(t, s, compareTestKey(t)), ErrRightVerification)
	reject(raw, append(raw, '{', '}'), ErrRightVerification)
	reject(bytes.Repeat([]byte(" "), MaxBundleBytes+1), raw, ErrLeftVerification)
	reject(raw, bytes.Replace(raw, []byte(`"format"`), []byte(`"format":"private-do-not-copy","format"`), 1), ErrRightVerification)
	reject(raw, bytes.Replace(raw, []byte(s.Case.ID), []byte(uuid.NewString()), 1), ErrRightVerification)
	// A correctly signed but inconsistent synthetic snapshot must still
	// fail reference validation and shadow-rule recomputation.
	for _, modify := range []func(*Snapshot){
		func(s *Snapshot) { s.Findings[0].Result = "not_matched" },
		func(s *Snapshot) { s.Edges[0].Origin = uuid.NewString() },
	} {
		var malformed Bundle
		if err := json.Unmarshal(raw, &malformed); err != nil {
			t.Fatal(err)
		}
		modify(&malformed.Snapshot)
		body, err := canonical.Marshal(malformed.Snapshot)
		if err != nil {
			t.Fatal(err)
		}
		malformed.Digest = digest(body)
		malformed.Signature = hex.EncodeToString(ed25519.Sign(key, append([]byte(signingDomain), body...)))
		bad, err := json.Marshal(malformed)
		if err != nil {
			t.Fatal(err)
		}
		reject(raw, bad, ErrRightVerification)
	}
}
