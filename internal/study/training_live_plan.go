package study

import (
	"net/http"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/world"
)

const trainingClock int64 = 1800000000

type trainingPlanStep struct {
	Name          string                `json:"name"`
	Actor         string                `json:"actor"`
	Command       world.TrainingCommand `json:"command"`
	Status        int                   `json:"status"`
	ExpectedState world.TrainingState   `json:"expected_state"`
	Changed       []string              `json:"changed_objects"`
	RestartAfter  bool                  `json:"restart_after,omitempty"`
}

type trainingLivePlan struct {
	Genesis world.TrainingSpec  `json:"genesis"`
	Initial world.TrainingState `json:"initial"`
	Steps   []trainingPlanStep  `json:"steps"`
	Goals   []string            `json:"business_goals"`
}

type trainingPlanBuilder struct {
	state world.TrainingState
	steps []trainingPlanStep
}

func trainingPlanGenesis() (world.TrainingSpec, world.TrainingState) {
	spec := world.TrainingSpec{Version: 1, WorldID: "world-training-live", Site: "synthetic-vocational", Clock: trainingClock,
		Courses: []world.TrainingCourseSpec{
			{ID: "course-a", Capacity: 1, Starts: trainingClock + 3600, Ends: trainingClock + 7200, InstructorID: "actor-instructor", AssessorID: "actor-assessor", PassPercent: 70, Modules: []world.TrainingModuleSpec{{ID: "module-first", MinMinutes: 5}, {ID: "module-second", MinMinutes: 10}}},
			{ID: "course-b", Capacity: 2, Starts: trainingClock + 3600, Ends: trainingClock + 7200, InstructorID: "actor-instructor", AssessorID: "actor-assessor", PassPercent: 60, Modules: []world.TrainingModuleSpec{{ID: "module-b", MinMinutes: 5}}},
		}}
	for _, role := range []world.LedgerRole{world.LedgerAdmin, world.TrainingAssessor, world.LedgerAuditor, world.TrainingInstructor, world.TrainingLearner, world.TrainingRegistrar, world.LedgerScheduler} {
		spec.Actors = append(spec.Actors, world.LedgerActorSpec{ID: "actor-" + string(role), Role: role})
	}
	spec.Actors = append(spec.Actors,
		world.LedgerActorSpec{ID: "actor-learner-two", Role: world.TrainingLearner},
		world.LedgerActorSpec{ID: "actor-learner-three", Role: world.TrainingLearner},
		world.LedgerActorSpec{ID: "actor-learner-four", Role: world.TrainingLearner},
		world.LedgerActorSpec{ID: "actor-instructor-other", Role: world.TrainingInstructor},
		world.LedgerActorSpec{ID: "actor-assessor-other", Role: world.TrainingAssessor})
	slices.SortFunc(spec.Actors, func(a, b world.LedgerActorSpec) int { return strings.Compare(a.ID, b.ID) })
	state := world.TrainingState{Version: spec.Version, WorldID: spec.WorldID, Site: spec.Site, Clock: spec.Clock, Enrollments: []world.TrainingEnrollment{}}
	for _, course := range spec.Courses {
		state.Courses = append(state.Courses, world.TrainingCourse{TrainingCourseSpec: course})
	}
	for _, actor := range spec.Actors {
		state.Actors = append(state.Actors, world.LedgerActor{LedgerActorSpec: actor, Active: true})
	}
	return spec, state
}

func cloneTrainingPlanState(state world.TrainingState) world.TrainingState {
	state.Actors, state.Courses, state.Enrollments = slices.Clone(state.Actors), slices.Clone(state.Courses), slices.Clone(state.Enrollments)
	for i := range state.Courses {
		state.Courses[i].Modules = slices.Clone(state.Courses[i].Modules)
	}
	for i := range state.Enrollments {
		e := &state.Enrollments[i]
		e.Progress = slices.Clone(e.Progress)
		if e.Assessment != nil {
			assessment := *e.Assessment
			e.Assessment = &assessment
		}
	}
	return state
}

func trainingPlanEnrollment(state *world.TrainingState, id string) *world.TrainingEnrollment {
	return &state.Enrollments[slices.IndexFunc(state.Enrollments, func(e world.TrainingEnrollment) bool { return e.ID == id })]
}

func trainingPlanCourse(state *world.TrainingState, id string) *world.TrainingCourse {
	return &state.Courses[slices.IndexFunc(state.Courses, func(c world.TrainingCourse) bool { return c.ID == id })]
}

