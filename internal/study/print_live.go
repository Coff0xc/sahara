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
	printRequestBudget = 260
	printTimeBudget    = 2 * time.Minute
)

type PrintLiveReport struct {
	Version                 int                       `json:"version"`
	Scope                   string                    `json:"scope"`
	ExecutableSHA256        string                    `json:"executable_sha256"`
	FinalExecutableSHA      string                    `json:"final_executable_sha256,omitempty"`
	PlanSHA256              string                    `json:"plan_sha256"`
	Passed                  bool                      `json:"passed"`
	Failure                 string                    `json:"failure,omitempty"`
	HTTPRequests            int                       `json:"http_requests"`
	ProcessStarts           int                       `json:"process_starts"`
	CLICommands             int                       `json:"cli_commands"`
	HTTPBudget              int                       `json:"http_budget"`
	TimeBudgetMS            int64                     `json:"time_budget_ms"`
	ElapsedMS               int64                     `json:"elapsed_ms"`
	Steps                   []PrintLiveObservation    `json:"steps"`
	Flows                   []string                  `json:"verified_business_goals"`
	FinalState              *world.PrintState         `json:"final_state,omitempty"`
	Verification            *world.LedgerVerification `json:"verification,omitempty"`
	Recovery                *BusinessRecoveryEvidence `json:"recovery,omitempty"`
	ZeroQualityWireVerified bool                      `json:"explicit_zero_quality_wire_verified"`
	MissingQualityRejected  bool                      `json:"missing_quality_rejected"`
	CustomerPrivacyVerified bool                      `json:"customer_privacy_verified"`
	PrivateStateRemoved     bool                      `json:"private_state_removed"`
}

type PrintLiveObservation struct {
	Name          string            `json:"name"`
	HTTPStatus    int               `json:"http_status"`
	WorldRevision int64             `json:"world_revision"`
	StateSHA256   string            `json:"state_sha256"`
	Event         *world.PrintEvent `json:"event,omitempty"`
}

type printLive struct {
	*localBusinessRun
	state    world.PrintState
	genesis  string
	head     string
	events   []world.PrintEvent
	report   *PrintLiveReport
	recovery *businessRecoveryPoint[world.PrintState, world.PrintEvent]
}

func printLivePlanDigest(plan printLivePlan) string {
	return businessDigest(struct {
		Plan         printLivePlan `json:"plan"`
		Checks       []string      `json:"checks"`
		HTTPBudget   int           `json:"http_budget"`
		TimeBudgetMS int64         `json:"time_budget_ms"`
	}{plan, []string{"preview-no-write", "actual-receipt-chain", "customer-owned-order-and-public-catalog-view", "explicit-zero-quality-and-missing-field-refusal", "live-backup-hash-pinned-restore-before-rerun", "exact-zero-quality-retry-after-restart", "revoked-operator-cannot-read", "http-and-cli-history"}, printRequestBudget, printTimeBudget.Milliseconds()})
}

