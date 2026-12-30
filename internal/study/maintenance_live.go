package study

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/world"
)

const (
	maintenanceRequestBudget = 140
	maintenanceTimeBudget    = 2 * time.Minute
)

type MaintenanceLiveReport struct {
	Version             int                          `json:"version"`
	Scope               string                       `json:"scope"`
	ExecutableSHA256    string                       `json:"executable_sha256"`
	FinalExecutableSHA  string                       `json:"final_executable_sha256,omitempty"`
	PlanSHA256          string                       `json:"plan_sha256"`
	Passed              bool                         `json:"passed"`
	Failure             string                       `json:"failure,omitempty"`
	HTTPRequests        int                          `json:"http_requests"`
	ProcessStarts       int                          `json:"process_starts"`
	CLICommands         int                          `json:"cli_commands"`
	HTTPBudget          int                          `json:"http_budget"`
	TimeBudgetMS        int64                        `json:"time_budget_ms"`
	ElapsedMS           int64                        `json:"elapsed_ms"`
	Steps               []MaintenanceLiveObservation `json:"steps"`
	Flows               []string                     `json:"verified_business_goals"`
	FinalState          *world.MaintenanceState      `json:"final_state,omitempty"`
	Verification        *world.LedgerVerification    `json:"verification,omitempty"`
	Recovery            *BusinessRecoveryEvidence    `json:"recovery,omitempty"`
	PrivateStateRemoved bool                         `json:"private_state_removed"`
}

type MaintenanceLiveObservation struct {
	Name          string                  `json:"name"`
	HTTPStatus    int                     `json:"http_status"`
	WorldRevision int64                   `json:"world_revision"`
	StateSHA256   string                  `json:"state_sha256"`
	Event         *world.MaintenanceEvent `json:"event,omitempty"`
}

type maintenanceLive struct {
	*localBusinessRun
	state    world.MaintenanceState
	genesis  string
	head     string
	events   []world.MaintenanceEvent
	report   *MaintenanceLiveReport
	recovery *businessRecoveryPoint[world.MaintenanceState, world.MaintenanceEvent]
}

func maintenanceLivePlanDigest(plan maintenanceLivePlan) string {
	return businessDigest(struct {
		Plan         maintenanceLivePlan `json:"plan"`
		Checks       []string            `json:"checks"`
		HTTPBudget   int                 `json:"http_budget"`
		TimeBudgetMS int64               `json:"time_budget_ms"`
	}{plan, []string{"preview-no-write", "actual-receipt-chain", "live-backup-hash-pinned-restore-during-review", "exact-retry-after-restart", "revoked-actor-cannot-read", "http-and-cli-history"}, maintenanceRequestBudget, maintenanceTimeBudget.Milliseconds()})
}

