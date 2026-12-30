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
	bookingRequestBudget = 130
	bookingTimeBudget    = 2 * time.Minute
)

type BookingLiveReport struct {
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
	HTTPBudget          int                       `json:"http_budget"`
	TimeBudgetMS        int64                     `json:"time_budget_ms"`
	ElapsedMS           int64                     `json:"elapsed_ms"`
	Steps               []BookingLiveObservation  `json:"steps"`
	Flows               []string                  `json:"verified_business_goals"`
	FinalState          *world.BookingState       `json:"final_state,omitempty"`
	Verification        *world.LedgerVerification `json:"verification,omitempty"`
	Recovery            *BusinessRecoveryEvidence `json:"recovery,omitempty"`
	PrivateStateRemoved bool                      `json:"private_state_removed"`
}

type BookingLiveObservation struct {
	Name          string              `json:"name"`
	HTTPStatus    int                 `json:"http_status"`
	WorldRevision int64               `json:"world_revision"`
	StateSHA256   string              `json:"state_sha256"`
	Event         *world.BookingEvent `json:"event,omitempty"`
}

type bookingLive struct {
	*localBusinessRun
	state    world.BookingState
	genesis  string
	head     string
	events   []world.BookingEvent
	report   *BookingLiveReport
	recovery *businessRecoveryPoint[world.BookingState, world.BookingEvent]
}

func bookingLivePlanDigest(plan bookingLivePlan) string {
	return businessDigest(struct {
		Plan         bookingLivePlan `json:"plan"`
		Checks       []string        `json:"checks"`
		HTTPBudget   int             `json:"http_budget"`
		TimeBudgetMS int64           `json:"time_budget_ms"`
	}{plan, []string{"preview-no-write", "guest-own-bookings-and-credit", "guest-occupied-room-and-cleaning-privacy", "actual-receipt-chain", "live-backup-hash-pinned-restore-during-occupied-stay", "exact-retry-after-restart", "revoked-guest-cannot-read", "http-and-cli-history"}, bookingRequestBudget, bookingTimeBudget.Milliseconds()})
}

