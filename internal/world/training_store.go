package world

import "context"

const trainingDatabase = "training-ledger.db"
const trainingApplicationID = 0x5348544c // SHTL

type TrainingEvent struct {
	WorldID        string          `json:"world_id"`
	Sequence       int64           `json:"sequence"`
	Actor          string          `json:"actor"`
	Role           LedgerRole      `json:"role"`
	Command        TrainingCommand `json:"command"`
	EffectiveAt    int64           `json:"effective_at_unix_seconds"`
	ObservedAt     int64           `json:"observed_at_unix_nanoseconds"`
	ChangedObjects []string        `json:"changed_objects"`
	BeforeSHA256   string          `json:"before_sha256"`
	AfterSHA256    string          `json:"after_sha256"`
	PreviousSHA256 string          `json:"previous_sha256"`
	SHA256         string          `json:"sha256"`
}

func (event TrainingEvent) digest() string { event.SHA256 = ""; return ledgerDigest(event) }

func trainingEvent(r domainReceipt[TrainingCommand]) TrainingEvent {
	return TrainingEvent{WorldID: r.WorldID, Sequence: r.Sequence, Actor: r.Actor, Role: r.Role, Command: r.Command,
		EffectiveAt: r.EffectiveAt, ObservedAt: r.ObservedAt, ChangedObjects: r.Changed, BeforeSHA256: r.BeforeSHA256,
		AfterSHA256: r.AfterSHA256, PreviousSHA256: r.PreviousSHA256, SHA256: r.SHA256}
}

func (event TrainingEvent) ledgerReceipt() domainReceipt[TrainingCommand] {
	return domainReceipt[TrainingCommand]{WorldID: event.WorldID, Sequence: event.Sequence, Actor: event.Actor, Role: event.Role, Command: event.Command,
		EffectiveAt: event.EffectiveAt, ObservedAt: event.ObservedAt, Changed: event.ChangedObjects, BeforeSHA256: event.BeforeSHA256,
		AfterSHA256: event.AfterSHA256, PreviousSHA256: event.PreviousSHA256, SHA256: event.SHA256}
}

type TrainingPreview struct {
	WorldID        string          `json:"world_id"`
	Actor          string          `json:"actor"`
	Role           LedgerRole      `json:"role"`
	Command        TrainingCommand `json:"command"`
	BeforeSHA256   string          `json:"before_sha256"`
	AfterSHA256    string          `json:"after_sha256"`
	ChangedObjects []string        `json:"changed_objects"`
	NextState      TrainingState   `json:"next_state"`
}

type TrainingLedger struct {
	*domainLedger[TrainingSpec, TrainingState, TrainingCommand, TrainingEvent]
}

var trainingDomain = domainLedgerSpec[TrainingSpec, TrainingState, TrainingCommand, TrainingEvent]{
	filename: trainingDatabase, applicationID: trainingApplicationID, version: TrainingVersion,
	initialize: initializeTraining, validate: validateTrainingState, reduce: reduceTraining, event: trainingEvent,
}

func CreateTraining(ctx context.Context, dir string, spec TrainingSpec, tokens map[string]string) (*TrainingLedger, error) {
	ledger, err := createDomainLedger(ctx, dir, spec, tokens, trainingDomain)
	if err != nil {
		return nil, err
	}
	return &TrainingLedger{ledger}, nil
}

func OpenTraining(ctx context.Context, dir string) (*TrainingLedger, error) {
	ledger, err := openDomainLedger(ctx, dir, trainingDomain)
	if err != nil {
		return nil, err
	}
	return &TrainingLedger{ledger}, nil
}

// Learners can read public course requirements, capacity and only their own
// fictional progress and assessment. Privileged audit and operational roles
// retain the complete synthetic authority. Receipt hashes still bind that
// full authority even if the next-state document is a learner projection.
func trainingLearnerView(state TrainingState, learner string) TrainingState {
	actor := state.Actors[state.actorIndex(learner)]
	visible := []TrainingEnrollment{}
	for _, e := range state.Enrollments {
		if e.LearnerID == learner {
			visible = append(visible, e)
		}
	}
	// Do not disclose small-cohort assessment aggregates to other learners.
	// Seat availability and waitlist totals are public registration facts.
	courses := make([]TrainingCourse, len(state.Courses))
	copy(courses, state.Courses)
	for i := range courses {
		courses[i].CompletedLearners, courses[i].FailedLearners = 0, 0
	}
	state.Courses = courses
	state.Actors, state.Enrollments = []LedgerActor{actor}, visible
	return state
}

func (ledger *TrainingLedger) Snapshot(ctx context.Context, cred LedgerCredential) (TrainingState, error) {
	state, err := ledger.domainLedger.Snapshot(ctx, cred)
	if err != nil {
		return TrainingState{}, err
	}
	actor, found := state.ledgerActor(cred.Actor)
	if !found {
		return TrainingState{}, ErrLedgerPermission
	}
	if actor.Role == TrainingLearner {
		state = trainingLearnerView(state, actor.ID)
	}
	return state, nil
}

func (ledger *TrainingLedger) Preview(ctx context.Context, cred LedgerCredential, cmd TrainingCommand) (TrainingPreview, error) {
	p, err := ledger.preview(ctx, cred, cmd)
	if err != nil {
		return TrainingPreview{}, err
	}
	if p.Role == TrainingLearner {
		p.NextState = trainingLearnerView(p.NextState, p.Actor)
	}
	return TrainingPreview{WorldID: p.WorldID, Actor: p.Actor, Role: p.Role, Command: p.Command,
		BeforeSHA256: p.BeforeSHA256, AfterSHA256: p.AfterSHA256, ChangedObjects: p.Changed, NextState: p.NextState}, nil
}
