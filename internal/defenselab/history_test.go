package defenselab

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"
)

func readHistoryFixture(t *testing.T) HistoryInput {
	t.Helper()
	raw, err := os.ReadFile("../../eval/defense-lab/history.json")
	if err != nil {
		t.Fatal(err)
	}
	var input HistoryInput
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		t.Fatal(err)
	}
	return input
}

func TestReplayHistorySeparatesKnownAndCorrectedWithoutFutureLeakage(t *testing.T) {
	input := readHistoryFixture(t)
	actual, err := ReplayHistory(input)
	if err != nil {
		t.Fatal(err)
	}
	assertState := func(view HistoryView, want HistoryObject, references []string) {
		t.Helper()
		if len(view.Objects) != 3 || view.Objects[0] != want {
			t.Fatalf("unexpected history projection: %+v", view.Objects)
		}
		var observed []string
		for _, reference := range view.References {
			observed = append(observed, reference.ID)
			if reference.ID == "approval-1" && reference.ReceivedAt.Format(time.RFC3339) != "2026-05-07T10:12:00Z" {
				t.Fatal("retry overwrote the first known receipt")
			}
		}
		if !slices.Equal(observed, references) {
			t.Fatalf("historical references mismatch: %v", observed)
		}
	}
	assertState(actual.AsKnown, HistoryObject{"artifact-42", 1, "approved", "approval-1"},
		[]string{"index-1", "approval-1", "index-5"})
	assertState(actual.Corrected, HistoryObject{"artifact-42", 2, "withdrawn", "approval-2"},
		[]string{"index-1", "approval-1", "index-5", "approval-2"})
	wantGaps := []HistoryGap{
		{"as_known", "approvals", "missing_source_range", 2, 2},
		{"as_known", "artifact-index", "missing_source_range", 2, 4},
		{"corrected", "artifact-index", "missing_source_range", 2, 4},
	}
	if !reflect.DeepEqual(actual.Missing, wantGaps) || actual.AsKnown.Sources[0].CoversCheckpoint || !actual.Corrected.Sources[0].CoversCheckpoint {
		t.Fatalf("wrong declarations at cutoff: %+v %+v", actual.Missing, actual.Corrected.Sources)
	}
	slices.Reverse(input.Observations)
	slices.Reverse(input.Sources)
	slices.Reverse(input.Sources[1].Watermarks)
	reordered, err := ReplayHistory(input)
	if err != nil || !reflect.DeepEqual(actual, reordered) {
		t.Fatalf("arrival order changed the frozen report: %v", err)
	}
}

func TestReplayHistoryRejectsInvalidSourceIntegrity(t *testing.T) {
	tests := []struct {
		name   string
		change func(*HistoryInput)
	}{
		{"conflicting payload", func(input *HistoryInput) { input.Observations[4].State = "removed" }},
		{"source position reused", func(input *HistoryInput) { input.Observations[4].ID = "competing-id" }},
		{"missing event ID", func(input *HistoryInput) { input.Observations[0].ID = "" }},
		{"unknown source", func(input *HistoryInput) { input.Observations[0].Source = "unregistered" }},
		{"regressed watermark", func(input *HistoryInput) { input.Sources[0].Watermarks[1].ThroughSequence = 1 }},
		{"unpaired scope", func(input *HistoryInput) { input.World = "" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := readHistoryFixture(t)
			test.change(&input)
			if _, err := ReplayHistory(input); err == nil {
				t.Fatal("invalid history input was accepted")
			}
		})
	}
}

func TestReplayHistoryReportsUncertainClocksAndCompetingCausalEvidence(t *testing.T) {
	input := readHistoryFixture(t)
	input.Observations = append(input.Observations,
		Observation{ID: "clock-skew", Source: "artifact-index", Sequence: 2, Object: "skewed", Revision: 1,
			OccurredAt: input.Checkpoint, ReceivedAt: input.Checkpoint.Add(-time.Minute), State: "available"},
		Observation{ID: "unknown-time", Source: "artifact-index", Sequence: 3, Object: "unknown", Revision: 1,
			ReceivedAt: input.Checkpoint, State: "approved"},
		Observation{ID: "missing-parent", Source: "artifact-index", Sequence: 4, Object: "parented", Revision: 2,
			Previous: "historical-origin", OccurredAt: input.Checkpoint, ReceivedAt: input.Checkpoint, State: "withdrawn"},
		Observation{ID: "competing", Source: "artifact-index", Sequence: 6, Object: "artifact-42", Revision: 2,
			Previous: "approval-1", OccurredAt: input.Checkpoint, ReceivedAt: input.Checkpoint.Add(time.Minute), State: "held"},
	)
	report, err := ReplayHistory(input)
	if err != nil {
		t.Fatal(err)
	}
	corrected := report.Corrected
	if corrected.Objects[0].State != "unknown" || corrected.Objects[0].Event != "" || report.AsKnown.Objects[0].State != "approved" {
		t.Fatalf("competing revisions received a confident result: %+v %+v", corrected.Objects, report.AsKnown.Objects)
	}
	want := []HistoryUncertainty{
		{Reason: "competing_revision", Event: "approval-2"},
		{Reason: "clock_disagreement", Event: "clock-skew"},
		{Reason: "competing_revision", Event: "competing"},
		{Reason: "causal_parent_unavailable", Event: "missing-parent", Previous: "historical-origin"},
		{Reason: "event_time_unknown", Event: "unknown-time"},
	}
	if !slices.Equal(corrected.Uncertain, want) {
		t.Fatalf("missing uncertainty provenance: %+v", corrected.Uncertain)
	}
}

func TestReplayHistoryCoalescesLargeDeclaredMissingRange(t *testing.T) {
	input := readHistoryFixture(t)
	input.Sources[0].Watermarks[0].ThroughSequence = maxWireInteger
	input.Sources[0].Watermarks = input.Sources[0].Watermarks[:1]
	actual, err := ReplayHistory(input)
	if err != nil {
		t.Fatal(err)
	}
	if actual.Missing[0] != (HistoryGap{"as_known", "approvals", "missing_source_range", 2, maxWireInteger}) {
		t.Fatalf("missing range should be one bounded record: %+v", actual.Missing[0])
	}
}

func BenchmarkReplayHistoryMaximumFrozenObservations(b *testing.B) {
	checkpoint := time.Date(2026, 5, 7, 10, 30, 0, 0, time.UTC)
	input := HistoryInput{Checkpoint: checkpoint, AsKnownAt: checkpoint, Sources: []Source{
		{ID: "history", FirstSequence: 1, Watermarks: []Watermark{{ReceivedAt: checkpoint, OccurredThrough: checkpoint, ThroughSequence: MaxHistoryObservations}}},
	}}
	for seq := uint64(1); seq <= MaxHistoryObservations; seq++ {
		id := strconv.FormatUint(seq, 10)
		input.Observations = append(input.Observations, Observation{
			ID: "event-" + id, Source: "history", Sequence: seq, Object: "object-" + id,
			OccurredAt: checkpoint.Add(-time.Second), ReceivedAt: checkpoint, Revision: 1, State: "approved",
		})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		result, err := ReplayHistory(input)
		if err != nil || len(result.Corrected.Objects) != MaxHistoryObservations || len(result.Missing) != 0 {
			b.Fatalf("maximum bounded history failed: %v", err)
		}
	}
}
