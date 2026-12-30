package study

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/world"
)

const (
	trainingRequestBudget = 170
	trainingTimeBudget    = 2 * time.Minute
)

type TrainingLiveReport struct {
	Version                int                       `json:"version"`
	Scope                  string                    `json:"scope"`
	ExecutableSHA256       string                    `json:"executable_sha256"`
	FinalExecutableSHA     string                    `json:"final_executable_sha256,omitempty"`
	PlanSHA256             string                    `json:"plan_sha256"`
	Passed                 bool                      `json:"passed"`
	Failure                string                    `json:"failure,omitempty"`
	HTTPRequests           int                       `json:"http_requests"`
	ProcessStarts          int                       `json:"process_starts"`
	CLICommands            int                       `json:"cli_commands"`
	HTTPBudget             int                       `json:"http_budget"`
	TimeBudgetMS           int64                     `json:"time_budget_ms"`
	ElapsedMS              int64                     `json:"elapsed_ms"`
	Steps                  []TrainingLiveObservation `json:"steps"`
	Flows                  []string                  `json:"verified_business_goals"`
	FinalState             *world.TrainingState      `json:"final_state,omitempty"`
	Verification           *world.LedgerVerification `json:"verification,omitempty"`
	Recovery               *BusinessRecoveryEvidence `json:"recovery,omitempty"`
	ZeroScoreWireVerified  bool                      `json:"explicit_zero_score_wire_verified"`
	MissingScoreRejected   bool                      `json:"missing_score_rejected"`
	LearnerPrivacyVerified bool                      `json:"learner_privacy_verified"`
	PrivateStateRemoved    bool                      `json:"private_state_removed"`
}

type TrainingLiveObservation struct {
	Name          string               `json:"name"`
	HTTPStatus    int                  `json:"http_status"`
	WorldRevision int64                `json:"world_revision"`
	StateSHA256   string               `json:"state_sha256"`
	Event         *world.TrainingEvent `json:"event,omitempty"`
}

type trainingLive struct {
	*localBusinessRun
	state    world.TrainingState
	genesis  string
	head     string
	events   []world.TrainingEvent
	report   *TrainingLiveReport
	recovery *businessRecoveryPoint[world.TrainingState, world.TrainingEvent]
}

func trainingLivePlanDigest(plan trainingLivePlan) string {
	return businessDigest(struct {
		Plan         trainingLivePlan `json:"plan"`
		Checks       []string         `json:"checks"`
		HTTPBudget   int              `json:"http_budget"`
		TimeBudgetMS int64            `json:"time_budget_ms"`
	}{plan, []string{"preview-no-write", "actual-receipt-chain", "learner-owned-records-and-private-assessment-counts", "explicit-zero-score-and-missing-field-refusal", "live-backup-hash-pinned-restore-after-zero-assessment", "exact-zero-score-retry-after-restart", "revoked-learner-cannot-read", "http-and-cli-history"}, trainingRequestBudget, trainingTimeBudget.Milliseconds()})
}

