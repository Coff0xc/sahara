package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/workflow"
	"github.com/google/uuid"
)

func TestAssociationCLI(t *testing.T) {
	now := time.Time{}
	for _, request := range []string{
		`{"source":"synthetic","mode":"demo"}`,
		`{"source":"synthetic","mode":"replay","trials":[{"slot":19,"template":"artifact-search","route":"http_ssh","variant":"confirmed","same_source_hint":true}]}`,
	} {
		var out bytes.Buffer
		var result struct {
			Rows []struct{ Edge enterprise.AssociationEdge }
		}
		if runAssociation(strings.NewReader(request), &out, now) != 0 || json.Unmarshal(out.Bytes(), &result) != nil || len(result.Rows) == 0 ||
			strings.Contains(out.String(), "synthetic-initial") || strings.Contains(out.String(), "event_id") || !strings.Contains(out.String(), `"field_authorized":false`) ||
			!strings.Contains(out.String(), `"decision":"linked"`) {
			t.Fatalf("invalid local projection %s", out.String())
		}
		for _, row := range result.Rows {
			if row.Edge.Reference() != "" {
				t.Fatal("decoded proof accepted")
			}
		}
	}
	for _, request := range []string{
		`{"source":"external","mode":"demo"}`,
		`{"source":"synthetic","mode":"demo","evidence":"raw"}`,
		`{"source":"synthetic","mode":"demo","trials":[]}`,
		`{"source":"synthetic","mode":"replay","trials":[{"slot":0}]}`,
		`{"source":"synthetic","mode":"replay","trials":[{"slot":1,"template":"artifact-search","route":"http_ssh","variant":"confirmed"},{"slot":1}]}`,
		`{"source":"synthetic","mode":"replay","trials":[{"slot":1,"template":"purchase-review","route":"ssh_mcp","variant":"unsupported"}]}`,
	} {
		var out bytes.Buffer
		if runAssociation(strings.NewReader(request), &out, now) != 2 || out.Len() != 0 {
			t.Fatal("invalid batch gave partial output")
		}
	}
}

type associationCopy struct {
	ID, Variant string
	Sessions    []struct{ ID, Protocol, Source string }
	Links       []struct{ From, To, State string }
}

func readAssociationArchive(t *testing.T, kind, want string) []byte {
	t.Helper()
	raw, err := os.ReadFile("../study/testdata/association-" + kind + ".json")
	if err != nil {
		t.Fatal(err)
	}
	normalized := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	if fmt.Sprintf("%x", sha256.Sum256(normalized)) != want {
		t.Fatal("study fixture changed, revalidate before measuring")
	}
	return raw
}

// Recreate only the unresolved subset of eval/study. Each arm gets a new
// graph. A matching synthetic E26 receipt binds a single missing edge of
// one slot to E32 evidence indices; it never recreates an omitted session.
func (c associationCopy) project(t *testing.T, lab enterprise.AssociationLaboratory, slot int, variant string) (string, enterprise.AssociationEdge) {
	t.Helper()
	index := map[string]int{}
	var events []workflow.Event
	for i, s := range c.Sessions {
		index[s.ID] = i
		event := workflow.Event{ID: "event-" + s.ID, Session: s.ID, Protocol: s.Protocol, Sequence: 1, Received: float64(i + 1), EvidenceSource: "event", Action: job.Open, Signals: []string{job.Offered}}
		if s.Protocol == "mcp" {
			event.Action = job.Receipt
			event.Signals = nil
		}
		events = append(events, event)
	}
	var evidence enterprise.AssociationEdge
	accepted := -1
	for i, link := range c.Links {
		if link.State != "origin_missing" && c.Variant != "omit-origin" {
			continue
		}
		a, b := index[link.From], index[link.To]
		left, right := c.Sessions[a], c.Sessions[b]
		if c.Variant == "omit-origin" && variant == "confirmed" {
			variant = "lost_origin"
		}
		trial := enterprise.AssociationTrial{Slot: slot, Template: "artifact-search", Route: left.Protocol + "_" + right.Protocol, Variant: variant, SameSource: left.Source != "" && left.Source == right.Source}
		proof, err := lab.Reconcile(trial)
		if err != nil || evidence.Version != "" {
			t.Fatal("unexpected evidence shape", err)
		}
		evidence = proof
		if !proof.VerifiedAt(time.Date(2027, 2, 22, 14, 4, 0, 0, time.UTC)) || proof.AssociationPair(left.Protocol, right.Protocol) != "linked" {
			continue
		}
		for idx, ref := range map[int]string{a: proof.OriginRef, b: proof.DestinationRef} {
			id, err := uuid.Parse(ref)
			if err != nil || int(binary.BigEndian.Uint16(id[:2])) != slot {
				t.Fatal("receipt for a different copy")
			}
			events[idx].ID = ref
		}
		accepted = i
	}
	var edges []workflow.Edge
	for i, link := range c.Links {
		a, b := &events[index[link.From]], &events[index[link.To]]
		issued, joined := job.SSHOffered, job.SSHJoined
		if b.Protocol == "mcp" {
			issued, joined = job.MCPOffered, job.MCPJoined
		}
		b.Signals = append(b.Signals, joined)
		if link.State != "verified_reference" && i != accepted {
			continue
		}
		a.Signals = append(a.Signals, issued)
		edges = append(edges, workflow.Edge{OriginEvent: a.ID, OriginSession: a.Session, DestinationEvent: b.ID, DestinationSession: b.Session, Destination: b.Protocol, Association: "verified_reference"})
	}
	if c.Variant == "omit-origin" {
		events = events[1:]
	}
	return enterprise.AssociationGraphDecision(events, edges, nil, c.Sessions[0].ID, c.Sessions[len(c.Sessions)-1].ID), evidence
}

