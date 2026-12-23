// Package defenselab contains offline projections for authorized defensive evaluation.
package defenselab

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"time"
)

const (
	HistoryVersion         = "sahara-history-v1"
	MaxHistorySources      = 128
	MaxHistoryObservations = 32768
	MaxHistoryWatermarks   = 4096
	maxWireInteger         = uint64(1<<53 - 1)
)

var historyID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

type HistoryInput struct {
	Tenant       string        `json:"tenant,omitempty"`
	World        string        `json:"world,omitempty"`
	Checkpoint   time.Time     `json:"checkpoint"`
	AsKnownAt    time.Time     `json:"as_known_at"`
	Sources      []Source      `json:"sources"`
	Observations []Observation `json:"observations"`
}

type Source struct {
	ID            string      `json:"id"`
	FirstSequence uint64      `json:"first_sequence"`
	Watermarks    []Watermark `json:"watermarks"`
}

type Watermark struct {
	ReceivedAt      time.Time `json:"received_at"`
	OccurredThrough time.Time `json:"occurred_through"`
	ThroughSequence uint64    `json:"through_sequence"`
}

type Observation struct {
	ID         string    `json:"event_id"`
	Source     string    `json:"source"`
	Sequence   uint64    `json:"sequence"`
	OccurredAt time.Time `json:"occurred_at"`
	ReceivedAt time.Time `json:"received_at"`
	Object     string    `json:"object"`
	Revision   uint64    `json:"revision"`
	Previous   string    `json:"previous_event_id,omitempty"`
	State      string    `json:"state"`
}

type HistoryReport struct {
	Version    string                `json:"version"`
	Tenant     string                `json:"tenant,omitempty"`
	World      string                `json:"world,omitempty"`
	Checkpoint time.Time             `json:"checkpoint"`
	AsKnownAt  time.Time             `json:"as_known_at"`
	AsKnown    HistoryView           `json:"as_known"`
	Corrected  HistoryView           `json:"corrected"`
	Missing    []HistoryGap          `json:"missing"`
	SignedCase *CaseHistoryReference `json:"signed_case,omitempty"`
}

type HistoryView struct {
	Objects    []HistoryObject      `json:"objects"`
	References []Observation        `json:"references"`
	Uncertain  []HistoryUncertainty `json:"uncertain"`
	Sources    []HistoryCoverage    `json:"sources"`
}

type HistoryObject struct {
	ID       string `json:"object"`
	Revision uint64 `json:"revision"`
	State    string `json:"state"`
	Event    string `json:"event_id"`
}

type HistoryUncertainty struct {
	Reason   string `json:"reason"`
	Event    string `json:"event_id"`
	Previous string `json:"previous_event_id,omitempty"`
}

type HistoryCoverage struct {
	Source           string     `json:"source"`
	Watermark        *Watermark `json:"watermark,omitempty"`
	CoversCheckpoint bool       `json:"covers_checkpoint"`
}

type HistoryGap struct {
	View   string `json:"view"`
	Source string `json:"source"`
	Reason string `json:"reason"`
	First  uint64 `json:"first_sequence,omitempty"`
	Last   uint64 `json:"last_sequence,omitempty"`
}

type historyPosition struct {
	source   string
	sequence uint64
}

// ReplayHistory reconstructs two views at the same business cutoff. Recorded
// receipt time gates the first view; the second uses the frozen input. No
// listener, database, generation or policy execution is involved.
func ReplayHistory(input HistoryInput) (HistoryReport, error) {
	return replayHistory(input, "")
}

func replayHistory(input HistoryInput, baseline string) (HistoryReport, error) {
	if input.Checkpoint.IsZero() || input.AsKnownAt.IsZero() || len(input.Sources) == 0 ||
		len(input.Sources) > MaxHistorySources || len(input.Observations) > MaxHistoryObservations {
		return HistoryReport{}, fmt.Errorf("history cutoffs or input size invalid")
	}
	if input.Tenant != "" || input.World != "" {
		if !historyID.MatchString(input.Tenant) || !historyID.MatchString(input.World) {
			return HistoryReport{}, fmt.Errorf("history requires a paired tenant and world scope")
		}
	}
	sources, err := historySources(input.Sources)
	if err != nil {
		return HistoryReport{}, err
	}
	observations, err := historyEvents(input.Observations, sources)
	if err != nil {
		return HistoryReport{}, err
	}
	checkpoint, asKnownAt := input.Checkpoint.UTC(), input.AsKnownAt.UTC()
	known, knownMissing := projectHistory("as_known", checkpoint, asKnownAt, sources, observations, baseline)
	corrected, correctedMissing := projectHistory("corrected", checkpoint, time.Time{}, sources, observations, baseline)
	return HistoryReport{Version: HistoryVersion, Tenant: input.Tenant, World: input.World, Checkpoint: checkpoint,
		AsKnownAt: asKnownAt, AsKnown: known, Corrected: corrected, Missing: append(knownMissing, correctedMissing...)}, nil
}