// RunTrainingLive launches the pinned local executable against a registered
// fictional course plan. Every success and refusal is observed by independent
// normal clients and compared to fixed typed business-state expectations.
func RunTrainingLive(ctx context.Context, executable, expectedSHA string) (report TrainingLiveReport, returnErr error) {
	started := time.Now()
	plan := buildTrainingLivePlan()
	report = TrainingLiveReport{Version: 1, Scope: "synthetic-local", PlanSHA256: trainingLivePlanDigest(plan), Steps: []TrainingLiveObservation{},
		Flows: []string{}, HTTPBudget: trainingRequestBudget, TimeBudgetMS: trainingTimeBudget.Milliseconds()}
	defer func() {
		report.ElapsedMS = time.Since(started).Milliseconds()
		if returnErr != nil {
			report.Passed, report.Failure = false, returnErr.Error()
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, trainingTimeBudget)
	defer cancel()
	run, err := openLocalBusinessRun(ctx, executable, expectedSHA, "sahara-training-live-", "training", "local_synthetic_training", trainingRequestBudget)
	if run != nil {
		defer func() {
			report.HTTPRequests, report.ProcessStarts, report.CLICommands = run.requests, run.starts, run.commands
			removed, err := run.close()
			report.PrivateStateRemoved, returnErr = removed, errors.Join(returnErr, err)
			report.FinalExecutableSHA = run.finalSHA
		}()
	}
	if err != nil {
		return report, err
	}
	report.ExecutableSHA256 = expectedSHA
	genesis := businessDigest(plan.Genesis)
	live := trainingLive{localBusinessRun: run, state: plan.Initial, genesis: genesis, head: genesis, report: &report}
	actorIDs := make([]string, 0, len(plan.Genesis.Actors))
	for _, actor := range plan.Genesis.Actors {
		actorIDs = append(actorIDs, actor.ID)
	}
	var verification world.LedgerVerification
	if err := run.provision(plan.Genesis, actorIDs, &verification); err != nil || verification != live.expectedVerification() {
		return report, errors.New("training genesis differs from independent contract")
	}
	if err := run.start(); err != nil {
		return report, err
	}
	if err := live.snapshot(); err != nil {
		return report, err
	}
	for _, step := range plan.Steps {
		if err := live.execute(step); err != nil {
			return report, fmt.Errorf("%s: %w", step.Name, err)
		}
		if step.RestartAfter {
			point, err := recoverLocalBusiness(run, TrainingResourceID, "training", live.state, live.events, live.expectedVerification())
			live.recovery, report.Recovery = point, &point.Evidence
			if err != nil {
				return report, err
			}
			if err := run.start(); err != nil {
				return report, err
			}
			if err := live.snapshot(); err != nil {
				return report, err
			}
		}
	}
	if err := live.finish(); err != nil {
		return report, err
	}
	if run.starts != 2 || run.commands != 20 || run.requests != 156 || live.state.Revision != 29 || len(report.Steps) != len(plan.Steps)+7 ||
		!report.ZeroScoreWireVerified || !report.MissingScoreRejected || !report.LearnerPrivacyVerified {
		return report, fmt.Errorf("registered training run coverage differs (HTTP=%d, starts=%d, CLI=%d, revision=%d, checks=%d)", run.requests, run.starts, run.commands, live.state.Revision, len(report.Steps))
	}
	report.Flows, report.Passed = slices.Clone(plan.Goals), true
	return report, nil
}

func (live *trainingLive) snapshot() error {
	return verifyBusinessSnapshot(live.localBusinessRun, live.state)
}

func (live *trainingLive) expectedVerification() world.LedgerVerification {
	return world.LedgerVerification{WorldID: live.state.WorldID, Revision: live.state.Revision, Events: live.state.Revision,
		GenesisSHA256: live.genesis, StateSHA256: businessDigest(live.state), HeadSHA256: live.head}
}

func (live *trainingLive) observe(name string, status int, event *world.TrainingEvent) {
	live.report.Steps = append(live.report.Steps, TrainingLiveObservation{name, status, live.state.Revision, businessDigest(live.state), event})
}

// Learner privacy expects the independent full state projected by ownership.
// Other learners' identifiable results and small-cohort totals remain hidden.
func expectedTrainingLearnerView(state world.TrainingState, actorID string) world.TrainingState {
	view := cloneTrainingPlanState(state)
	view.Actors = []world.LedgerActor{*trainingPlanActor(&state, actorID)}
	view.Enrollments = []world.TrainingEnrollment{}
	for _, e := range state.Enrollments {
		if e.LearnerID == actorID {
			view.Enrollments = append(view.Enrollments, e)
		}
	}
	for i := range view.Courses {
		view.Courses[i].CompletedLearners, view.Courses[i].FailedLearners = 0, 0
	}
	return view
}

func (live *trainingLive) learnerViews(name string) error {
	for _, actor := range []string{"actor-learner", "actor-learner-two"} {
		var seen world.TrainingState
		if err := live.request(actor, "/v1/snapshot", nil, http.StatusOK, &seen); err != nil {
			return err
		}
		if !reflect.DeepEqual(seen, expectedTrainingLearnerView(live.state, actor)) {
			return errors.New("learner view exposes unrelated enrollment, grade or cohort result")
		}
		live.observe(name+"/"+actor, http.StatusOK, nil)
	}
	return nil
}

func (live *trainingLive) rejectMissingScore(step trainingPlanStep) error {
	// A real zero grade must be present on the wire. Omitting the grade
	// cannot be interpreted as zero by the actual HTTP command handler.
	command := map[string]any{"id": "cmd-missing-explicit-score", "action": world.TrainingAssess,
		"expected_world_revision": step.Command.ExpectedWorldRevision, "enrollment_id": step.Command.EnrollmentID,
		"expected_enrollment_revision": step.Command.ExpectedEnrollmentRevision}
	var refusal struct {
		Error string `json:"error"`
	}
	if err := live.request(step.Actor, "/v1/apply", command, http.StatusBadRequest, &refusal); err != nil || refusal.Error != "invalid_command" {
		return errors.New("assessment without explicit score did not receive registered wire refusal")
	}
	if err := live.snapshot(); err != nil {
		return err
	}
	live.report.MissingScoreRejected = true
	live.observe("missing-explicit-score-refused", http.StatusBadRequest, nil)
	return nil
}

func (live *trainingLive) requestSuccess(actor, path string, command world.TrainingCommand, target any) error {
	if command.Action != world.TrainingAssess || command.ScorePercent != 0 {
		return live.request(actor, path, &command, http.StatusOK, target)
	}
	var raw json.RawMessage
	if err := live.request(actor, path, &command, http.StatusOK, &raw); err != nil {
		return err
	}
	var receipt struct {
		Command map[string]json.RawMessage `json:"command"`
	}
	if err := json.Unmarshal(raw, &receipt); err != nil || !bytes.Equal(bytes.TrimSpace(receipt.Command["score_percent"]), []byte("0")) {
		return errors.New("actual training response omitted or changed numeric zero score")
	}
	return localBusinessDecode(raw, target)
}

func (live *trainingLive) execute(step trainingPlanStep) error {
	if step.Status != http.StatusOK {
		if err := live.request(step.Actor, "/v1/apply", &step.Command, step.Status, nil); err != nil {
			return err
		}
		if err := live.snapshot(); err != nil {
			return err
		}
		live.observe(step.Name, step.Status, nil)
		return nil
	}
	if step.Name == "zero-assessment" {
		if err := live.rejectMissingScore(step); err != nil {
			return err
		}
	}
	before, after := businessDigest(live.state), businessDigest(step.ExpectedState)
	actor := slices.IndexFunc(live.state.Actors, func(a world.LedgerActor) bool { return a.ID == step.Actor })
	if actor < 0 {
		return errors.New("registered training actor missing")
	}
	role := live.state.Actors[actor].Role
	visibleNext := step.ExpectedState
	if role == world.TrainingLearner {
		visibleNext = expectedTrainingLearnerView(step.ExpectedState, step.Actor)
	}
	var preview world.TrainingPreview
	if err := live.requestSuccess(step.Actor, "/v1/preview", step.Command, &preview); err != nil {
		return err
	}
	if preview.WorldID != live.state.WorldID || preview.Actor != step.Actor || preview.Role != role || preview.Command != step.Command || preview.BeforeSHA256 != before ||
		preview.AfterSHA256 != after || !slices.Equal(preview.ChangedObjects, step.Changed) || !reflect.DeepEqual(preview.NextState, visibleNext) {
		return errors.New("training preview differs from independent course or enrollment assertion")
	}
	if err := live.snapshot(); err != nil {
		return err
	}
	var event world.TrainingEvent
	if err := live.requestSuccess(step.Actor, "/v1/apply", step.Command, &event); err != nil {
		return err
	}
	withoutDigest := event
	withoutDigest.SHA256 = ""
	if event.Actor != step.Actor || event.Role != role || event.WorldID != live.state.WorldID || event.Command != step.Command || event.Sequence != step.ExpectedState.Revision ||
		event.EffectiveAt != step.ExpectedState.Clock || event.ObservedAt <= 0 || event.BeforeSHA256 != before || event.AfterSHA256 != after || event.PreviousSHA256 != live.head ||
		event.SHA256 != businessDigest(withoutDigest) || !slices.Equal(event.ChangedObjects, step.Changed) {
		return errors.New("training receipt does not bind independent state and event chain")
	}
	live.state, live.head = step.ExpectedState, event.SHA256
	live.events = append(live.events, event)
	if err := live.snapshot(); err != nil {
		return err
	}
	live.observe(step.Name, http.StatusOK, &event)
	if step.Name == "zero-assessment" || step.Name == "independent-pass-assessment" {
		if err := live.learnerViews(step.Name + "-learner-view"); err != nil {
			return err
		}
		if step.Name == "zero-assessment" {
			live.report.ZeroScoreWireVerified = true
		} else {
			live.report.LearnerPrivacyVerified = true
		}
	}
	return nil
}

func (live *trainingLive) finish() error {
	index := slices.IndexFunc(live.events, func(event world.TrainingEvent) bool {
		return event.Command.Action == world.TrainingAssess && event.Command.ScorePercent == 0
	})
	if index < 0 {
		return errors.New("registered zero score receipt missing")
	}
	zero := live.events[index]
	var repeated world.TrainingEvent
	if err := live.requestSuccess(zero.Actor, "/v1/apply", zero.Command, &repeated); err != nil || !reflect.DeepEqual(zero, repeated) {
		return errors.New("training zero-score exact retry differs after restoration")
	}
	if err := live.snapshot(); err != nil {
		return err
	}
	live.observe("exact-zero-score-retry-no-write", http.StatusOK, &repeated)
	if err := live.request("actor-learner-three", "/v1/snapshot", nil, http.StatusForbidden, nil); err != nil {
		return err
	}
	if err := live.snapshot(); err != nil {
		return err
	}
	live.observe("revoked-learner-cannot-read", http.StatusForbidden, nil)
	verification, err := verifyHTTPBusiness(live.localBusinessRun, live.events, live.expectedVerification())
	if err != nil {
		return err
	}
	if err := live.stop(); err != nil {
		return err
	}
	if err := verifyOfflineBusiness(live.localBusinessRun, live.state, live.events, live.expectedVerification()); err != nil {
		return err
	}
	if err := verifyOriginalBusinessAfterRecovery(live.localBusinessRun, live.recovery); err != nil {
		return err
	}
	live.report.FinalState, live.report.Verification = &live.state, &verification
	return nil
}
