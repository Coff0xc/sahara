package world

import (
	"cmp"
	"fmt"
	"slices"
)

// Rebuild actual seat and waiting-list aggregates, ordered admission and
// curriculum/assessment timelines independently of the transition counters.
func validateTrainingState(spec TrainingSpec, state TrainingState) error {
	normal, genesis, err := initializeTraining(spec)
	if err != nil || ledgerDigest(normal) != ledgerDigest(spec) || state.Version != spec.Version || state.WorldID != spec.WorldID || state.Site != spec.Site ||
		state.Clock < spec.Clock || state.Clock > maxLedgerClock || state.Revision < 0 || state.Revision > MaxLedgerEvents || len(state.Courses) != len(genesis.Courses) ||
		len(state.Actors) != len(genesis.Actors) || len(state.Enrollments) > maxTrainingEnrollments || state.Enrollments == nil {
		return trainingIntegrity("state does not match genesis")
	}
	for i, actor := range state.Actors {
		if actor.LedgerActorSpec != genesis.Actors[i].LedgerActorSpec {
			return trainingIntegrity("training actor identity changed")
		}
	}
	counts := make([][4]int64, len(state.Courses))
	for i, course := range state.Courses {
		if ledgerDigest(course.TrainingCourseSpec) != ledgerDigest(genesis.Courses[i].TrainingCourseSpec) {
			return trainingIntegrity("course or curriculum changed")
		}
	}
	queueEvents := make([]trainingQueueEvent, 0, len(state.Enrollments)*3)
	created := map[int64]bool{}
	for i, e := range state.Enrollments {
		courseIndex, learnerIndex := state.courseIndex(e.CourseID), state.actorIndex(e.LearnerID)
		if !ledgerID(e.ID, "enrollment") || i > 0 && state.Enrollments[i-1].ID >= e.ID || courseIndex < 0 || learnerIndex < 0 || state.Actors[learnerIndex].Role != TrainingLearner ||
			e.RequestedAt < spec.Clock || e.RequestedAt > state.Clock || e.RequestedRevision < 1 || e.RequestedRevision > state.Revision || created[e.RequestedRevision] ||
			e.Revision < 1 || e.Revision > state.Revision-e.RequestedRevision+1 || e.Progress == nil || !terminalTraining(e.Status) && !state.Actors[learnerIndex].Active {
			return trainingIntegrity("invalid enrollment identity, owner or revision")
		}
		created[e.RequestedRevision] = true
		course := state.Courses[courseIndex]
		if err := validateTrainingTimeline(state, course, e); err != nil {
			return err
		}
		if reservedTraining(e.Status) {
			counts[courseIndex][0]++
		}
		if e.Status == TrainingWaitlisted {
			counts[courseIndex][1]++
		}
		if e.Status == TrainingCompleted {
			counts[courseIndex][2]++
		}
		if e.Status == TrainingFailed {
			counts[courseIndex][3]++
		}
		if e.ApprovedRevision != 0 {
			queueEvents = append(queueEvents, trainingQueueEvent{courseIndex, e.ApprovedRevision, e, "approve"})
			if e.AdmittedRevision > e.ApprovedRevision {
				queueEvents = append(queueEvents, trainingQueueEvent{courseIndex, e.AdmittedRevision, e, "promote"})
			}
			if e.ClosedRevision > 0 {
				queueEvents = append(queueEvents, trainingQueueEvent{courseIndex, e.ClosedRevision, e, "release"})
			}
		}
	}
	for i, course := range state.Courses {
		if counts[i] != [4]int64{course.ReservedSeats, course.WaitlistedSeats, course.CompletedLearners, course.FailedLearners} || course.ReservedSeats > course.Capacity {
			return trainingIntegrity("course seat, queue or assessment counts do not reconcile")
		}
	}
	if err := validateTrainingParticipantHistory(state.Enrollments); err != nil {
		return err
	}
	return reconcileTrainingQueue(state.Courses, queueEvents)
}

func trainingIntegrity(message string) error {
	return fmt.Errorf("%w: %s", ErrLedgerIntegrity, message)
}

// A milestone is either absent in both fields or a new logical operation
// after (or in the same second as) the previous recorded milestone.
func trainingMilestone(at, revision, afterAt, afterRevision, maxClock, maxRevision int64) bool {
	if at == 0 || revision == 0 {
		return at == 0 && revision == 0
	}
	return at >= afterAt && at <= maxClock && revision > afterRevision && revision <= maxRevision
}

