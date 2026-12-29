package defenselab

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/workflow"
)

type CaseHistoryReference struct {
	CaseID             string                           `json:"case_id"`
	SnapshotSHA256     string                           `json:"case_snapshot_sha256"`
	SelectedEvent      string                           `json:"selected_event_id"`
	ScenarioVersion    string                           `json:"scenario_version"`
	Generation         int                              `json:"deployment_generation"`
	InventorySHA256    string                           `json:"inventory_sha256"`
	Operations         map[string]CaseOperationEvidence `json:"operation_evidence"`
	BusinessCheckpoint *casework.BusinessCheckpoint     `json:"business_checkpoint,omitempty"`
}

type CaseOperationEvidence struct {
	Action   string `json:"action"`
	Outcome  string `json:"outcome"`
	OffsetMS int64  `json:"offset_ms"`
	Asset    string `json:"asset"`
	Session  string `json:"session_id,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	Sequence int    `json:"session_sequence,omitempty"`
}

// ReplayVerifiedCase uses only observed business facts from the selected
// deployment. Its caller must verify the bundle with the trusted site key.
func ReplayVerifiedCase(bundle casework.Bundle, selected string) (HistoryReport, error) {
	if !bundle.HasBusinessProofs() {
		return HistoryReport{}, errors.New("verified case carries no inventory-backed business evidence")
	}
	if selected == "" {
		selected = bundle.Snapshot.Case.Anchor
	}
	index := slices.IndexFunc(bundle.Snapshot.Facts, func(fact casework.Fact) bool {
		return fact.ID == selected && fact.Business != nil
	})
	if index < 0 {
		return HistoryReport{}, errors.New("selected case event has no retained business view")
	}
	chosen := bundle.Snapshot.Facts[index]
	basis := chosen.Business
	world, _, ok := strings.Cut(chosen.ScenarioVersion, "@")
	if !ok || !historyID.MatchString(world) {
		return HistoryReport{}, errors.New("selected case event has no scoped scenario revision")
	}
	input := HistoryInput{
		Tenant: basis.Site, World: world,
		Checkpoint: time.UnixMilli(basis.SnapshotMS), AsKnownAt: time.UnixMilli(chosen.Received),
		Observations: []Observation{},
	}
	source := Source{ID: "retained-business-view", FirstSequence: 1, Watermarks: []Watermark{}}
	var checkpoint *casework.BusinessCheckpoint
	var baseline string
	if candidate := casework.CheckpointCandidates(bundle.Snapshot.Facts)[chosen.BusinessScope()]; candidate.Business != nil {
		for _, item := range bundle.Snapshot.Checkpoints {
			if item.Event == candidate.ID {
				checkpoint = &item
				baseline = candidate.Business.SourceEvent
				source.FirstSequence = uint64(candidate.Business.Revision)
				break
			}
		}
	}
	facts := slices.Clone(bundle.Snapshot.Facts)
	slices.SortFunc(facts, func(a, b casework.Fact) int {
		return cmp.Or(cmp.Compare(a.Received, b.Received), cmp.Compare(a.ID, b.ID))
	})
	var last Watermark
	observed := map[string]Observation{}
	rawStates := map[string]string{}
	operations := map[string]CaseOperationEvidence{}
	for _, fact := range facts {
		proof := fact.Business
		if proof == nil || fact.ScenarioVersion != chosen.ScenarioVersion || proof.Site != basis.Site || proof.Asset != basis.Asset ||
			proof.Generation != basis.Generation || proof.InventorySHA256 != basis.InventorySHA256 {
			continue
		}
		if fact.Received >= chosen.Received {
			if op, ok := caseOperation(fact, fact.Received-basis.SnapshotMS); ok {
				operations[fact.ID] = op
			}
		}
		event := Observation{
			ID: proof.SourceEvent, Source: source.ID, Sequence: uint64(proof.Revision), Revision: uint64(proof.Revision),
			Object: proof.Asset, Previous: proof.PreviousRevision, State: projectedCaseState(proof.State),
			OccurredAt: time.UnixMilli(proof.EffectiveMS).UTC(), ReceivedAt: time.UnixMilli(fact.Received).UTC(),
		}
		if first, exists := observed[event.ID]; exists {
			event.ReceivedAt = first.ReceivedAt
			if event != first || rawStates[event.ID] != proof.State {
				return HistoryReport{}, errors.New("inconsistent business observation for the same source event")
			}
		} else {
			observed[event.ID] = event
			rawStates[event.ID] = proof.State
			input.Observations = append(input.Observations, event)
		}
		// A live HTTP receipt can arrive before an SSH view whose snapshot
		// intentionally trails it. Do not let a watermark beyond this cut
		// displace the selected snapshot. Keep facts for conflict checks.
		if proof.SnapshotMS > basis.SnapshotMS {
			continue
		}
		mark := Watermark{OccurredThrough: time.UnixMilli(proof.SnapshotMS).UTC(),
			ReceivedAt: time.UnixMilli(fact.Received).UTC(), ThroughSequence: event.Sequence}
		if !mark.OccurredThrough.Before(last.OccurredThrough) && mark.ThroughSequence >= last.ThroughSequence {
			source.Watermarks = append(source.Watermarks, mark)
			last = mark
		}
	}
	input.Sources = []Source{source}
	report, err := replayHistory(input, baseline)
	if err != nil {
		return HistoryReport{}, err
	}
	report.SignedCase = &CaseHistoryReference{
		CaseID: bundle.Snapshot.Case.ID, SnapshotSHA256: bundle.Digest, SelectedEvent: chosen.ID,
		ScenarioVersion: chosen.ScenarioVersion, Generation: basis.Generation, InventorySHA256: basis.InventorySHA256, Operations: operations,
		BusinessCheckpoint: checkpoint,
	}
	return report, nil
}

func projectedCaseState(state string) string {
	switch state {
	case "reapproved":
		return "approved"
	case "expired":
		return "held"
	default:
		return state
	}
}

func IsControlRead(fact casework.Fact) bool {
	if fact.Business == nil {
		return false
	}
	op, ok := caseOperation(fact, 0)
	return ok && op.Action == "read" && op.Outcome == "allowed"
}

func caseOperation(fact casework.Fact, offset int64) (CaseOperationEvidence, bool) {
	base := CaseOperationEvidence{OffsetMS: offset, Asset: fact.Business.Asset, Session: fact.Session, Protocol: fact.Protocol, Sequence: fact.Sequence}
	if fact.Action == job.Preview && fact.Protocol == "ssh" && fact.Business.ReplyStatus == 200 &&
		slices.Contains(fact.Stages, workflow.Use) && slices.Contains(fact.Stages, workflow.Selection) {
		base.Action, base.Outcome = "review", "reviewed"
		return base, true
	}
	switch fact.Action {
	case job.Open, job.List, job.Preview, job.Receipt:
		if fact.Business.ReplyStatus == 200 {
			base.Action, base.Outcome = "read", "allowed"
			return base, true
		}
	case job.Submit:
		if fact.Business.ReplyStatus == 403 && fact.Decision == "validated_write_denied" {
			base.Action, base.Outcome = "advance", "denied"
			return base, true
		}
	}
	return CaseOperationEvidence{}, false
}

func (proof CaseHistoryReference) supports(op Operation, principal Principal) bool {
	fact, present := proof.Operations[op.Evidence]
	if !present || op.Object != fact.Asset || op.Action != fact.Action ||
		op.Observed != fact.Outcome || op.AtMS != fact.OffsetMS {
		return false
	}
	if (principal.Kind == "terminal") != (fact.Protocol == "ssh") {
		return false
	}
	return principal.Session == "" || principal.Session == fact.Session
}
