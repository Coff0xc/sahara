package casework

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"slices"
	"testing"

	"github.com/Coff0xc/sahara/internal/workflow"
	"github.com/google/uuid"
)

func TestCaseCoverageIndependentRelationships(t *testing.T) {
	// Fixed labels come from this synthetic exercise, not the coverage algorithm.
	s := Snapshot{Case: Case{ID: uuid.NewString(), Anchor: uuid.NewString(), Created: 1, Revision: 4}, Related: []Fact{}, Gaps: []Gap{}}
	fact := func(id string, n int, stage string) Fact {
		return Fact{ID: id, Session: uuid.NewString(), Sequence: 1, Received: int64(n), Stages: []string{stage}, Decision: "unknown"}
	}
	from, to, other, manual := fact(s.Case.Anchor, 1, workflow.Issuance), fact(uuid.NewString(), 2, workflow.Redemption), fact(uuid.NewString(), 3, "other"), fact(uuid.NewString(), 4, "other")
	to.Decision = "read_only_action"
	s.Facts = []Fact{from, to, other}
	s.Related = []Fact{manual}
	s.Edges = []Edge{{Origin: from.ID, Destination: to.ID}}
	s.Gaps = []Gap{{Code: "sealed_excerpt_unavailable", Event: other.ID}, {Code: "retained_session_missing", Session: uuid.NewString()}}
	old := uuid.NewString()
	s.Reviews = []Review{
		{ID: old, Action: "associate", Event: other.ID, At: 5, Revision: 2, Reason: "possible_common_context"},
		{ID: uuid.NewString(), Action: "withdraw", Withdraws: old, At: 6, Revision: 3, Reason: "independent_activity"},
		{ID: uuid.NewString(), Action: "associate", Event: manual.ID, At: 7, Revision: 4, Reason: "material_overlap"},
	}
	s.Findings = Evaluate(s.Facts, s.Edges, s.Gaps)
	if err := validate(s); err != nil {
		t.Fatal(err)
	}
	c := Coverage(s)
	if c.Stages != (StageCounts{Observed: 4, Accepted: 4, Visible: 4, SourceLinked: 3, Decisions: 1, Reviewed: 1}) || len(c.Gaps) != 2 || len(c.Handoffs) != 1 || c.Handoffs[0] != (Edge{from.ID, to.ID}) {
		t.Fatal(c)
	}
	want := []string{"verified_handoff", "verified_handoff", "unconfirmed", "manual_association"}
	for i, label := range want {
		if c.Events[i].Relationship != label {
			t.Fatal("incorrect relationship", i)
		}
	}
	if c.Events[2].Review != "withdrawn" || c.Events[2].Source != "unavailable" || c.Events[2].Decision != "unknown" {
		t.Fatal("withdrawal or gap promoted to evidence")
	}
}