func validateTrainingTimeline(state TrainingState, course TrainingCourse, e TrainingEnrollment) error {
	if e.RequestedAt >= course.Starts || len(e.Progress) > len(course.Modules) {
		return trainingIntegrity("request or curriculum length invalid")
	}
	if !trainingMilestone(e.ApprovedAt, e.ApprovedRevision, e.RequestedAt, e.RequestedRevision, state.Clock, state.Revision) || e.ApprovedAt >= course.Starts {
		return trainingIntegrity("invalid enrollment approval")
	}
	if e.AdmittedRevision == e.ApprovedRevision {
		if e.AdmittedAt != e.ApprovedAt {
			return trainingIntegrity("same-transaction approval and seat admission disagree")
		}
	} else if e.ApprovedRevision == 0 || !trainingMilestone(e.AdmittedAt, e.AdmittedRevision, e.ApprovedAt, e.ApprovedRevision, state.Clock, state.Revision) || e.AdmittedAt >= course.Starts {
		return trainingIntegrity("invalid waitlist admission timeline")
	}
	if !trainingMilestone(e.StartedAt, e.StartedRevision, e.AdmittedAt, e.AdmittedRevision, state.Clock, state.Revision) ||
		e.StartedAt != 0 && (e.AdmittedRevision == 0 || e.StartedAt < course.Starts || e.StartedAt >= course.Ends) {
		return trainingIntegrity("invalid actual start of training")
	}
	previousAt, previousRevision := e.RequestedAt, e.RequestedRevision
	revision := int64(1)
	if e.ApprovedRevision > 0 {
		previousAt, previousRevision = e.ApprovedAt, e.ApprovedRevision
		revision++
	}
	if e.AdmittedRevision > e.ApprovedRevision {
		previousAt, previousRevision = e.AdmittedAt, e.AdmittedRevision
		revision++
	}
	if e.StartedRevision > 0 {
		previousAt, previousRevision = e.StartedAt, e.StartedRevision
		revision++
	}
	for i, progress := range e.Progress {
		module := course.Modules[i]
		if e.StartedAt == 0 || progress.ModuleID != module.ID || progress.InstructorID != course.InstructorID || progress.CompletedAt < previousAt+module.MinMinutes*60 ||
			progress.CompletedAt >= course.Ends || progress.CompletedAt > state.Clock || progress.WorldRevision <= previousRevision || progress.WorldRevision > state.Revision {
			return trainingIntegrity("module order, instructor or minimum logical duration differs")
		}
		previousAt, previousRevision = progress.CompletedAt, progress.WorldRevision
		revision++
	}
	if !trainingMilestone(e.SubmittedAt, e.SubmittedRevision, previousAt, previousRevision, state.Clock, state.Revision) || e.SubmittedAt != 0 &&
		(e.StartedRevision == 0 || len(e.Progress) != len(course.Modules) || e.SubmittedAt >= course.Ends) {
		return trainingIntegrity("assessment submission without completed curriculum")
	}
	if e.SubmittedRevision > 0 {
		previousAt, previousRevision = e.SubmittedAt, e.SubmittedRevision
		revision++
	}
	if terminalTraining(e.Status) {
		if e.ClosedRevision == 0 || !trainingMilestone(e.ClosedAt, e.ClosedRevision, previousAt, previousRevision, state.Clock, state.Revision) {
			return trainingIntegrity("invalid terminal enrollment record")
		}
		revision++
	} else if e.ClosedAt != 0 || e.ClosedRevision != 0 {
		return trainingIntegrity("open enrollment contains closure")
	}
	if e.Revision != revision {
		return trainingIntegrity("enrollment revision differs from its operation milestones")
	}
	if e.Assessment != nil {
		a := e.Assessment
		if e.SubmittedRevision == 0 || a.AssessorID != course.AssessorID || a.ScorePercent < 0 || a.ScorePercent > 100 || a.AssessedAt != e.ClosedAt || a.WorldRevision != e.ClosedRevision ||
			a.AssessedAt >= course.Ends || (a.ScorePercent >= course.PassPercent) != (e.Status == TrainingCompleted) || (e.Status != TrainingCompleted && e.Status != TrainingFailed) {
			return trainingIntegrity("invalid independent assessment outcome")
		}
	}
	approved, admitted, started, submitted, assessed := e.ApprovedRevision > 0, e.AdmittedRevision > 0, e.StartedRevision > 0, e.SubmittedRevision > 0, e.Assessment != nil
	switch e.Status {
	case TrainingRequested:
		if !approved && !admitted && !started && !submitted && !assessed && state.Clock < course.Starts {
			return nil
		}
	case TrainingWaitlisted:
		if approved && !admitted && !started && !submitted && !assessed && state.Clock < course.Starts {
			return nil
		}
	case TrainingEnrolled:
		if approved && admitted && !started && !submitted && !assessed && state.Clock < course.Ends {
			return nil
		}
	case TrainingLearning:
		if approved && admitted && started && !submitted && !assessed && state.Clock < course.Ends {
			return nil
		}
	case TrainingAwaitingAssessment:
		if approved && admitted && started && submitted && !assessed && state.Clock < course.Ends {
			return nil
		}
	case TrainingCompleted, TrainingFailed:
		if approved && admitted && started && submitted && assessed {
			return nil
		}
	case TrainingRejected:
		if !approved && !admitted && !started && !submitted && !assessed && e.ClosedAt < course.Starts {
			return nil
		}
	case TrainingWithdrawn:
		if !assessed && (admitted && e.ClosedAt < course.Ends || !admitted && e.ClosedAt < course.Starts) {
			return nil
		}
	case TrainingExpired:
		if !assessed && (admitted && e.ClosedAt >= course.Ends || !admitted && e.ClosedAt >= course.Starts) {
			return nil
		}
	}
	return trainingIntegrity("enrollment status and milestones disagree")
}