func historySources(input []Source) (map[string]Source, error) {
	sources := make(map[string]Source, len(input))
	count := 0
	for _, source := range input {
		if !historyID.MatchString(source.ID) || source.FirstSequence == 0 || source.FirstSequence > maxWireInteger || sources[source.ID].ID != "" {
			return nil, fmt.Errorf("history source identifier or first position invalid")
		}
		count += len(source.Watermarks)
		if count > MaxHistoryWatermarks {
			return nil, fmt.Errorf("history watermark limit exceeded")
		}
		source.Watermarks = slices.Clone(source.Watermarks)
		for index := range source.Watermarks {
			mark := &source.Watermarks[index]
			if mark.ReceivedAt.IsZero() || mark.OccurredThrough.IsZero() || mark.ReceivedAt.Before(mark.OccurredThrough) ||
				mark.ThroughSequence < source.FirstSequence-1 || mark.ThroughSequence > maxWireInteger {
				return nil, fmt.Errorf("invalid watermark for history source %q", source.ID)
			}
			mark.ReceivedAt, mark.OccurredThrough = mark.ReceivedAt.UTC(), mark.OccurredThrough.UTC()
		}
		slices.SortFunc(source.Watermarks, func(a, b Watermark) int {
			return cmp.Or(a.ReceivedAt.Compare(b.ReceivedAt), a.OccurredThrough.Compare(b.OccurredThrough), cmp.Compare(a.ThroughSequence, b.ThroughSequence))
		})
		for index, mark := range source.Watermarks {
			if index == 0 {
				continue
			}
			previous := source.Watermarks[index-1]
			if mark.OccurredThrough.Before(previous.OccurredThrough) || mark.ThroughSequence < previous.ThroughSequence {
				return nil, fmt.Errorf("regressing watermark for history source %q", source.ID)
			}
		}
		sources[source.ID] = source
	}
	return sources, nil
}

func historyEvents(input []Observation, sources map[string]Source) ([]Observation, error) {
	ids := make(map[string]int, len(input))
	positions := make(map[historyPosition]string, len(input))
	events := make([]Observation, 0, len(input))
	for _, event := range input {
		source, found := sources[event.Source]
		if !found || !historyID.MatchString(event.ID) || !historyID.MatchString(event.Object) ||
			event.Sequence < source.FirstSequence || event.Sequence > maxWireInteger || event.ReceivedAt.IsZero() ||
			event.Revision == 0 || event.Revision > maxWireInteger || !historyState(event.State) ||
			(event.Revision == 1 && event.Previous != "") ||
			(event.Revision > 1 && (!historyID.MatchString(event.Previous) || event.Previous == event.ID)) {
			return nil, fmt.Errorf("invalid history observation")
		}
		event.OccurredAt, event.ReceivedAt = event.OccurredAt.UTC(), event.ReceivedAt.UTC()
		position := historyPosition{source: source.ID, sequence: event.Sequence}
		if previous := positions[position]; previous != "" && previous != event.ID {
			return nil, fmt.Errorf("history source %q position %d contains conflicting event identifiers", source.ID, event.Sequence)
		}
		positions[position] = event.ID
		if index, exists := ids[event.ID]; exists {
			// The earliest authenticated receipt bounds what the observer could
			// know. A later retry cannot rewrite the business record.
			existing := events[index]
			existing.ReceivedAt = event.ReceivedAt
			if existing != event {
				return nil, fmt.Errorf("conflicting duplicate history event %q", event.ID)
			}
			if event.ReceivedAt.Before(events[index].ReceivedAt) {
				events[index].ReceivedAt = event.ReceivedAt
			}
			continue
		}
		ids[event.ID] = len(events)
		events = append(events, event)
	}
	slices.SortFunc(events, func(a, b Observation) int {
		return cmp.Or(a.OccurredAt.Compare(b.OccurredAt), cmp.Compare(a.Source, b.Source), cmp.Compare(a.Sequence, b.Sequence), cmp.Compare(a.ID, b.ID))
	})
	return events, nil
}

func historyState(state string) bool {
	switch state {
	case "available", "approved", "held", "withdrawn", "removed":
		return true
	}
	return false
}