// RunMaintenanceLive exercises the actual normal facility-maintenance
// executable using independent registered state snapshots and receipts.
func RunMaintenanceLive(ctx context.Context, executable, expectedSHA string) (report MaintenanceLiveReport, returnErr error) {
	started := time.Now()
	plan := buildMaintenanceLivePlan()
	report = MaintenanceLiveReport{Version: 1, Scope: "synthetic-local", PlanSHA256: maintenanceLivePlanDigest(plan),
		Steps: []MaintenanceLiveObservation{}, Flows: []string{}, HTTPBudget: maintenanceRequestBudget, TimeBudgetMS: maintenanceTimeBudget.Milliseconds()}
	defer func() {
		report.ElapsedMS = time.Since(started).Milliseconds()
		if returnErr != nil {
			report.Passed, report.Failure = false, returnErr.Error()
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, maintenanceTimeBudget)
	defer cancel()
	run, err := openLocalBusinessRun(ctx, executable, expectedSHA, "sahara-maintenance-live-", "maintenance", "local_synthetic_maintenance", maintenanceRequestBudget)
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
	live := maintenanceLive{localBusinessRun: run, state: plan.Initial, genesis: genesis, head: genesis, report: &report}
	actorIDs := make([]string, 0, len(plan.Genesis.Actors))
	for _, actor := range plan.Genesis.Actors {
		actorIDs = append(actorIDs, actor.ID)
	}
	var verification world.LedgerVerification
	if err := run.provision(plan.Genesis, actorIDs, &verification); err != nil || verification != live.expectedVerification() {
		return report, errors.New("maintenance genesis differs from independent contract")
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
			point, err := recoverLocalBusiness(run, MaintenanceResourceID, "maintenance", live.state, live.events, live.expectedVerification())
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
	if run.starts != 2 || run.commands != 20 || live.state.Revision != 29 || len(report.Steps) != len(plan.Steps)+2 || run.requests != 134 {
		return report, errors.New("registered maintenance run coverage differs")
	}
	report.Flows = slices.Clone(plan.Goals)
	report.Passed = true
	return report, nil
}

func (live *maintenanceLive) snapshot() error {
	return verifyBusinessSnapshot(live.localBusinessRun, live.state)
}

func (live *maintenanceLive) expectedVerification() world.LedgerVerification {
	return world.LedgerVerification{WorldID: live.state.WorldID, Revision: live.state.Revision, Events: live.state.Revision,
		GenesisSHA256: live.genesis, StateSHA256: businessDigest(live.state), HeadSHA256: live.head}
}

func (live *maintenanceLive) verifyOffline() error {
	return verifyOfflineBusiness(live.localBusinessRun, live.state, live.events, live.expectedVerification())
}

func (live *maintenanceLive) observe(name string, status int, event *world.MaintenanceEvent) {
	live.report.Steps = append(live.report.Steps, MaintenanceLiveObservation{name, status, live.state.Revision, businessDigest(live.state), event})
}

func (live *maintenanceLive) execute(step maintenancePlanStep) error {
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
	before, after := businessDigest(live.state), businessDigest(step.ExpectedState)
	actor := slices.IndexFunc(live.state.Actors, func(a world.MaintenanceActor) bool { return a.ID == step.Actor })
	if actor < 0 {
		return errors.New("registered maintenance actor is absent")
	}
	role := live.state.Actors[actor].Role
	var preview world.MaintenancePreview
	if err := live.request(step.Actor, "/v1/preview", &step.Command, http.StatusOK, &preview); err != nil {
		return err
	}
	if preview.WorldID != live.state.WorldID || preview.Actor != step.Actor || preview.Role != role || preview.Command != step.Command || preview.BeforeSHA256 != before || preview.AfterSHA256 != after || !slices.Equal(preview.ChangedTickets, step.Changed) || !reflect.DeepEqual(preview.NextState, step.ExpectedState) {
		return errors.New("maintenance preview differs from independent business assertion")
	}
	if err := live.snapshot(); err != nil {
		return err
	}
	var event world.MaintenanceEvent
	if err := live.request(step.Actor, "/v1/apply", &step.Command, http.StatusOK, &event); err != nil {
		return err
	}
	withoutDigest := event
	withoutDigest.SHA256 = ""
	if event.Actor != step.Actor || event.Role != role || event.WorldID != live.state.WorldID || event.Command != step.Command || event.Sequence != step.ExpectedState.Revision || event.EffectiveAt != step.ExpectedState.Clock || event.ObservedAt <= 0 || event.BeforeSHA256 != before || event.AfterSHA256 != after || event.PreviousSHA256 != live.head || event.SHA256 != businessDigest(withoutDigest) || !slices.Equal(event.ChangedTickets, step.Changed) {
		return errors.New("maintenance receipt does not bind independent state and event chain")
	}
	live.state, live.head = step.ExpectedState, event.SHA256
	live.events = append(live.events, event)
	if err := live.snapshot(); err != nil {
		return err
	}
	live.observe(step.Name, http.StatusOK, &event)
	return nil
}

func (live *maintenanceLive) finish() error {
	first := live.events[0]
	var repeated world.MaintenanceEvent
	if err := live.request(first.Actor, "/v1/apply", &first.Command, http.StatusOK, &repeated); err != nil || !reflect.DeepEqual(first, repeated) {
		return errors.New("maintenance exact retry differs from original receipt")
	}
	if err := live.snapshot(); err != nil {
		return err
	}
	live.observe("exact-retry-no-write", http.StatusOK, &repeated)
	if err := live.request("actor-technician-other", "/v1/snapshot", nil, http.StatusForbidden, nil); err != nil {
		return err
	}
	if err := live.snapshot(); err != nil {
		return err
	}
	live.observe("revoked-technician-cannot-read", http.StatusForbidden, nil)
	verification, err := verifyHTTPBusiness(live.localBusinessRun, live.events, live.expectedVerification())
	if err != nil {
		return err
	}
	if err := live.stop(); err != nil {
		return err
	}
	if err := live.verifyOffline(); err != nil {
		return err
	}
	if err := verifyOriginalBusinessAfterRecovery(live.localBusinessRun, live.recovery); err != nil {
		return err
	}
	live.report.FinalState, live.report.Verification = &live.state, &verification
	return nil
}