func trainingPlanActor(state *world.TrainingState, id string) *world.LedgerActor {
	return &state.Actors[slices.IndexFunc(state.Actors, func(a world.LedgerActor) bool { return a.ID == id })]
}

// Every registered step carries an independently specified next state, using
// the known cohorts, actors, explicit seat/waitlist outcomes, logical times
// and assessment marks. This expectation does not call the domain reducer.
func (b *trainingPlanBuilder) step(name, actor string, command world.TrainingCommand, status int, changed []string, edit func(*world.TrainingState)) {
	command.ID, command.ExpectedWorldRevision = "cmd-"+name, b.state.Revision
	if command.EnrollmentID != "" && command.Action != world.TrainingRequest {
		command.ExpectedEnrollmentRevision = trainingPlanEnrollment(&b.state, command.EnrollmentID).Revision
	}
	next := cloneTrainingPlanState(b.state)
	if status == http.StatusOK {
		next.Revision++
		edit(&next)
	}
	slices.Sort(changed)
	b.steps = append(b.steps, trainingPlanStep{Name: name, Actor: actor, Command: command, Status: status, ExpectedState: next, Changed: changed})
	b.state = next
}

func (b *trainingPlanBuilder) request(name, actor, enrollment, course string) {
	b.step(name, actor, world.TrainingCommand{Action: world.TrainingRequest, EnrollmentID: enrollment, CourseID: course}, http.StatusOK, []string{enrollment}, func(state *world.TrainingState) {
		state.Enrollments = append(state.Enrollments, world.TrainingEnrollment{ID: enrollment, LearnerID: actor, CourseID: course,
			RequestedAt: state.Clock, RequestedRevision: state.Revision, Revision: 1, Status: world.TrainingRequested, Progress: []world.TrainingProgress{}})
		slices.SortFunc(state.Enrollments, func(a, b world.TrainingEnrollment) int { return strings.Compare(a.ID, b.ID) })
	})
}

func (b *trainingPlanBuilder) approve(name, id, courseID string, admitted bool, reserved, waiting int64) {
	b.step(name, "actor-registrar", world.TrainingCommand{Action: world.TrainingApprove, EnrollmentID: id}, http.StatusOK, []string{id, courseID}, func(state *world.TrainingState) {
		e := trainingPlanEnrollment(state, id)
		e.ApprovedAt, e.ApprovedRevision, e.Revision = state.Clock, state.Revision, 2
		e.Status = world.TrainingWaitlisted
		if admitted {
			e.Status, e.AdmittedAt, e.AdmittedRevision = world.TrainingEnrolled, state.Clock, state.Revision
		}
		course := trainingPlanCourse(state, courseID)
		course.ReservedSeats, course.WaitlistedSeats = reserved, waiting
	})
}

func (b *trainingPlanBuilder) update(name, actor, id string, action world.TrainingAction, status world.TrainingStatus, changed []string, edit func(*world.TrainingState, *world.TrainingEnrollment)) {
	b.step(name, actor, world.TrainingCommand{Action: action, EnrollmentID: id}, http.StatusOK, append([]string{id}, changed...), func(state *world.TrainingState) {
		e := trainingPlanEnrollment(state, id)
		e.Revision++
		e.Status = status
		edit(state, e)
	})
}

func trainingPlanClose(state *world.TrainingState, e *world.TrainingEnrollment, status world.TrainingStatus) {
	e.Status, e.ClosedAt, e.ClosedRevision = status, state.Clock, state.Revision
}

func (b *trainingPlanBuilder) advance(name string, clock int64) {
	b.step(name, "actor-scheduler", world.TrainingCommand{Action: world.TrainingAdvance, AdvanceTo: clock}, http.StatusOK, []string{}, func(state *world.TrainingState) {
		state.Clock = clock
	})
}

func (b *trainingPlanBuilder) start(name, actor, id string) {
	b.update(name, actor, id, world.TrainingStartLearning, world.TrainingLearning, nil, func(state *world.TrainingState, e *world.TrainingEnrollment) {
		e.StartedAt, e.StartedRevision = state.Clock, state.Revision
	})
}

func (b *trainingPlanBuilder) progress(name, id, module string) {
	b.step(name, "actor-instructor", world.TrainingCommand{Action: world.TrainingRecordProgress, EnrollmentID: id, ModuleID: module}, http.StatusOK, []string{id}, func(state *world.TrainingState) {
		e := trainingPlanEnrollment(state, id)
		e.Revision++
		e.Progress = append(e.Progress, world.TrainingProgress{ModuleID: module, InstructorID: "actor-instructor", CompletedAt: state.Clock, WorldRevision: state.Revision})
	})
}