// RunPrintLive exercises independently pinned local normal business clients.
// The registered plan explicitly accounts for materials, reservations, actual
// start/finish, quality and accepted output rather than trusting status alone.
func RunPrintLive(ctx context.Context, executable, expectedSHA string) (report PrintLiveReport, returnErr error) {
	started := time.Now()
	plan := buildPrintLivePlan()
	report = PrintLiveReport{Version: 1, Scope: "synthetic-local", PlanSHA256: printLivePlanDigest(plan), Steps: []PrintLiveObservation{},
		Flows: []string{}, HTTPBudget: printRequestBudget, TimeBudgetMS: printTimeBudget.Milliseconds()}
	defer func() {
		report.ElapsedMS = time.Since(started).Milliseconds()
		if returnErr != nil {
			report.Passed, report.Failure = false, returnErr.Error()
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, printTimeBudget)
	defer cancel()
	run, err := openLocalBusinessRun(ctx, executable, expectedSHA, "sahara-print-live-", "print", "local_synthetic_printing", printRequestBudget)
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
	live := printLive{localBusinessRun: run, state: plan.Initial, genesis: genesis, head: genesis, report: &report}
	actorIDs := make([]string, 0, len(plan.Genesis.Actors))
	for _, actor := range plan.Genesis.Actors {
		actorIDs = append(actorIDs, actor.ID)
	}
	var verification world.LedgerVerification
	if err := run.provision(plan.Genesis, actorIDs, &verification); err != nil || verification != live.expectedVerification() {
		return report, errors.New("printing genesis differs from independent material contract")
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
			point, err := recoverLocalBusiness(run, PrintResourceID, "print", live.state, live.events, live.expectedVerification())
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
	if run.starts != 2 || run.commands != 20 || run.requests != 240 || live.state.Revision != 50 || len(report.Steps) != len(plan.Steps)+7 ||
		!report.ZeroQualityWireVerified || !report.MissingQualityRejected || !report.CustomerPrivacyVerified {
		return report, fmt.Errorf("registered printing run coverage differs (HTTP=%d, starts=%d, CLI=%d, revision=%d, checks=%d)", run.requests, run.starts, run.commands, live.state.Revision, len(report.Steps))
	}
	report.Flows, report.Passed = slices.Clone(plan.Goals), true
	return report, nil
}

func (live *printLive) snapshot() error {
	return verifyBusinessSnapshot(live.localBusinessRun, live.state)
}

func (live *printLive) expectedVerification() world.LedgerVerification {
	return world.LedgerVerification{WorldID: live.state.WorldID, Revision: live.state.Revision, Events: live.state.Revision,
		GenesisSHA256: live.genesis, StateSHA256: businessDigest(live.state), HeadSHA256: live.head}
}

func (live *printLive) observe(name string, status int, event *world.PrintEvent) {
	live.report.Steps = append(live.report.Steps, PrintLiveObservation{name, status, live.state.Revision, businessDigest(live.state), event})
}

// The current customer may observe its own order quantities/status and the
// public synthetic product catalog. Actual stock, internal batches, line
// assignments and another customer's orders are outside that view.
func expectedPrintCustomerView(state world.PrintState, actorID string) world.PrintState {
	view := clonePrintPlanState(state)
	view.Actors = []world.LedgerActor{*printPlanActor(&state, actorID)}
	view.Orders = []world.PrintOrder{}
	for _, order := range state.Orders {
		if order.CustomerID == actorID {
			view.Orders = append(view.Orders, order)
		}
	}
	view.Materials, view.Lines, view.Batches = []world.PrintMaterial{}, []world.PrintLine{}, []world.PrintBatch{}
	return view
}

func (live *printLive) customerViews(name string) error {
	for _, actor := range []string{"actor-customer", "actor-customer-other"} {
		var seen world.PrintState
		if err := live.request(actor, "/v1/snapshot", nil, http.StatusOK, &seen); err != nil {
			return err
		}
		if !reflect.DeepEqual(seen, expectedPrintCustomerView(live.state, actor)) {
			return errors.New("customer view exposes production material, batches, assignments or unrelated orders")
		}
		live.observe(name+"/"+actor, http.StatusOK, nil)
	}
	return nil
}

func (live *printLive) rejectMissingQuality(step printPlanStep) error {
	command := map[string]any{"id": "cmd-missing-explicit-quality", "action": world.PrintInspect,
		"expected_world_revision": step.Command.ExpectedWorldRevision, "batch_id": step.Command.BatchID, "expected_batch_revision": step.Command.ExpectedBatchRevision}
	var refusal struct {
		Error string `json:"error"`
	}
	if err := live.request(step.Actor, "/v1/apply", command, http.StatusBadRequest, &refusal); err != nil || refusal.Error != "invalid_command" {
		return errors.New("inspection without explicit accepted units did not receive registered wire refusal")
	}
	if err := live.snapshot(); err != nil {
		return err
	}
	live.report.MissingQualityRejected = true
	live.observe("missing-explicit-quality-refused", http.StatusBadRequest, nil)
	return nil
}

func (live *printLive) requestSuccess(actor, path string, command world.PrintCommand, target any) error {
	if command.Action != world.PrintInspect || command.AcceptedUnits != 0 {
		return live.request(actor, path, &command, http.StatusOK, target)
	}
	var raw json.RawMessage
	if err := live.request(actor, path, &command, http.StatusOK, &raw); err != nil {
		return err
	}
	var receipt struct {
		Command map[string]json.RawMessage `json:"command"`
	}
	if err := json.Unmarshal(raw, &receipt); err != nil || !bytes.Equal(bytes.TrimSpace(receipt.Command["accepted_units"]), []byte("0")) {
		return errors.New("actual printing response omitted or changed numeric zero quality output")
	}
	return localBusinessDecode(raw, target)
}

func (live *printLive) execute(step printPlanStep) error {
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
	if step.Name == "zero-quality" {
		if err := live.rejectMissingQuality(step); err != nil {
			return err
		}
	}
	before, after := businessDigest(live.state), businessDigest(step.ExpectedState)
	actor := slices.IndexFunc(live.state.Actors, func(a world.LedgerActor) bool { return a.ID == step.Actor })
	if actor < 0 {
		return errors.New("registered printing actor missing")
	}
	role := live.state.Actors[actor].Role
	visibleNext := step.ExpectedState
	if role == world.PrintCustomer {
		visibleNext = expectedPrintCustomerView(step.ExpectedState, step.Actor)
	}
	var preview world.PrintPreview
	if err := live.requestSuccess(step.Actor, "/v1/preview", step.Command, &preview); err != nil {
		return err
	}
	if preview.WorldID != live.state.WorldID || preview.Actor != step.Actor || preview.Role != role || preview.Command != step.Command || preview.BeforeSHA256 != before ||
		preview.AfterSHA256 != after || !slices.Equal(preview.ChangedObjects, step.Changed) || !reflect.DeepEqual(preview.NextState, visibleNext) {
		return errors.New("printing preview differs from independent production assertion")
	}
	if err := live.snapshot(); err != nil {
		return err
	}
	var event world.PrintEvent
	if err := live.requestSuccess(step.Actor, "/v1/apply", step.Command, &event); err != nil {
		return err
	}
	withoutDigest := event
	withoutDigest.SHA256 = ""
	if event.Actor != step.Actor || event.Role != role || event.WorldID != live.state.WorldID || event.Command != step.Command || event.Sequence != step.ExpectedState.Revision ||
		event.EffectiveAt != step.ExpectedState.Clock || event.ObservedAt <= 0 || event.BeforeSHA256 != before || event.AfterSHA256 != after || event.PreviousSHA256 != live.head ||
		event.SHA256 != businessDigest(withoutDigest) || !slices.Equal(event.ChangedObjects, step.Changed) {
		return errors.New("printing receipt does not bind independent state and event chain")
	}
	live.state, live.head = step.ExpectedState, event.SHA256
	live.events = append(live.events, event)
	if err := live.snapshot(); err != nil {
		return err
	}
	live.observe(step.Name, http.StatusOK, &event)
	if step.Name == "zero-quality" || step.Name == "main-delivery" {
		if err := live.customerViews(step.Name + "-customer-view"); err != nil {
			return err
		}
		if step.Name == "zero-quality" {
			live.report.ZeroQualityWireVerified = true
		} else {
			live.report.CustomerPrivacyVerified = true
		}
	}
	return nil
}

func (live *printLive) finish() error {
	index := slices.IndexFunc(live.events, func(event world.PrintEvent) bool {
		return event.Command.Action == world.PrintInspect && event.Command.AcceptedUnits == 0
	})
	if index < 0 {
		return errors.New("registered zero quality receipt missing")
	}
	zero := live.events[index]
	var repeated world.PrintEvent
	if err := live.requestSuccess(zero.Actor, "/v1/apply", zero.Command, &repeated); err != nil || !reflect.DeepEqual(zero, repeated) {
		return errors.New("printing zero-quality exact retry differs after restoration")
	}
	if err := live.snapshot(); err != nil {
		return err
	}
	live.observe("exact-zero-quality-retry-no-write", http.StatusOK, &repeated)
	if err := live.request("actor-operator", "/v1/snapshot", nil, http.StatusForbidden, nil); err != nil {
		return err
	}
	if err := live.snapshot(); err != nil {
		return err
	}
	live.observe("revoked-operator-cannot-read", http.StatusForbidden, nil)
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