// RunBookingLive executes a registered, normal synthetic accommodation plan
// using the same isolated local process runner as the other business domains.
func RunBookingLive(ctx context.Context, executable, expectedSHA string) (report BookingLiveReport, returnErr error) {
	started := time.Now()
	plan := buildBookingLivePlan()
	report = BookingLiveReport{Version: 1, Scope: "synthetic-local", PlanSHA256: bookingLivePlanDigest(plan),
		Steps: []BookingLiveObservation{}, Flows: []string{}, HTTPBudget: bookingRequestBudget, TimeBudgetMS: bookingTimeBudget.Milliseconds()}
	defer func() {
		report.ElapsedMS = time.Since(started).Milliseconds()
		if returnErr != nil {
			report.Passed, report.Failure = false, returnErr.Error()
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, bookingTimeBudget)
	defer cancel()
	run, err := openLocalBusinessRun(ctx, executable, expectedSHA, "sahara-booking-live-", "booking", "local_synthetic_hospitality", bookingRequestBudget)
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
	live := bookingLive{localBusinessRun: run, state: plan.Initial, genesis: genesis, head: genesis, report: &report}
	actorIDs := make([]string, 0, len(plan.Genesis.Actors))
	for _, actor := range plan.Genesis.Actors {
		actorIDs = append(actorIDs, actor.ID)
	}
	var verification world.LedgerVerification
	if err := run.provision(plan.Genesis, actorIDs, &verification); err != nil || verification != live.expectedVerification() {
		return report, errors.New("booking genesis differs from independent contract")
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
			point, err := recoverLocalBusiness(run, BookingResourceID, "booking", live.state, live.events, live.expectedVerification())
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
	if run.starts != 2 || run.commands != 20 || live.state.Revision != 23 || len(report.Steps) != len(plan.Steps)+6 || run.requests != 120 {
		return report, errors.New("registered booking run coverage differs")
	}
	report.Flows, report.Passed = slices.Clone(plan.Goals), true
	return report, nil
}

func (live *bookingLive) snapshot() error {
	return verifyBusinessSnapshot(live.localBusinessRun, live.state)
}

func (live *bookingLive) expectedVerification() world.LedgerVerification {
	return world.LedgerVerification{WorldID: live.state.WorldID, Revision: live.state.Revision, Events: live.state.Revision,
		GenesisSHA256: live.genesis, StateSHA256: businessDigest(live.state), HeadSHA256: live.head}
}

func (live *bookingLive) verifyOffline() error {
	return verifyOfflineBusiness(live.localBusinessRun, live.state, live.events, live.expectedVerification())
}

func (live *bookingLive) observe(name string, status int, event *world.BookingEvent) {
	live.report.Steps = append(live.report.Steps, BookingLiveObservation{name, status, live.state.Revision, businessDigest(live.state), event})
}

// Guest views are derived here from the independently asserted full state,
// not from the application's projection. A different guest must not learn
// the occupant's booking ID, balances, records or cleaning employee IDs.
func expectedBookingGuestView(state world.BookingState, actorID string) world.BookingState {
	view := cloneBookingPlanState(state)
	view.Actors = []world.BookingActor{*bookingPlanActor(&state, actorID)}
	view.Bookings = []world.BookingRecord{}
	for _, record := range state.Bookings {
		if record.GuestID == actorID {
			view.Bookings = append(view.Bookings, record)
		}
	}
	for i := range view.Rooms {
		room := &view.Rooms[i]
		room.Cleanings = []world.BookingCleaning{}
		if !slices.ContainsFunc(view.Bookings, func(record world.BookingRecord) bool { return record.ID == room.OccupiedBookingID }) {
			room.OccupiedBookingID = ""
		}
	}
	return view
}

func (live *bookingLive) guestViews(name string) error {
	for _, actor := range []string{"actor-guest", "actor-guest-other"} {
		var seen world.BookingState
		if err := live.request(actor, "/v1/snapshot", nil, http.StatusOK, &seen); err != nil {
			return err
		}
		if !reflect.DeepEqual(seen, expectedBookingGuestView(live.state, actor)) {
			return errors.New("lodging guest view exposes unrelated credit, bookings or housekeeping history")
		}
		live.observe(name+"/"+actor, http.StatusOK, nil)
	}
	return nil
}

func (live *bookingLive) execute(step bookingPlanStep) error {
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
	actor := slices.IndexFunc(live.state.Actors, func(a world.BookingActor) bool { return a.ID == step.Actor })
	if actor < 0 {
		return errors.New("registered booking actor is absent")
	}
	role := live.state.Actors[actor].Role
	visibleNext := step.ExpectedState
	if role == world.BookingGuest {
		visibleNext = expectedBookingGuestView(step.ExpectedState, step.Actor)
	}
	var preview world.BookingPreview
	if err := live.request(step.Actor, "/v1/preview", &step.Command, http.StatusOK, &preview); err != nil {
		return err
	}
	if preview.WorldID != live.state.WorldID || preview.Actor != step.Actor || preview.Role != role || preview.Command != step.Command || preview.BeforeSHA256 != before || preview.AfterSHA256 != after || !slices.Equal(preview.ChangedObjects, step.Changed) || !reflect.DeepEqual(preview.NextState, visibleNext) {
		return errors.New("booking preview differs from independent business assertion")
	}
	if err := live.snapshot(); err != nil {
		return err
	}
	var event world.BookingEvent
	if err := live.request(step.Actor, "/v1/apply", &step.Command, http.StatusOK, &event); err != nil {
		return err
	}
	withoutDigest := event
	withoutDigest.SHA256 = ""
	if event.Actor != step.Actor || event.Role != role || event.WorldID != live.state.WorldID || event.Command != step.Command || event.Sequence != step.ExpectedState.Revision || event.EffectiveAt != step.ExpectedState.Clock || event.ObservedAt <= 0 || event.BeforeSHA256 != before || event.AfterSHA256 != after || event.PreviousSHA256 != live.head || event.SHA256 != businessDigest(withoutDigest) || !slices.Equal(event.ChangedObjects, step.Changed) {
		return errors.New("booking receipt does not bind independent state and event chain")
	}
	live.state, live.head = step.ExpectedState, event.SHA256
	live.events = append(live.events, event)
	if err := live.snapshot(); err != nil {
		return err
	}
	live.observe(step.Name, http.StatusOK, &event)
	if step.Name == "stay-checkin" || step.Name == "housekeeping-clean" {
		return live.guestViews(step.Name + "-guest-view")
	}
	return nil
}

func (live *bookingLive) finish() error {
	first := live.events[0]
	var repeated world.BookingEvent
	if err := live.request(first.Actor, "/v1/apply", &first.Command, http.StatusOK, &repeated); err != nil || !reflect.DeepEqual(first, repeated) {
		return errors.New("booking exact retry differs from original receipt")
	}
	if err := live.snapshot(); err != nil {
		return err
	}
	live.observe("exact-retry-no-write", http.StatusOK, &repeated)
	if err := live.request("actor-guest-low", "/v1/snapshot", nil, http.StatusForbidden, nil); err != nil {
		return err
	}
	if err := live.snapshot(); err != nil {
		return err
	}
	live.observe("revoked-guest-cannot-read", http.StatusForbidden, nil)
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
