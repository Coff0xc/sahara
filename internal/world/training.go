package world

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
)

// Training records only fictional vocational course participation. No real
// identity, student record, credential, qualification or grade is processed.
const (
	TrainingVersion                   = 1
	maxTrainingEnrollments            = 1024
	TrainingLearner        LedgerRole = "learner"
	TrainingRegistrar      LedgerRole = "registrar"
	TrainingInstructor     LedgerRole = "instructor"
	TrainingAssessor       LedgerRole = "assessor"
)

type TrainingStatus string

const (
	TrainingRequested          TrainingStatus = "requested"
	TrainingWaitlisted         TrainingStatus = "waitlisted"
	TrainingEnrolled           TrainingStatus = "enrolled"
	TrainingLearning           TrainingStatus = "learning"
	TrainingAwaitingAssessment TrainingStatus = "awaiting_assessment"
	TrainingCompleted          TrainingStatus = "completed"
	TrainingFailed             TrainingStatus = "failed"
	TrainingWithdrawn          TrainingStatus = "withdrawn"
	TrainingRejected           TrainingStatus = "rejected"
	TrainingExpired            TrainingStatus = "expired"
)

type TrainingAction string

const (
	TrainingRequest          TrainingAction = "request"
	TrainingApprove          TrainingAction = "approve"
	TrainingPromote          TrainingAction = "promote"
	TrainingDecline          TrainingAction = "decline"
	TrainingWithdraw         TrainingAction = "withdraw"
	TrainingStartLearning    TrainingAction = "start-learning"
	TrainingRecordProgress   TrainingAction = "record-progress"
	TrainingSubmitAssessment TrainingAction = "submit-assessment"
	TrainingAssess           TrainingAction = "assess"
	TrainingAdvance          TrainingAction = "advance-clock"
	TrainingRevoke           TrainingAction = "revoke-actor"
)

type TrainingModuleSpec struct {
	ID         string `json:"id"`
	MinMinutes int64  `json:"min_minutes"`
}

type TrainingCourseSpec struct {
	ID           string               `json:"id"`
	Capacity     int64                `json:"capacity"`
	Starts       int64                `json:"starts_unix_seconds"`
	Ends         int64                `json:"ends_unix_seconds"`
	InstructorID string               `json:"instructor_id"`
	AssessorID   string               `json:"assessor_id"`
	PassPercent  int64                `json:"pass_percent"`
	Modules      []TrainingModuleSpec `json:"modules"`
}

type TrainingSpec struct {
	Version int                  `json:"version"`
	WorldID string               `json:"world_id"`
	Site    string               `json:"site"`
	Clock   int64                `json:"clock_unix_seconds"`
	Courses []TrainingCourseSpec `json:"courses"`
	Actors  []LedgerActorSpec    `json:"actors"`
}

type TrainingCourse struct {
	TrainingCourseSpec
	ReservedSeats     int64 `json:"reserved_seats"`
	WaitlistedSeats   int64 `json:"waitlisted_seats"`
	CompletedLearners int64 `json:"completed_learners"`
	FailedLearners    int64 `json:"failed_learners"`
}

type TrainingProgress struct {
	ModuleID      string `json:"module_id"`
	InstructorID  string `json:"instructor_id"`
	CompletedAt   int64  `json:"completed_unix_seconds"`
	WorldRevision int64  `json:"world_revision"`
}

type TrainingAssessment struct {
	AssessorID    string `json:"assessor_id"`
	ScorePercent  int64  `json:"score_percent"`
	AssessedAt    int64  `json:"assessed_unix_seconds"`
	WorldRevision int64  `json:"world_revision"`
}