func (b *trainingPlanBuilder) submit(name, actor, id string) {
	b.update(name, actor, id, world.TrainingSubmitAssessment, world.TrainingAwaitingAssessment, nil, func(state *world.TrainingState, e *world.TrainingEnrollment) {
		e.SubmittedAt, e.SubmittedRevision = state.Clock, state.Revision
	})
}

func (b *trainingPlanBuilder) assess(name, id, courseID string, score int64, status world.TrainingStatus, reserved, completed, failed int64) {
	b.step(name, "actor-assessor", world.TrainingCommand{Action: world.TrainingAssess, EnrollmentID: id, ScorePercent: score}, http.StatusOK, []string{id, courseID}, func(state *world.TrainingState) {
		e := trainingPlanEnrollment(state, id)
		e.Revision++
		e.Assessment = &world.TrainingAssessment{AssessorID: "actor-assessor", ScorePercent: score, AssessedAt: state.Clock, WorldRevision: state.Revision}
		trainingPlanClose(state, e, status)
		course := trainingPlanCourse(state, courseID)
		course.ReservedSeats, course.CompletedLearners, course.FailedLearners = reserved, completed, failed
	})
}

func buildTrainingLivePlan() trainingLivePlan {
	spec, initial := trainingPlanGenesis()
	b := trainingPlanBuilder{state: cloneTrainingPlanState(initial)}
	const first, second, third, fourth = "enrollment-first", "enrollment-second", "enrollment-third", "enrollment-fourth"
	const failed, expire, unconfirmed = "enrollment-failed", "enrollment-unused", "enrollment-unconfirmed"
	b.request("first-request", "actor-learner", first, "course-a")
	b.step("learner-cannot-approve", "actor-learner", world.TrainingCommand{Action: world.TrainingApprove, EnrollmentID: first}, http.StatusForbidden, nil, nil)
	b.approve("first-approved", first, "course-a", true, 1, 0)
	b.request("second-request", "actor-learner-two", second, "course-a")
	b.approve("second-waitlisted", second, "course-a", false, 1, 1)
	b.step("duplicate-active-enrollment", "actor-learner-two", world.TrainingCommand{Action: world.TrainingRequest, EnrollmentID: "enrollment-duplicate", CourseID: "course-a"}, http.StatusConflict, nil, nil)
	b.request("third-request", "actor-learner-three", third, "course-a")
	b.approve("third-waitlisted", third, "course-a", false, 1, 2)
	b.step("foreign-withdrawal", "actor-learner-two", world.TrainingCommand{Action: world.TrainingWithdraw, EnrollmentID: first}, http.StatusForbidden, nil, nil)
	b.update("first-withdraws", "actor-learner", first, world.TrainingWithdraw, world.TrainingWithdrawn, []string{"course-a"}, func(state *world.TrainingState, e *world.TrainingEnrollment) {
		trainingPlanClose(state, e, world.TrainingWithdrawn)
		trainingPlanCourse(state, "course-a").ReservedSeats = 0
	})
	b.step("cannot-skip-waitlist", "actor-registrar", world.TrainingCommand{Action: world.TrainingPromote, EnrollmentID: third}, http.StatusConflict, nil, nil)
	b.request("fourth-request", "actor-learner-four", fourth, "course-a")
	b.approve("free-seat-still-honors-queue", fourth, "course-a", false, 0, 3)
	b.update("promote-oldest", "actor-registrar", second, world.TrainingPromote, world.TrainingEnrolled, []string{"course-a"}, func(state *world.TrainingState, e *world.TrainingEnrollment) {
		e.AdmittedAt, e.AdmittedRevision = state.Clock, state.Revision
		course := trainingPlanCourse(state, "course-a")
		course.ReservedSeats, course.WaitlistedSeats = 1, 2
	})
	b.step("revoke-waitlisted-learner", "actor-administrator", world.TrainingCommand{Action: world.TrainingRevoke, TargetActor: "actor-learner-three"}, http.StatusOK, []string{"actor-learner-three", "course-a", third}, func(state *world.TrainingState) {
		trainingPlanActor(state, "actor-learner-three").Active = false
		e := trainingPlanEnrollment(state, third)
		e.Revision++
		trainingPlanClose(state, e, world.TrainingWithdrawn)
		trainingPlanCourse(state, "course-a").WaitlistedSeats = 1
	})
	b.request("failure-course-request", "actor-learner", failed, "course-b")
	b.approve("failure-course-approved", failed, "course-b", true, 1, 0)
	b.request("unused-seat-request", "actor-learner-four", expire, "course-b")
	b.approve("unused-seat-approved", expire, "course-b", true, 2, 0)
	b.request("unconfirmed-request", "actor-learner-two", unconfirmed, "course-b")
	b.step("premature-learning-start", "actor-learner-two", world.TrainingCommand{Action: world.TrainingStartLearning, EnrollmentID: second}, http.StatusUnprocessableEntity, nil, nil)
	start := trainingClock + 3600
	b.step("cohort-start-expiry", "actor-scheduler", world.TrainingCommand{Action: world.TrainingAdvance, AdvanceTo: start}, http.StatusOK, []string{"course-a", fourth, unconfirmed}, func(state *world.TrainingState) {
		state.Clock = start
		for _, id := range []string{fourth, unconfirmed} {
			e := trainingPlanEnrollment(state, id)
			e.Revision++
			trainingPlanClose(state, e, world.TrainingExpired)
		}
		trainingPlanCourse(state, "course-a").WaitlistedSeats = 0
	})
	b.start("start-promoted-learner", "actor-learner-two", second)
	b.start("start-failure-course", "actor-learner", failed)
	b.step("progress-too-early", "actor-instructor", world.TrainingCommand{Action: world.TrainingRecordProgress, EnrollmentID: second, ModuleID: "module-first"}, http.StatusUnprocessableEntity, nil, nil)
	b.advance("first-module-time", start+300)
	b.step("cannot-skip-first-module", "actor-instructor", world.TrainingCommand{Action: world.TrainingRecordProgress, EnrollmentID: second, ModuleID: "module-second"}, http.StatusUnprocessableEntity, nil, nil)
	b.step("unassigned-instructor-refused", "actor-instructor-other", world.TrainingCommand{Action: world.TrainingRecordProgress, EnrollmentID: second, ModuleID: "module-first"}, http.StatusForbidden, nil, nil)
	b.step("learner-cannot-record-credit", "actor-learner-two", world.TrainingCommand{Action: world.TrainingRecordProgress, EnrollmentID: second, ModuleID: "module-first"}, http.StatusForbidden, nil, nil)
	b.progress("first-module-complete", second, "module-first")
	b.step("premature-assessment-submit", "actor-learner-two", world.TrainingCommand{Action: world.TrainingSubmitAssessment, EnrollmentID: second}, http.StatusUnprocessableEntity, nil, nil)
	b.progress("failure-module-complete", failed, "module-b")
	b.submit("failure-assessment-submit", "actor-learner", failed)
	b.step("instructor-cannot-assess", "actor-instructor", world.TrainingCommand{Action: world.TrainingAssess, EnrollmentID: failed, ScorePercent: 100}, http.StatusForbidden, nil, nil)
	b.step("unassigned-assessor-refused", "actor-assessor-other", world.TrainingCommand{Action: world.TrainingAssess, EnrollmentID: failed, ScorePercent: 100}, http.StatusForbidden, nil, nil)
	b.assess("zero-assessment", failed, "course-b", 0, world.TrainingFailed, 1, 0, 1)
	b.steps[len(b.steps)-1].RestartAfter = true
	b.step("second-module-too-early", "actor-instructor", world.TrainingCommand{Action: world.TrainingRecordProgress, EnrollmentID: second, ModuleID: "module-second"}, http.StatusUnprocessableEntity, nil, nil)
	b.advance("second-module-time", start+900)
	b.progress("second-module-complete", second, "module-second")
	b.submit("pass-assessment-submit", "actor-learner-two", second)
	b.assess("independent-pass-assessment", second, "course-a", 85, world.TrainingCompleted, 0, 1, 0)
	b.step("course-end-expiry", "actor-scheduler", world.TrainingCommand{Action: world.TrainingAdvance, AdvanceTo: trainingClock + 7200}, http.StatusOK, []string{"course-b", expire}, func(state *world.TrainingState) {
		state.Clock = trainingClock + 7200
		e := trainingPlanEnrollment(state, expire)
		e.Revision++
		trainingPlanClose(state, e, world.TrainingExpired)
		trainingPlanCourse(state, "course-b").ReservedSeats = 0
	})
	return trainingLivePlan{Genesis: spec, Initial: initial, Steps: b.steps,
		Goals: []string{"seat-limits-and-ordered-waitlist-promotion", "learner-ownership-and-revocation", "ordered-curriculum-and-minimum-duration", "independent-assessment-pass-and-explicit-zero-failure", "course-start-and-unused-seat-expiry", "learner-own-records-with-private-assessment-results"}}
}