func projectHistory(name string, checkpoint, receiptCutoff time.Time, sources map[string]Source, observations []Observation, baseline string) (HistoryView, []HistoryGap) {
	view := HistoryView{Objects: []HistoryObject{}, References: make([]Observation, 0, len(observations)),
		Uncertain: []HistoryUncertainty{}, Sources: make([]HistoryCoverage, 0, len(sources))}
	missing := []HistoryGap{}
	positions := make(map[string][]uint64, len(sources))
	objects := make([]*Observation, 0, len(observations))
	for index := range observations {
		event := &observations[index]
		if event.OccurredAt.After(checkpoint) || !knownReceipt(event.ReceivedAt, receiptCutoff) {
			continue
		}
		view.References = append(view.References, *event)
		positions[event.Source] = append(positions[event.Source], event.Sequence)
		switch {
		case event.OccurredAt.IsZero():
			view.Uncertain = append(view.Uncertain, HistoryUncertainty{Reason: "event_time_unknown", Event: event.ID})
		case event.ReceivedAt.Before(event.OccurredAt):
			view.Uncertain = append(view.Uncertain, HistoryUncertainty{Reason: "clock_disagreement", Event: event.ID})
		default:
			objects = append(objects, event)
		}
	}
	slices.SortFunc(objects, func(a, b *Observation) int {
		return cmp.Or(cmp.Compare(a.Object, b.Object), cmp.Compare(a.Revision, b.Revision), cmp.Compare(a.ID, b.ID))
	})
	for index := 0; index < len(objects); {
		next := index + 1
		for next < len(objects) && objects[next].Object == objects[index].Object {
			next++
		}
		state, uncertainties := projectHistoryObject(objects[index:next], baseline)
		view.Objects = append(view.Objects, state)
		view.Uncertain = append(view.Uncertain, uncertainties...)
		index = next
	}
	for _, source := range sources {
		coverage, gaps := historyCoverage(name, checkpoint, receiptCutoff, source, positions[source.ID])
		view.Sources = append(view.Sources, coverage)
		missing = append(missing, gaps...)
	}
	slices.SortFunc(view.Sources, func(a, b HistoryCoverage) int { return cmp.Compare(a.Source, b.Source) })
	slices.SortFunc(view.Uncertain, func(a, b HistoryUncertainty) int {
		return cmp.Or(cmp.Compare(a.Event, b.Event), cmp.Compare(a.Reason, b.Reason))
	})
	slices.SortFunc(missing, func(a, b HistoryGap) int {
		return cmp.Or(cmp.Compare(a.Source, b.Source), cmp.Compare(a.First, b.First), cmp.Compare(a.Reason, b.Reason))
	})
	return view, missing
}

func knownReceipt(received, cutoff time.Time) bool {
	return cutoff.IsZero() || !received.After(cutoff)
}

func projectHistoryObject(observations []*Observation, baseline string) (HistoryObject, []HistoryUncertainty) {
	head, valid := &Observation{}, &Observation{}
	var uncertain []HistoryUncertainty
	for index := 0; index < len(observations); {
		event := observations[index]
		next := index + 1
		for next < len(observations) && observations[next].Revision == event.Revision {
			next++
		}
		head = event
		switch {
		case next-index > 1:
			for _, competing := range observations[index:next] {
				uncertain = append(uncertain, HistoryUncertainty{Reason: "competing_revision", Event: competing.ID})
			}
		case event.Revision == 1 || event.ID == baseline:
			valid = event
		case valid.ID != event.Previous || valid.Revision+1 != event.Revision || event.OccurredAt.Before(valid.OccurredAt):
			uncertain = append(uncertain, HistoryUncertainty{Reason: "causal_parent_unavailable", Event: event.ID, Previous: event.Previous})
		default:
			valid = event
		}
		index = next
	}
	state := HistoryObject{ID: head.Object, Revision: head.Revision, State: "unknown"}
	if head.ID == valid.ID {
		state.State, state.Event = valid.State, valid.ID
	}
	return state, uncertain
}

func historyCoverage(name string, checkpoint, cutoff time.Time, source Source, positions []uint64) (HistoryCoverage, []HistoryGap) {
	coverage := HistoryCoverage{Source: source.ID}
	gaps := []HistoryGap{}
	for _, mark := range source.Watermarks {
		// A later business watermark can include positions whose existence
		// at the earlier checkpoint was never declared.
		if knownReceipt(mark.ReceivedAt, cutoff) && !mark.OccurredThrough.After(checkpoint) {
			coverage.Watermark = &mark
		}
	}
	if coverage.Watermark == nil {
		return coverage, append(gaps, HistoryGap{View: name, Source: source.ID, Reason: "no_watermark_at_checkpoint"})
	}
	coverage.CoversCheckpoint = coverage.Watermark.OccurredThrough.Equal(checkpoint)
	if !coverage.CoversCheckpoint {
		gaps = append(gaps, HistoryGap{View: name, Source: source.ID, Reason: "watermark_before_checkpoint"})
	}
	slices.Sort(positions)
	first, last := source.FirstSequence, coverage.Watermark.ThroughSequence
	for _, position := range positions {
		if position > last {
			break
		}
		if position > first {
			gaps = append(gaps, HistoryGap{View: name, Source: source.ID, Reason: "missing_source_range", First: first, Last: position - 1})
		}
		first = position + 1
	}
	if first <= last {
		gaps = append(gaps, HistoryGap{View: name, Source: source.ID, Reason: "missing_source_range", First: first, Last: last})
	}
	coverage.CoversCheckpoint = len(gaps) == 0
	return coverage, gaps
}
