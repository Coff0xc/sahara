package study

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/world"
)

const (
	purchaseClock         = 1800000000
	purchaseRequestBudget = 100
	purchaseTimeBudget    = 2 * time.Minute
)

// PurchaseLiveReport describes an independently driven normal business run of a
// pinned local executable. Its scope is a newly created synthetic world.
type PurchaseLiveReport struct {
	Version             int                       `json:"version"`
	Scope               string                    `json:"scope"`
	ExecutableSHA256    string                    `json:"executable_sha256"`
	FinalExecutableSHA  string                    `json:"final_executable_sha256,omitempty"`
	PlanSHA256          string                    `json:"plan_sha256"`
	Passed              bool                      `json:"passed"`
	Failure             string                    `json:"failure,omitempty"`
	HTTPRequests        int                       `json:"http_requests"`
	ProcessStarts       int                       `json:"process_starts"`
	CLICommands         int                       `json:"cli_commands"`
	Steps               []PurchaseLiveObservation `json:"steps"`
	Flows               []PurchaseLiveFlow        `json:"flows"`
	FinalState          *world.LedgerState        `json:"final_state,omitempty"`
	Verification        *world.LedgerVerification `json:"verification,omitempty"`
	Recovery            *BusinessRecoveryEvidence `json:"recovery,omitempty"`
	PrivateStateRemoved bool                      `json:"private_state_removed"`
	TimeBudgetMS        int64                     `json:"time_budget_ms"`
	ElapsedMS           int64                     `json:"elapsed_ms"`
	HTTPBudget          int                       `json:"http_budget"`
}

type PurchaseLiveObservation struct {
	Name          string             `json:"name"`
	HTTPStatus    int                `json:"http_status,omitempty"`
	WorldRevision int64              `json:"world_revision"`
	StateSHA256   string             `json:"state_sha256"`
	Event         *world.LedgerEvent `json:"event,omitempty"`
}

type PurchaseLiveFlow struct {
	Goal       string                 `json:"goal"`
	OrderID    string                 `json:"order_id"`
	Terminal   world.LedgerOrderState `json:"terminal"`
	FirstEvent int64                  `json:"first_event"`
	LastEvent  int64                  `json:"last_event"`
}

// Explicit expected balances for each step are registered with the business
// plan. They do not come from the application's preview or transition reducer.
type purchaseExpectedStep struct {
	Action         world.LedgerAction     `json:"action"`
	Role           world.LedgerRole       `json:"role"`
	Status         world.LedgerOrderState `json:"status"`
	Stock          int64                  `json:"stock"`
	ReservedStock  int64                  `json:"reserved_stock"`
	ReservedBudget int64                  `json:"reserved_budget"`
	Spent          int64                  `json:"spent"`
}

type purchaseExpectedFlow struct {
	Goal     string                 `json:"goal"`
	OrderID  string                 `json:"order_id"`
	Units    int64                  `json:"units"`
	Deadline int64                  `json:"deadline"`
	Steps    []purchaseExpectedStep `json:"steps"`
}

func purchaseLivePlan() []purchaseExpectedFlow {
	return []purchaseExpectedFlow{
		{"receive-purchased-stock", "order-receive", 3, purchaseClock + 3600, []purchaseExpectedStep{
			{world.LedgerDraft, world.LedgerBuyer, world.OrderDraft, 10, 0, 0, 0},
			{world.LedgerSubmit, world.LedgerBuyer, world.OrderSubmitted, 10, 0, 0, 0},
			{world.LedgerApprove, world.LedgerFinance, world.OrderApproved, 10, 0, 375, 0},
			{world.LedgerAllocate, world.LedgerWarehouse, world.OrderAllocated, 10, 3, 375, 0},
			{world.LedgerReceive, world.LedgerWarehouse, world.OrderReceived, 7, 0, 0, 375},
		}},
		{"reject-unapproved-purchase", "order-reject", 2, purchaseClock + 3600, []purchaseExpectedStep{
			{world.LedgerDraft, world.LedgerBuyer, world.OrderDraft, 7, 0, 0, 375},
			{world.LedgerSubmit, world.LedgerBuyer, world.OrderSubmitted, 7, 0, 0, 375},
			{world.LedgerReject, world.LedgerFinance, world.OrderRejected, 7, 0, 0, 375},
		}},
		{"cancel-allocated-purchase", "order-cancel", 4, purchaseClock + 3600, []purchaseExpectedStep{
			{world.LedgerDraft, world.LedgerBuyer, world.OrderDraft, 7, 0, 0, 375},
			{world.LedgerSubmit, world.LedgerBuyer, world.OrderSubmitted, 7, 0, 0, 375},
			{world.LedgerApprove, world.LedgerFinance, world.OrderApproved, 7, 0, 500, 375},
			{world.LedgerAllocate, world.LedgerWarehouse, world.OrderAllocated, 7, 4, 500, 375},
			{world.LedgerCancel, world.LedgerWarehouse, world.OrderCancelled, 7, 0, 0, 375},
		}},
		{"expire-allocated-purchase", "order-expire", 5, purchaseClock + 60, []purchaseExpectedStep{
			{world.LedgerDraft, world.LedgerBuyer, world.OrderDraft, 7, 0, 0, 375},
			{world.LedgerSubmit, world.LedgerBuyer, world.OrderSubmitted, 7, 0, 0, 375},
			{world.LedgerApprove, world.LedgerFinance, world.OrderApproved, 7, 0, 625, 375},
			{world.LedgerAllocate, world.LedgerWarehouse, world.OrderAllocated, 7, 5, 625, 375},
			{world.LedgerAdvance, world.LedgerScheduler, world.OrderExpired, 7, 0, 0, 375},
		}},
	}
}