type TrainingEnrollment struct {
	ID                string              `json:"id"`
	LearnerID         string              `json:"learner_id"`
	CourseID          string              `json:"course_id"`
	RequestedAt       int64               `json:"requested_unix_seconds"`
	RequestedRevision int64               `json:"requested_revision"`
	ApprovedAt        int64               `json:"approved_unix_seconds,omitempty"`
	ApprovedRevision  int64               `json:"approved_revision,omitempty"`
	AdmittedAt        int64               `json:"admitted_unix_seconds,omitempty"`
	AdmittedRevision  int64               `json:"admitted_revision,omitempty"`
	StartedAt         int64               `json:"started_unix_seconds,omitempty"`
	StartedRevision   int64               `json:"started_revision,omitempty"`
	SubmittedAt       int64               `json:"submitted_unix_seconds,omitempty"`
	SubmittedRevision int64               `json:"submitted_revision,omitempty"`
	ClosedAt          int64               `json:"closed_unix_seconds,omitempty"`
	ClosedRevision    int64               `json:"closed_revision,omitempty"`
	Revision          int64               `json:"revision"`
	Status            TrainingStatus      `json:"status"`
	Progress          []TrainingProgress  `json:"progress"`
	Assessment        *TrainingAssessment `json:"assessment,omitempty"`
}

type TrainingState struct {
	Version     int                  `json:"version"`
	WorldID     string               `json:"world_id"`
	Site        string               `json:"site"`
	Clock       int64                `json:"clock_unix_seconds"`
	Revision    int64                `json:"revision"`
	Courses     []TrainingCourse     `json:"courses"`
	Actors      []LedgerActor        `json:"actors"`
	Enrollments []TrainingEnrollment `json:"enrollments"`
}

type TrainingCommand struct {
	ID                         string         `json:"id"`
	Action                     TrainingAction `json:"action"`
	ExpectedWorldRevision      int64          `json:"expected_world_revision"`
	EnrollmentID               string         `json:"enrollment_id,omitempty"`
	ExpectedEnrollmentRevision int64          `json:"expected_enrollment_revision,omitempty"`
	CourseID                   string         `json:"course_id,omitempty"`
	ModuleID                   string         `json:"module_id,omitempty"`
	ScorePercent               int64          `json:"score_percent,omitempty"`
	AdvanceTo                  int64          `json:"advance_to_unix_seconds,omitempty"`
	TargetActor                string         `json:"target_actor,omitempty"`
}

// Zero is a valid assessment score. Keep the command comparable for exact
// idempotency while emitting an explicit numeric zero only for assessment.
func (command TrainingCommand) MarshalJSON() ([]byte, error) {
	type wire TrainingCommand
	if command.Action != TrainingAssess {
		return json.Marshal(wire(command))
	}
	return json.Marshal(struct {
		wire
		ScorePercent int64 `json:"score_percent"`
	}{wire(command), command.ScorePercent})
}

func trainingRoles() []LedgerRole {
	return []LedgerRole{TrainingLearner, TrainingRegistrar, TrainingInstructor, TrainingAssessor, LedgerScheduler, LedgerAdmin, LedgerAuditor}
}

func terminalTraining(status TrainingStatus) bool {
	return slices.Contains([]TrainingStatus{TrainingCompleted, TrainingFailed, TrainingWithdrawn, TrainingRejected, TrainingExpired}, status)
}

func reservedTraining(status TrainingStatus) bool {
	return status == TrainingEnrolled || status == TrainingLearning || status == TrainingAwaitingAssessment
}

