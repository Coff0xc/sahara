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

type ShipmentLiveReport struct {
	Version             int                       `json:"version"`
	Scope               string                    `json:"scope"`
	ExecutableSHA256    string                    `json:"executable_sha256"`
	FinalExecutableSHA  string                    `json:"final_executable_sha256,omitempty"`
	PlanSHA256          string                    `json:"plan_sha256"`
	Passed              bool                      `json:"passed"`
	Failure             string                    `json:"failure,omitempty"`
	HTTPRequests        int                       `json:"http_requests"`
	HTTPBudget          int                       `json:"http_budget"`
	ProcessStarts       int                       `json:"process_starts"`
	CLICommands         int                       `json:"cli_commands"`
	TimeBudgetMS        int64                     `json:"time_budget_ms"`
	ElapsedMS           int64                     `json:"elapsed_ms"`
	Flows               []string                  `json:"verified_business_goals"`
	Events              []world.ShipmentEvent     `json:"events"`
	FinalState          *world.ShipmentState      `json:"final_state,omitempty"`
	Verification        *world.LedgerVerification `json:"verification,omitempty"`
	Recovery            *BusinessRecoveryEvidence `json:"recovery,omitempty"`
	Replay              *world.LedgerVerification `json:"reservation_replay,omitempty"`
	PrivateStateRemoved bool                      `json:"private_state_removed"`
}

func shipmentProof(state world.ShipmentState, genesis, head string) world.LedgerVerification {
	return world.LedgerVerification{WorldID: state.WorldID, Revision: state.Revision, Events: state.Revision,
		GenesisSHA256: genesis, StateSHA256: businessDigest(state), HeadSHA256: head}
}

func executeShipmentStep(run *localBusinessRun, previous world.LedgerVerification, step shipmentLiveStep) (world.ShipmentEvent, error) {
	actor := "actor-" + string(step.Role)
	cmd := step.Command
	var event world.ShipmentEvent
	if step.Status != http.StatusOK {
		if err := run.request(actor, "/v1/apply", cmd, step.Status, nil); err != nil {
			return event, err
		}
		return event, verifyBusinessSnapshot(run, step.Expected)
	}
	var preview world.ShipmentPreview
	if err := run.request(actor, "/v1/preview", cmd, http.StatusOK, &preview); err != nil {
		return event, err
	}
	after := businessDigest(step.Expected)
	view := step.Expected
	if step.Role == world.LedgerBuyer {
		// Both synthetic orders in this plan belong to this buyer.
		view.Stock = []world.ShipmentStock{}
		view.Actors = []world.LedgerActor{{LedgerActorSpec: world.LedgerActorSpec{ID: actor, Role: step.Role}, Active: true}}
	}
	if preview.Actor != actor || preview.Role != step.Role || preview.Command != cmd || preview.WorldID != previous.WorldID ||
		preview.BeforeSHA256 != previous.StateSHA256 || preview.AfterSHA256 != after || !slices.Equal(preview.ChangedObjects, step.Changed) || !reflect.DeepEqual(preview.NextState, view) {
		return event, errors.New("shipment preview differs from registered balances or role visibility")
	}
	var unchanged world.LedgerVerification
	if err := run.request("actor-auditor", "/v1/verify", nil, http.StatusOK, &unchanged); err != nil || unchanged != previous {
		return event, errors.New("shipment preview changed the committed history")
	}
	if err := run.request(actor, "/v1/apply", cmd, http.StatusOK, &event); err != nil {
		return event, err
	}
	unsigned := event
	unsigned.SHA256 = ""
	if event.Actor != actor || event.Role != step.Role || event.Command != cmd || event.WorldID != previous.WorldID ||
		event.Sequence != previous.Revision+1 || event.ObservedAt <= 0 || event.EffectiveAt != step.Expected.Clock ||
		event.PreviousSHA256 != previous.HeadSHA256 || event.BeforeSHA256 != previous.StateSHA256 || event.AfterSHA256 != after ||
		event.SHA256 != businessDigest(unsigned) || !slices.Equal(event.ChangedObjects, step.Changed) {
		return event, errors.New("shipment receipt does not bind the expected state and history")
	}
	return event, verifyBusinessSnapshot(run, step.Expected)
}