func validateTrainingParticipantHistory(enrollments []TrainingEnrollment) error {
	chronological := slices.Clone(enrollments)
	slices.SortFunc(chronological, func(a, b TrainingEnrollment) int { return cmp.Compare(a.RequestedRevision, b.RequestedRevision) })
	type participant struct{ learner, course string }
	last := map[participant]TrainingEnrollment{}
	for _, e := range chronological {
		key := participant{e.LearnerID, e.CourseID}
		if previous, found := last[key]; found && (!terminalTraining(previous.Status) || previous.ClosedRevision >= e.RequestedRevision || previous.ClosedAt > e.RequestedAt) {
			return trainingIntegrity("learner had overlapping enrollment in the same course")
		}
		last[key] = e
	}
	return nil
}

type trainingQueueEvent struct {
	course     int
	revision   int64
	enrollment TrainingEnrollment
	action     string
}

func reconcileTrainingQueue(courses []TrainingCourse, events []trainingQueueEvent) error {
	slices.SortFunc(events, func(a, b trainingQueueEvent) int {
		if n := cmp.Compare(a.revision, b.revision); n != 0 {
			return n
		}
		if n := cmp.Compare(a.action, b.action); n != 0 {
			return n
		}
		return cmp.Compare(a.enrollment.ID, b.enrollment.ID)
	})
	reserved := make([]map[string]bool, len(courses))
	waiting := make([][]string, len(courses))
	for i := range reserved {
		reserved[i] = map[string]bool{}
	}
	var previous *trainingQueueEvent
	for _, event := range events {
		if previous != nil && previous.revision == event.revision && (previous.action != "release" || event.action != "release") {
			return trainingIntegrity("multiple incompatible admission operations in one revision")
		}
		prior := event
		previous = &prior
		i, id := event.course, event.enrollment.ID
		switch event.action {
		case "approve":
			immediate := event.enrollment.AdmittedRevision == event.revision
			expectedImmediate := int64(len(reserved[i])) < courses[i].Capacity && len(waiting[i]) == 0
			if immediate != expectedImmediate {
				return trainingIntegrity("admission did not respect available seats and queue")
			}
			if immediate {
				reserved[i][id] = true
			} else {
				waiting[i] = append(waiting[i], id)
			}
		case "promote":
			if len(waiting[i]) == 0 || waiting[i][0] != id || int64(len(reserved[i])) >= courses[i].Capacity {
				return trainingIntegrity("promotion skipped earliest waiting learner or exceeded capacity")
			}
			waiting[i] = waiting[i][1:]
			reserved[i][id] = true
		case "release":
			if reserved[i][id] {
				delete(reserved[i], id)
			} else if index := slices.Index(waiting[i], id); index >= 0 {
				waiting[i] = slices.Delete(waiting[i], index, index+1)
			} else {
				return trainingIntegrity("released seat or queue entry had no admission authority")
			}
		}
	}
	for i, course := range courses {
		if int64(len(reserved[i])) != course.ReservedSeats || int64(len(waiting[i])) != course.WaitlistedSeats {
			return trainingIntegrity("reconstructed admissions do not match current course capacity")
		}
	}
	return nil
}