func initializeTraining(spec TrainingSpec) (TrainingSpec, TrainingState, error) {
	if spec.Version != TrainingVersion || !ledgerID(spec.WorldID, "world") || !validIdentifier(spec.Site, 32) || spec.Clock <= 0 || spec.Clock > maxLedgerClock ||
		len(spec.Courses) < 1 || len(spec.Courses) > 128 || len(spec.Actors) < 1 || len(spec.Actors) > 128 {
		return TrainingSpec{}, TrainingState{}, fmt.Errorf("%w: invalid training genesis", ErrLedgerRule)
	}
	spec.Courses, spec.Actors = slices.Clone(spec.Courses), slices.Clone(spec.Actors)
	slices.SortFunc(spec.Courses, func(a, b TrainingCourseSpec) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortFunc(spec.Actors, func(a, b LedgerActorSpec) int { return cmp.Compare(a.ID, b.ID) })
	state := TrainingState{Version: spec.Version, WorldID: spec.WorldID, Site: spec.Site, Clock: spec.Clock, Enrollments: []TrainingEnrollment{}}
	roles := map[LedgerRole]bool{}
	for i, actor := range spec.Actors {
		if !ledgerID(actor.ID, "actor") || !slices.Contains(trainingRoles(), actor.Role) || i > 0 && actor.ID == spec.Actors[i-1].ID {
			return TrainingSpec{}, TrainingState{}, fmt.Errorf("%w: invalid or duplicate training actor", ErrLedgerRule)
		}
		roles[actor.Role] = true
		state.Actors = append(state.Actors, LedgerActor{LedgerActorSpec: actor, Active: true})
	}
	for _, role := range trainingRoles() {
		if !roles[role] {
			return TrainingSpec{}, TrainingState{}, fmt.Errorf("%w: missing training role %s", ErrLedgerRule, role)
		}
	}
	for i, course := range spec.Courses {
		instructor, assessor := state.actorIndex(course.InstructorID), state.actorIndex(course.AssessorID)
		if !ledgerID(course.ID, "course") || i > 0 && course.ID == spec.Courses[i-1].ID || course.Capacity < 1 || course.Capacity > 128 ||
			course.Starts <= spec.Clock || course.Starts > spec.Clock+maxLedgerDue || course.Ends <= course.Starts || course.Ends > course.Starts+maxLedgerDue || course.Ends > maxLedgerClock ||
			instructor < 0 || assessor < 0 || state.Actors[instructor].Role != TrainingInstructor || state.Actors[assessor].Role != TrainingAssessor ||
			course.PassPercent < 1 || course.PassPercent > 100 || len(course.Modules) < 1 || len(course.Modules) > 32 {
			return TrainingSpec{}, TrainingState{}, fmt.Errorf("%w: invalid course capacity, dates or independent staff", ErrLedgerRule)
		}
		course.Modules = slices.Clone(course.Modules)
		seen := map[string]bool{}
		var minutes int64
		for _, module := range course.Modules {
			if !ledgerID(module.ID, "module") || seen[module.ID] || module.MinMinutes < 5 || module.MinMinutes > 240 {
				return TrainingSpec{}, TrainingState{}, fmt.Errorf("%w: invalid or duplicate curriculum module", ErrLedgerRule)
			}
			seen[module.ID] = true
			minutes += module.MinMinutes
		}
		if minutes*60 >= course.Ends-course.Starts {
			return TrainingSpec{}, TrainingState{}, fmt.Errorf("%w: course duration does not fit curriculum", ErrLedgerRule)
		}
		spec.Courses[i] = course
		state.Courses = append(state.Courses, TrainingCourse{TrainingCourseSpec: course})
	}
	return spec, state, nil
}

func (state TrainingState) actorIndex(id string) int {
	i, found := slices.BinarySearchFunc(state.Actors, id, func(actor LedgerActor, key string) int { return cmp.Compare(actor.ID, key) })
	if !found {
		return -1
	}
	return i
}

func (state TrainingState) courseIndex(id string) int {
	i, found := slices.BinarySearchFunc(state.Courses, id, func(course TrainingCourse, key string) int { return cmp.Compare(course.ID, key) })
	if !found {
		return -1
	}
	return i
}

func (state TrainingState) enrollmentIndex(id string) (int, bool) {
	return slices.BinarySearchFunc(state.Enrollments, id, func(enrollment TrainingEnrollment, key string) int { return cmp.Compare(enrollment.ID, key) })
}

func (state TrainingState) ledgerPosition() (string, int64, int64) {
	return state.WorldID, state.Revision, state.Clock
}

func (state TrainingState) ledgerActor(id string) (LedgerActor, bool) {
	if i := state.actorIndex(id); i >= 0 {
		return state.Actors[i], true
	}
	return LedgerActor{}, false
}

func (state TrainingState) ledgerActorIDs() []string {
	ids := make([]string, 0, len(state.Actors))
	for _, actor := range state.Actors {
		ids = append(ids, actor.ID)
	}
	return ids
}

func (command TrainingCommand) ledgerCommandID() string { return command.ID }

func (command TrainingCommand) validate() error {
	if !ledgerID(command.ID, "cmd") || command.ExpectedWorldRevision < 0 || command.ExpectedWorldRevision >= MaxLedgerEvents || command.ExpectedEnrollmentRevision < 0 {
		return ErrLedgerRule
	}
	allowed := TrainingCommand{ID: command.ID, Action: command.Action, ExpectedWorldRevision: command.ExpectedWorldRevision}
	switch command.Action {
	case TrainingRequest:
		if !ledgerID(command.EnrollmentID, "enrollment") || !ledgerID(command.CourseID, "course") {
			return ErrLedgerRule
		}
		allowed.EnrollmentID, allowed.CourseID = command.EnrollmentID, command.CourseID
	case TrainingAdvance:
		if command.AdvanceTo <= 0 {
			return ErrLedgerRule
		}
		allowed.AdvanceTo = command.AdvanceTo
	case TrainingRevoke:
		if !ledgerID(command.TargetActor, "actor") {
			return ErrLedgerRule
		}
		allowed.TargetActor = command.TargetActor
	default:
		if !ledgerID(command.EnrollmentID, "enrollment") || command.ExpectedEnrollmentRevision < 1 {
			return ErrLedgerRule
		}
		allowed.EnrollmentID, allowed.ExpectedEnrollmentRevision = command.EnrollmentID, command.ExpectedEnrollmentRevision
		switch command.Action {
		case TrainingApprove, TrainingPromote, TrainingDecline, TrainingWithdraw, TrainingStartLearning, TrainingSubmitAssessment:
		case TrainingRecordProgress:
			if !ledgerID(command.ModuleID, "module") {
				return ErrLedgerRule
			}
			allowed.ModuleID = command.ModuleID
		case TrainingAssess:
			if command.ScorePercent < 0 || command.ScorePercent > 100 {
				return ErrLedgerRule
			}
			allowed.ScorePercent = command.ScorePercent
		default:
			return ErrLedgerRule
		}
	}
	if command != allowed {
		return ErrLedgerRule
	}
	return nil
}

func reduceTraining(state TrainingState, actorID string, command TrainingCommand) (TrainingState, []string, error) {
	if err := command.validate(); err != nil {
		return TrainingState{}, nil, err
	}
	i := state.actorIndex(actorID)
	if i < 0 || !state.Actors[i].Active {
		return TrainingState{}, nil, ErrLedgerPermission
	}
	if state.Revision != command.ExpectedWorldRevision || state.Revision >= MaxLedgerEvents {
		return TrainingState{}, nil, ErrLedgerConflict
	}
	actor := state.Actors[i]
	if actor.Role == TrainingLearner && command.Action != TrainingRequest && command.Action != TrainingStartLearning && command.Action != TrainingSubmitAssessment && command.Action != TrainingWithdraw {
		return TrainingState{}, nil, ErrLedgerPermission
	}
	state.Courses, state.Actors, state.Enrollments = slices.Clone(state.Courses), slices.Clone(state.Actors), slices.Clone(state.Enrollments)
	for i := range state.Enrollments {
		state.Enrollments[i].Progress = slices.Clone(state.Enrollments[i].Progress)
	}
	state.Revision++
	changed := []string{}
	switch command.Action {
	case TrainingRequest:
		if actor.Role != TrainingLearner {
			return TrainingState{}, nil, ErrLedgerPermission
		}
		if err := state.requestTraining(actor.ID, command); err != nil {
			return TrainingState{}, nil, err
		}
		changed = append(changed, command.EnrollmentID)
	case TrainingAdvance:
		if actor.Role != LedgerScheduler {
			return TrainingState{}, nil, ErrLedgerPermission
		}
		if command.AdvanceTo <= state.Clock || command.AdvanceTo > maxLedgerClock {
			return TrainingState{}, nil, ErrLedgerRule
		}
		state.Clock = command.AdvanceTo
		for i := range state.Enrollments {
			e := &state.Enrollments[i]
			if terminalTraining(e.Status) {
				continue
			}
			course := &state.Courses[state.courseIndex(e.CourseID)]
			if state.Clock >= course.Ends || (e.Status == TrainingRequested || e.Status == TrainingWaitlisted) && state.Clock >= course.Starts {
				if state.setTrainingStatus(e, course, TrainingExpired) {
					changed = append(changed, course.ID)
				}
				e.Revision++
				changed = append(changed, e.ID)
			}
		}
	case TrainingRevoke:
		if actor.Role != LedgerAdmin || actor.ID == command.TargetActor {
			return TrainingState{}, nil, ErrLedgerPermission
		}
		i := state.actorIndex(command.TargetActor)
		if i < 0 || !state.Actors[i].Active {
			return TrainingState{}, nil, ErrLedgerRule
		}
		state.Actors[i].Active = false
		changed = append(changed, command.TargetActor)
		if state.Actors[i].Role == TrainingLearner {
			for i := range state.Enrollments {
				e := &state.Enrollments[i]
				if e.LearnerID == command.TargetActor && !terminalTraining(e.Status) {
					course := &state.Courses[state.courseIndex(e.CourseID)]
					if state.setTrainingStatus(e, course, TrainingWithdrawn) {
						changed = append(changed, course.ID)
					}
					e.Revision++
					changed = append(changed, e.ID)
				}
			}
		}
	default:
		i, found := state.enrollmentIndex(command.EnrollmentID)
		if actor.Role == TrainingLearner && (!found || state.Enrollments[i].LearnerID != actor.ID) {
			return TrainingState{}, nil, ErrLedgerPermission
		}
		if !found || state.Enrollments[i].Revision != command.ExpectedEnrollmentRevision {
			return TrainingState{}, nil, ErrLedgerConflict
		}
		e := &state.Enrollments[i]
		if terminalTraining(e.Status) {
			return TrainingState{}, nil, ErrLedgerRule
		}
		course := &state.Courses[state.courseIndex(e.CourseID)]
		courseChanged, err := state.transitionTraining(e, course, actor, command)
		if err != nil {
			return TrainingState{}, nil, err
		}
		e.Revision++
		changed = append(changed, e.ID)
		if courseChanged {
			changed = append(changed, course.ID)
		}
	}
	slices.Sort(changed)
	return state, slices.Compact(changed), nil
}

func (state *TrainingState) requestTraining(learner string, command TrainingCommand) error {
	i, exists := state.enrollmentIndex(command.EnrollmentID)
	if exists {
		return ErrLedgerConflict
	}
	c := state.courseIndex(command.CourseID)
	if c < 0 || len(state.Enrollments) >= maxTrainingEnrollments || state.Clock >= state.Courses[c].Starts {
		return ErrLedgerRule
	}
	for _, enrollment := range state.Enrollments {
		if enrollment.CourseID == command.CourseID && enrollment.LearnerID == learner && !terminalTraining(enrollment.Status) {
			return ErrLedgerConflict
		}
	}
	e := TrainingEnrollment{ID: command.EnrollmentID, LearnerID: learner, CourseID: command.CourseID, RequestedAt: state.Clock,
		RequestedRevision: state.Revision, Revision: 1, Status: TrainingRequested, Progress: []TrainingProgress{}}
	state.Enrollments = slices.Insert(state.Enrollments, i, e)
	return nil
}

func (state *TrainingState) setTrainingStatus(e *TrainingEnrollment, course *TrainingCourse, next TrainingStatus) bool {
	before := [4]int64{course.ReservedSeats, course.WaitlistedSeats, course.CompletedLearners, course.FailedLearners}
	if reservedTraining(e.Status) {
		course.ReservedSeats--
	}
	if e.Status == TrainingWaitlisted {
		course.WaitlistedSeats--
	}
	if reservedTraining(next) {
		course.ReservedSeats++
	}
	if next == TrainingWaitlisted {
		course.WaitlistedSeats++
	}
	if next == TrainingCompleted {
		course.CompletedLearners++
	}
	if next == TrainingFailed {
		course.FailedLearners++
	}
	e.Status = next
	if terminalTraining(next) {
		e.ClosedAt, e.ClosedRevision = state.Clock, state.Revision
	}
	return before != [4]int64{course.ReservedSeats, course.WaitlistedSeats, course.CompletedLearners, course.FailedLearners}
}

func (state *TrainingState) canAdmit(e *TrainingEnrollment, course *TrainingCourse) bool {
	return state.Clock < course.Starts && state.Actors[state.actorIndex(e.LearnerID)].Active &&
		state.Actors[state.actorIndex(course.InstructorID)].Active && state.Actors[state.actorIndex(course.AssessorID)].Active
}

func (state *TrainingState) transitionTraining(e *TrainingEnrollment, course *TrainingCourse, actor LedgerActor, cmd TrainingCommand) (bool, error) {
	switch cmd.Action {
	case TrainingApprove:
		if actor.Role != TrainingRegistrar {
			return false, ErrLedgerPermission
		}
		if e.Status != TrainingRequested || !state.canAdmit(e, course) {
			return false, ErrLedgerRule
		}
		e.ApprovedAt, e.ApprovedRevision = state.Clock, state.Revision
		if course.ReservedSeats == course.Capacity || course.WaitlistedSeats > 0 {
			return state.setTrainingStatus(e, course, TrainingWaitlisted), nil
		}
		e.AdmittedAt, e.AdmittedRevision = state.Clock, state.Revision
		return state.setTrainingStatus(e, course, TrainingEnrolled), nil
	case TrainingPromote:
		if actor.Role != TrainingRegistrar {
			return false, ErrLedgerPermission
		}
		if e.Status != TrainingWaitlisted || !state.canAdmit(e, course) || course.ReservedSeats >= course.Capacity {
			return false, ErrLedgerRule
		}
		for _, candidate := range state.Enrollments {
			if candidate.CourseID == course.ID && candidate.Status == TrainingWaitlisted && candidate.ApprovedRevision < e.ApprovedRevision {
				return false, ErrLedgerConflict
			}
		}
		e.AdmittedAt, e.AdmittedRevision = state.Clock, state.Revision
		return state.setTrainingStatus(e, course, TrainingEnrolled), nil
	case TrainingDecline:
		if actor.Role != TrainingRegistrar {
			return false, ErrLedgerPermission
		}
		if e.Status != TrainingRequested {
			return false, ErrLedgerRule
		}
		return state.setTrainingStatus(e, course, TrainingRejected), nil
	case TrainingWithdraw:
		if actor.Role != TrainingRegistrar && (actor.Role != TrainingLearner || actor.ID != e.LearnerID) {
			return false, ErrLedgerPermission
		}
		return state.setTrainingStatus(e, course, TrainingWithdrawn), nil
	case TrainingStartLearning:
		if actor.Role != TrainingLearner || actor.ID != e.LearnerID {
			return false, ErrLedgerPermission
		}
		if e.Status != TrainingEnrolled || state.Clock < course.Starts || state.Clock >= course.Ends {
			return false, ErrLedgerRule
		}
		e.StartedAt, e.StartedRevision = state.Clock, state.Revision
		return state.setTrainingStatus(e, course, TrainingLearning), nil
	case TrainingRecordProgress:
		if actor.Role != TrainingInstructor || actor.ID != course.InstructorID {
			return false, ErrLedgerPermission
		}
		if e.Status != TrainingLearning || state.Clock >= course.Ends || len(e.Progress) >= len(course.Modules) {
			return false, ErrLedgerRule
		}
		module := course.Modules[len(e.Progress)]
		previous := e.StartedAt
		if len(e.Progress) != 0 {
			previous = e.Progress[len(e.Progress)-1].CompletedAt
		}
		if cmd.ModuleID != module.ID || state.Clock < previous+module.MinMinutes*60 {
			return false, ErrLedgerRule
		}
		e.Progress = append(e.Progress, TrainingProgress{ModuleID: module.ID, InstructorID: actor.ID, CompletedAt: state.Clock, WorldRevision: state.Revision})
	case TrainingSubmitAssessment:
		if actor.Role != TrainingLearner || actor.ID != e.LearnerID {
			return false, ErrLedgerPermission
		}
		if e.Status != TrainingLearning || len(e.Progress) != len(course.Modules) || state.Clock >= course.Ends {
			return false, ErrLedgerRule
		}
		e.SubmittedAt, e.SubmittedRevision = state.Clock, state.Revision
		return state.setTrainingStatus(e, course, TrainingAwaitingAssessment), nil
	case TrainingAssess:
		if actor.Role != TrainingAssessor || actor.ID != course.AssessorID {
			return false, ErrLedgerPermission
		}
		if e.Status != TrainingAwaitingAssessment || state.Clock >= course.Ends {
			return false, ErrLedgerRule
		}
		e.Assessment = &TrainingAssessment{AssessorID: actor.ID, ScorePercent: cmd.ScorePercent, AssessedAt: state.Clock, WorldRevision: state.Revision}
		next := TrainingFailed
		if cmd.ScorePercent >= course.PassPercent {
			next = TrainingCompleted
		}
		return state.setTrainingStatus(e, course, next), nil
	default:
		return false, ErrLedgerRule
	}
	return false, nil
}