func purchaseGenesis() (world.LedgerSpec, world.LedgerState) {
	// Keep the genesis ordering explicit for its independent digest.
	roles := []world.LedgerRole{world.LedgerAdmin, world.LedgerAuditor, world.LedgerBuyer, world.LedgerFinance, world.LedgerScheduler, world.LedgerWarehouse}
	spec := world.LedgerSpec{Version: 1, WorldID: "world-purchase-live", Site: "synthetic-paperco", Clock: purchaseClock, BudgetCents: 2000,
		Items: []world.LedgerItemSpec{{ID: "item-paper", OnHandUnits: 10, UnitCents: 125}}}
	for _, role := range roles {
		spec.Actors = append(spec.Actors, world.LedgerActorSpec{ID: "actor-" + string(role), Role: role})
	}
	spec.Actors = append(spec.Actors, world.LedgerActorSpec{ID: "actor-buyer-other", Role: world.LedgerBuyer})
	slices.SortFunc(spec.Actors, func(a, b world.LedgerActorSpec) int { return strings.Compare(a.ID, b.ID) })
	state := world.LedgerState{Version: spec.Version, WorldID: spec.WorldID, Site: spec.Site, Clock: spec.Clock,
		Budget: world.LedgerBudget{LimitCents: spec.BudgetCents}, Items: []world.LedgerStock{{LedgerItemSpec: spec.Items[0]}}, Orders: []world.LedgerOrder{}}
	for _, actor := range spec.Actors {
		state.Actors = append(state.Actors, world.LedgerActor{LedgerActorSpec: actor, Active: true})
	}
	return spec, state
}

type purchaseLive struct {
	*localBusinessRun
	state    world.LedgerState
	genesis  string
	head     string
	events   []world.LedgerEvent
	report   *PurchaseLiveReport
	recovery *businessRecoveryPoint[world.LedgerState, world.LedgerEvent]
}

func purchaseLivePlanDigest(spec world.LedgerSpec, plan []purchaseExpectedFlow) string {
	return businessDigest(struct {
		Genesis      world.LedgerSpec       `json:"genesis"`
		Flows        []purchaseExpectedFlow `json:"flows"`
		Checks       []string               `json:"checks"`
		RestartAfter int                    `json:"restart_after_flow"`
		HTTPBudget   int                    `json:"http_budget"`
		TimeBudgetMS int64                  `json:"time_budget_ms"`
	}{spec, plan, []string{"buyer-cannot-approve", "stale-approval-cannot-commit", "allocate-before-approval", "live-backup-hash-pinned-restore-branch", "exact-retry-no-write", "missing-credential", "revoke-role", "revoked-actor-cannot-read", "http-and-offline-history"}, 2, purchaseRequestBudget, purchaseTimeBudget.Milliseconds()})
}