func TestAssociationArchiveCopies(t *testing.T) {
	const inHash = "39e5ed7ca8d3d160c2cbf0550e2beed2ee6f92c1b83b45e815f41e37d2137cdc"
	const truthHash = "2460bc99943257aabc5a11dfaa569c9971b65bc8e3ecd6713d6f6bbe161070b4"
	raw := readAssociationArchive(t, "input", inHash)
	var archive []associationCopy
	if json.Unmarshal(raw, &archive) != nil || len(archive) != 26 {
		t.Fatal("archive")
	}
	lab, err := enterprise.NewAssociationLaboratory()
	if err != nil {
		t.Fatal(err)
	}
	predictions := map[string]string{}
	for _, row := range archive[18:24] {
		var slot int
		if _, err := fmt.Sscanf(row.ID, "case-%d", &slot); err != nil {
			t.Fatal(err)
		}
		control, _ := row.project(t, lab, slot, "missing")
		after, proof := row.project(t, lab, slot, "confirmed")
		withdrawn, revision := row.project(t, lab, slot, "withdrawn")
		if control != "unknown" || withdrawn != "unknown" || proof.Version == "" {
			t.Fatal("missing/retracted material must not decide a case", row.ID)
		}
		if revision.RevokedAt != 2 || len(revision.History) != 2 || len(proof.History) != 1 || revision.History[1].Previous != proof.History[0].Digest {
			t.Fatal("broken revocation chain", row.ID)
		}
		predictions[row.ID] = after
		t.Logf("%s graph=%v edges=%v control=%s supplemented=%s state=%s withdrawn=%s revisions=%v", row.ID, row.Sessions, row.Links, control, after, proof.EvidenceState, withdrawn, revision.History)
	}
	// Predictions are complete before the truth file is opened.
	labels := readAssociationArchive(t, "truth", truthHash)
	var truth map[string]struct{ Truth string }
	if json.Unmarshal(labels, &truth) != nil {
		t.Fatal("labels")
	}
	positive, recovered, wrong := 0, 0, 0
	for id, got := range predictions {
		expected := truth[id].Truth
		if expected == "linked" {
			positive++
			if got == expected {
				recovered++
			}
		}
		if got != "unknown" && got != expected {
			wrong++
		}
	}
	if len(predictions) != 6 || positive != 5 || recovered < 3 || wrong != 0 {
		t.Fatalf("expected five positives and one negative, recovered %d, wrong %d", recovered, wrong)
	}
	if !bytes.Equal(raw, readAssociationArchive(t, "input", inHash)) || !bytes.Equal(labels, readAssociationArchive(t, "truth", truthHash)) {
		t.Fatal("archive mutated")
	}
	t.Logf("synthetic supplemental copies recovered=%d/%d new_errors=%d no_proof_unknown=%d withdrawn_unknown=%d", recovered, positive, wrong, len(predictions), len(predictions))
}