func TestCaseManifestDetachedSourcesAndTampering(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	marshal := func(v any) []byte {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	fact := func() Fact {
		return Fact{ID: uuid.NewString(), Session: uuid.NewString(), Sequence: 1, Received: 30, Stages: []string{}, Decision: "unknown"}
	}
	shared, different, unique := fact(), fact(), fact()
	firstID := uuid.NewString()
	segment := func(id string, facts ...Fact) []byte {
		t.Helper()
		s := Snapshot{Case: Case{ID: id, Anchor: facts[0].ID, Revision: 1, Created: 100}, Facts: facts, Edges: []Edge{}, Reviews: []Review{}, Related: []Fact{}, Gaps: []Gap{{Code: "sequence_missing", Session: facts[0].Session}}}
		s.Findings = Evaluate(s.Facts, s.Edges, s.Gaps)
		b, err := Sign(s, key)
		if err != nil {
			t.Fatal(err)
		}
		return marshal(b)
	}
	conflict := different
	conflict.Decision = "read_only_action"
	docs := [][]byte{segment(firstID, unique, shared, different), segment(uuid.NewString(), shared, conflict)}
	open := func(docs [][]byte) func(int) (io.ReadCloser, error) {
		return func(i int) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(docs[i])), nil }
	}
	var refs []SourceRef
	var attachments [][]byte
	for _, kind := range []string{"ai_summary", "external_observation", "sample_digest", "sample_analysis", "trial_report"} {
		// Observation 20 predates case creation at 100. Receipt 6000 is late.
		ref := SourceRef{Kind: kind, TimeBasis: "source_utc", Scope: "synthetic", SourceID: uuid.NewString(), CaseID: firstID, EventID: unique.ID, Observed: 20, Collected: 6000}
		raw := marshal(map[string]string{"event_id": unique.ID, "sample_sha256": digest([]byte("benign exercise"))})
		if kind == "sample_analysis" {
			raw = marshal(AnalysisReport{Format: "sahara-static-analysis-v1", Case: firstID, Event: unique.ID, Sample: digest([]byte("benign exercise")), ID: uuid.NewString(), Analyst: ref.SourceID, At: 20, Result: "benign"})
		}
		ref.SHA256 = digest(raw)
		refs = append(refs, ref)
		attachments = append(attachments, raw)
	}
	in := ArchiveInputs{Segments: len(docs), Segment: open(docs), Attachments: len(refs), Attachment: open(attachments)}
	parsed, err := ReadSources(bytes.NewReader(marshal(refs)))
	if err != nil || !slices.Equal(refs, parsed) {
		t.Fatal("sources")
	}
	m, err := SignManifest(in, refs, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	raw := marshal(m)
	result, err := VerifyManifest(bytes.NewReader(raw), in, pub)
	if err != nil || !slices.Equal(result.LateSources, []int{0, 1, 2, 3, 4}) || result.Distinct != 3 || result.Duplicates != 1 || !slices.Equal(result.Conflicts, []string{different.ID}) || !slices.Equal(result.Sources, refs) || len(result.Segments[1].Gaps) != 1 {
		t.Fatal("incorrect independently verified archive", err)
	}
	reject := func(data []byte, inputs ArchiveInputs, trusted ed25519.PublicKey) {
		t.Helper()
		if _, err := VerifyManifest(bytes.NewReader(data), inputs, trusted); err == nil {
			t.Fatal("accepted incomplete or altered archive")
		}
	}
	other, _, _ := ed25519.GenerateKey(nil)
	reject(raw, in, other)
	reject(append(raw, '{', '}'), in, pub)
	reject(bytes.Replace(raw, []byte(`"archive":`), []byte(`"archive":{},"archive":`), 1), in, pub)
	m.Archive.Segments[0].Gaps = []Gap{}
	reject(marshal(m), in, pub)
	wrong := in
	wrong.Attachments--
	reject(raw, wrong, pub)
	incorrect := slices.Clone(attachments)
	incorrect[0] = []byte(`{"synthetic":true}`)
	wrong = in
	wrong.Attachment = open(incorrect)
	reject(raw, wrong, pub)
	badRefs := slices.Clone(refs)
	for _, id := range []string{different.ID, uuid.NewString(), shared.ID} {
		badRefs[0].EventID = id
		if _, err := SignManifest(in, badRefs, pub, key); err == nil {
			t.Fatal("conflicting, missing or mismatched event accepted")
		}
	}
	wrong = in
	wrong.Segment = open([][]byte{docs[0], docs[0]})
	if _, err := SignManifest(wrong, nil, pub, key); err == nil {
		t.Fatal("attachments omitted")
	}
	wrong.Attachments = 0
	if _, err := SignManifest(wrong, nil, pub, key); err == nil {
		t.Fatal("repeated segment signed")
	}
}

func TestCaseManifestAcrossSingleCaseLimit(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var segments [][]byte
	for range 2 {
		session := uuid.NewString()
		s := Snapshot{Case: Case{ID: uuid.NewString(), Created: 1000, Revision: 1}, Facts: []Fact{}, Related: []Fact{}, Edges: []Edge{}, Gaps: []Gap{}, Reviews: []Review{}}
		for n := range MaxEvents {
			s.Facts = append(s.Facts, Fact{ID: uuid.NewString(), Session: session, Sequence: n + 1, Received: int64(n + 1), Stages: []string{}, Decision: "unknown"})
		}
		s.Case.Anchor = s.Facts[0].ID
		s.Findings = Evaluate(s.Facts, s.Edges, s.Gaps)
		b, err := Sign(s, key)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		segments = append(segments, raw)
	}
	in := ArchiveInputs{Segments: 2, Segment: func(i int) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(segments[i])), nil }}
	m, err := SignManifest(in, nil, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	got, err := VerifyManifest(bytes.NewReader(data), in, pub)
	if err != nil || got.Distinct != 2*MaxEvents || got.Duplicates != 0 || len(got.Conflicts) != 0 {
		t.Fatal("invalid multi-segment result", err)
	}
}