// RunPurchaseLive stages an explicitly pinned executable, provisions its own
// synthetic database and drives only the normal loopback purchase API. The
// caller supplies no endpoint, commands, business records or credentials.
func RunPurchaseLive(ctx context.Context, executable, expectedSHA string) (report PurchaseLiveReport, returnErr error) {
	started := time.Now()
	plan := purchaseLivePlan()
	spec, state := purchaseGenesis()
	report = PurchaseLiveReport{Version: 1, Scope: "synthetic-local", PlanSHA256: purchaseLivePlanDigest(spec, plan),
		Steps: []PurchaseLiveObservation{}, Flows: []PurchaseLiveFlow{}, TimeBudgetMS: purchaseTimeBudget.Milliseconds(), HTTPBudget: purchaseRequestBudget}
	defer func() {
		report.ElapsedMS = time.Since(started).Milliseconds()
		if returnErr != nil {
			report.Passed = false
			report.Failure = returnErr.Error()
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, purchaseTimeBudget)
	defer cancel()
	run, err := openLocalBusinessRun(ctx, executable, expectedSHA, "sahara-purchase-live-", "ledger", "local_synthetic_purchase", purchaseRequestBudget)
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
	live := purchaseLive{localBusinessRun: run, state: state, genesis: businessDigest(spec), head: businessDigest(spec), report: &report}
	if err := live.initialize(spec); err != nil {
		return report, err
	}
	if err := live.start(); err != nil {
		return report, err
	}
	if err := live.snapshot("initial-state"); err != nil {
		return report, err
	}
	for i, flow := range plan {
		if err := live.runFlow(flow); err != nil {
			return report, err
		}
		if i == 1 {
			// Continue on a fresh, independently verified restored world.
			point, err := recoverLocalBusiness(run, PurchaseResourceID, "purchase", live.state, live.events, live.expectedVerification())
			live.recovery, report.Recovery = point, &point.Evidence
			if err != nil {
				return report, err
			}
			if err := live.start(); err != nil {
				return report, err
			}
			if err := live.snapshot("reopened-state"); err != nil {
				return report, err
			}
		}
	}
	if err := live.finish(); err != nil {
		return report, err
	}
	if run.starts != 2 || run.commands != 20 || live.state.Revision != 19 || len(report.Flows) != 4 || run.requests != 92 {
		return report, errors.New("registered purchase run coverage differs")
	}
	report.Passed = true
	return report, nil
}

func (live *purchaseLive) initialize(spec world.LedgerSpec) error {
	actorIDs := make([]string, 0, len(spec.Actors))
	for _, actor := range spec.Actors {
		actorIDs = append(actorIDs, actor.ID)
	}
	var verification world.LedgerVerification
	if err := live.provision(spec, actorIDs, &verification); err != nil {
		return fmt.Errorf("initialize world: %w", err)
	}
	if verification != live.expectedVerification() {
		return errors.New("independent genesis verification differs")
	}
	return nil
}

func (live *purchaseLive) snapshot(name string) error {
	if err := verifyBusinessSnapshot(live.localBusinessRun, live.state); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func (live *purchaseLive) expectedVerification() world.LedgerVerification {
	return world.LedgerVerification{WorldID: live.state.WorldID, Revision: live.state.Revision, Events: live.state.Revision,
		GenesisSHA256: live.genesis, StateSHA256: businessDigest(live.state), HeadSHA256: live.head}
}

func (live *purchaseLive) verifyOffline() error {
	return verifyOfflineBusiness(live.localBusinessRun, live.state, live.events, live.expectedVerification())
}

func (live *purchaseLive) observe(name string, status int, event *world.LedgerEvent) {
	live.report.Steps = append(live.report.Steps, PurchaseLiveObservation{name, status, live.state.Revision, businessDigest(live.state), event})
}

func (live *purchaseLive) refuse(name, actor string, command *world.LedgerCommand, status int) error {
	path := "/v1/snapshot"
	var body any
	if command != nil {
		path = "/v1/apply"
		body = command
	}
	if err := live.request(actor, path, body, status, nil); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := live.snapshot(name); err != nil {
		return err
	}
	live.observe(name, status, nil)
	return nil
}

func (live *purchaseLive) apply(name, actor string, command world.LedgerCommand, next world.LedgerState, changed []string) error {
	beforeSHA, afterSHA := businessDigest(live.state), businessDigest(next)
	var preview world.LedgerPreview
	if err := live.request(actor, "/v1/preview", &command, http.StatusOK, &preview); err != nil {
		return fmt.Errorf("%s preview: %w", name, err)
	}
	if preview.WorldID != next.WorldID || preview.Actor != actor || preview.Command != command || preview.BeforeSHA256 != beforeSHA || preview.AfterSHA256 != afterSHA || !reflect.DeepEqual(preview.NextState, next) || !slices.Equal(preview.ChangedOrders, changed) {
		return fmt.Errorf("%s: preview differs from independent business assertion", name)
	}
	if err := live.snapshot(name + " preview no write"); err != nil {
		return err
	}
	var event world.LedgerEvent
	if err := live.request(actor, "/v1/apply", &command, http.StatusOK, &event); err != nil {
		return fmt.Errorf("%s apply: %w", name, err)
	}
	roleIndex := slices.IndexFunc(live.state.Actors, func(a world.LedgerActor) bool { return a.ID == actor })
	// Digest the receipt independently from the declared wire contract.
	withoutDigest := event
	withoutDigest.SHA256 = ""
	if roleIndex < 0 || preview.Role != live.state.Actors[roleIndex].Role || event.Role != preview.Role || event.WorldID != next.WorldID || event.Actor != actor || event.Command != command || event.Sequence != next.Revision || event.EffectiveAt != next.Clock || event.ObservedAt <= 0 || event.PreviousSHA256 != live.head || event.BeforeSHA256 != beforeSHA || event.AfterSHA256 != afterSHA || event.SHA256 != businessDigest(withoutDigest) || !slices.Equal(event.ChangedOrders, changed) {
		return fmt.Errorf("%s: actual event does not bind the expected state transition", name)
	}
	live.state, live.head = next, event.SHA256
	live.events = append(live.events, event)
	if err := live.snapshot(name); err != nil {
		return err
	}
	live.observe(name, http.StatusOK, &event)
	return nil
}

func (live *purchaseLive) runFlow(flow purchaseExpectedFlow) error {
	first := live.state.Revision + 1
	for index, step := range flow.Steps {
		command := world.LedgerCommand{ID: "cmd-" + flow.OrderID + "-" + string(step.Action), Action: step.Action, ExpectedWorldRevision: live.state.Revision}
		if step.Action == world.LedgerAdvance {
			command.AdvanceTo = flow.Deadline
		} else {
			command.OrderID = flow.OrderID
			if index == 0 {
				command.ItemID, command.Units, command.Deadline = "item-paper", flow.Units, flow.Deadline
			} else {
				command.ExpectedOrderRevision = int64(index)
			}
		}
		if flow.OrderID == "order-receive" && step.Action == world.LedgerApprove {
			if err := live.refuse("buyer-cannot-approve", "actor-buyer", &command, http.StatusForbidden); err != nil {
				return err
			}
			stale := command
			stale.ExpectedWorldRevision--
			if err := live.refuse("stale-approval-cannot-commit", "actor-finance", &stale, http.StatusConflict); err != nil {
				return err
			}
			prematureAllocation := command
			prematureAllocation.ID, prematureAllocation.Action = "cmd-premature-allocation", world.LedgerAllocate
			if err := live.refuse("allocate-before-approval", "actor-warehouse", &prematureAllocation, http.StatusUnprocessableEntity); err != nil {
				return err
			}
		}
		next := live.state
		next.Items, next.Orders = slices.Clone(next.Items), slices.Clone(next.Orders)
		next.Revision++
		next.Items[0].OnHandUnits, next.Items[0].ReservedUnits = step.Stock, step.ReservedStock
		next.Budget.ReservedCents, next.Budget.SpentCents = step.ReservedBudget, step.Spent
		if step.Action == world.LedgerAdvance {
			next.Clock = flow.Deadline
		}
		order := world.LedgerOrder{ID: flow.OrderID, BuyerID: "actor-buyer", ItemID: "item-paper", Units: flow.Units,
			PriceCents: 125 * flow.Units, Deadline: flow.Deadline, Revision: int64(index + 1), Status: step.Status}
		if index == 0 {
			next.Orders = append(next.Orders, order)
			slices.SortFunc(next.Orders, func(a, b world.LedgerOrder) int { return strings.Compare(a.ID, b.ID) })
		} else {
			position := slices.IndexFunc(next.Orders, func(o world.LedgerOrder) bool { return o.ID == flow.OrderID })
			next.Orders[position] = order
		}
		if err := live.apply(flow.Goal+"/"+string(step.Action), "actor-"+string(step.Role), command, next, []string{flow.OrderID}); err != nil {
			return err
		}
	}
	live.report.Flows = append(live.report.Flows, PurchaseLiveFlow{flow.Goal, flow.OrderID, flow.Steps[len(flow.Steps)-1].Status, first, live.state.Revision})
	return nil
}

func (live *purchaseLive) finish() error {
	// Reuse the actual receipt after a process restart and later revisions.
	first := live.events[0]
	var repeated world.LedgerEvent
	if err := live.request(first.Actor, "/v1/apply", &first.Command, http.StatusOK, &repeated); err != nil || !reflect.DeepEqual(first, repeated) {
		return errors.New("exact retry differs from original persisted receipt")
	}
	if err := live.snapshot("exact-retry-no-write"); err != nil {
		return err
	}
	live.observe("exact-retry-no-write", http.StatusOK, &repeated)
	if err := live.refuse("missing-credential", "", nil, http.StatusUnauthorized); err != nil {
		return err
	}
	next := live.state
	next.Actors = slices.Clone(next.Actors)
	next.Revision++
	other := slices.IndexFunc(next.Actors, func(a world.LedgerActor) bool { return a.ID == "actor-buyer-other" })
	next.Actors[other].Active = false
	command := world.LedgerCommand{ID: "cmd-revoke-other", Action: world.LedgerRevoke, ExpectedWorldRevision: live.state.Revision, TargetActor: "actor-buyer-other"}
	if err := live.apply("revoke-role", "actor-administrator", command, next, []string{}); err != nil {
		return err
	}
	if err := live.refuse("revoked-actor-cannot-read", "actor-buyer-other", nil, http.StatusForbidden); err != nil {
		return err
	}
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
	live.report.FinalState = &live.state
	live.report.Verification = &verification
	return nil
}