// RunShipmentLive verifies the shipped CLI and loopback client across a
// backup taken in transit, continuing only on the independently pinned copy.
func RunShipmentLive(ctx context.Context, executable, expectedSHA string) (report ShipmentLiveReport, returnErr error) {
	started := time.Now()
	plan := buildShipmentLivePlan()
	report = ShipmentLiveReport{Version: 1, Scope: "synthetic-local", PlanSHA256: shipmentLivePlanDigest(plan), HTTPBudget: shipmentRequestBudget, TimeBudgetMS: shipmentTimeBudget.Milliseconds()}
	defer func() {
		report.ElapsedMS = time.Since(started).Milliseconds()
		if returnErr != nil {
			report.Failure = returnErr.Error()
			report.Passed = false
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, shipmentTimeBudget)
	defer cancel()
	run, err := openLocalBusinessRun(ctx, executable, expectedSHA, "sahara-shipment-live-", "shipment", "local_synthetic_shipment", shipmentRequestBudget)
	if run != nil {
		defer func() {
			report.HTTPRequests, report.ProcessStarts, report.CLICommands = run.requests, run.starts, run.commands
			removed, closeErr := run.close()
			report.FinalExecutableSHA, report.PrivateStateRemoved = run.finalSHA, removed
			returnErr = errors.Join(returnErr, closeErr)
		}()
	}
	if err != nil {
		return report, err
	}
	report.ExecutableSHA256 = expectedSHA
	var actors []string
	for _, actor := range plan.Genesis.Actors {
		actors = append(actors, actor.ID)
	}
	genesis := businessDigest(plan.Genesis)
	proof := shipmentProof(plan.Initial, genesis, genesis)
	var initial world.LedgerVerification
	if err := run.provision(plan.Genesis, actors, &initial); err != nil || initial != proof {
		return report, errors.New("shipment initialization differs from registered stock")
	}
	if err := run.start(); err != nil {
		return report, err
	}
	if err := verifyBusinessSnapshot(run, plan.Initial); err != nil {
		return report, err
	}
	var point *businessRecoveryPoint[world.ShipmentState, world.ShipmentEvent]
	var reservation world.LedgerReplay[world.ShipmentState]
	state := plan.Initial
	for _, step := range plan.Steps {
		event, err := executeShipmentStep(run, proof, step)
		if err != nil {
			return report, fmt.Errorf("%s: %w", step.Command.ID, err)
		}
		if step.Status != http.StatusOK {
			continue
		}
		report.Events = append(report.Events, event)
		state = step.Expected
		proof = shipmentProof(state, genesis, event.SHA256)
		if event.Command.Action == "reserve" {
			at := time.Unix(0, event.ObservedAt).UTC()
			reservation = world.LedgerReplay[world.ShipmentState]{State: state, Verification: proof, ObservedAt: &at}
		}
		if step.RestoreAfter {
			point, err = recoverLocalBusiness(run, ShipmentResourceID, "shipment", state, report.Events, proof)
			report.Recovery = &point.Evidence
			if err != nil {
				return report, err
			}
			if err := run.start(); err != nil {
				return report, err
			}
			var retry world.ShipmentEvent
			if err := run.request(event.Actor, "/v1/apply", event.Command, http.StatusOK, &retry); err != nil || !reflect.DeepEqual(event, retry) {
				return report, errors.New("restored dispatch retry differs from original receipt")
			}
			conflict := event.Command
			conflict.ShipmentID = "shipment-other"
			if err := run.request(event.Actor, "/v1/apply", conflict, http.StatusConflict, nil); err != nil {
				return report, err
			}
			if err := verifyBusinessSnapshot(run, state); err != nil {
				return report, err
			}
		}
	}
	var replay world.LedgerReplay[world.ShipmentState]
	if err := run.request("actor-auditor", "/v1/replay?revision=2", nil, http.StatusOK, &replay); err != nil || !reflect.DeepEqual(replay, reservation) {
		return report, errors.New("replayed reservation differs from original stock and proof")
	}
	report.Replay = &replay.Verification
	if err := run.request("actor-buyer", "/v1/replay?revision=2", nil, http.StatusForbidden, nil); err != nil {
		return report, err
	}
	verification, err := verifyHTTPBusiness(run, report.Events, proof)
	if err != nil {
		return report, err
	}
	if err := run.stop(); err != nil {
		return report, err
	}
	if err := verifyOfflineBusiness(run, state, report.Events, proof); err != nil {
		return report, err
	}
	if err := verifyOriginalBusinessAfterRecovery(run, point); err != nil {
		return report, err
	}
	report.Verification, report.FinalState = &verification, &state
	report.Flows, report.Passed = slices.Clone(plan.Goals), true
	return report, nil
}
