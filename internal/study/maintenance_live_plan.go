package study

import (
	"net/http"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/world"
)

const maintenanceClock = 1800000000

type maintenancePlanStep struct {
	Name          string                   `json:"name"`
	Actor         string                   `json:"actor"`
	Command       world.MaintenanceCommand `json:"command"`
	Status        int                      `json:"status"`
	ExpectedState world.MaintenanceState   `json:"expected_state"`
	Changed       []string                 `json:"changed_tickets"`
	RestartAfter  bool                     `json:"restart_after,omitempty"`
}

type maintenanceLivePlan struct {
	Genesis world.MaintenanceSpec  `json:"genesis"`
	Initial world.MaintenanceState `json:"initial"`
	Steps   []maintenancePlanStep  `json:"steps"`
	Goals   []string               `json:"business_goals"`
}

// The fixed plan is an independent business oracle. It explicitly declares
// the new ticket, appointment, service record, time and refusal at each step;
// it never calls the application's command reducer or validation functions.
type maintenancePlanBuilder struct {
	state world.MaintenanceState
	steps []maintenancePlanStep
}

func maintenancePlanGenesis() (world.MaintenanceSpec, world.MaintenanceState) {
	spec := world.MaintenanceSpec{Version: 1, WorldID: "world-maintenance-live", Site: "synthetic-facility", Clock: maintenanceClock,
		Assets: []world.MaintenanceAssetSpec{
			{ID: "asset-a", Trade: "general", InspectionInterval: 86400},
			{ID: "asset-b", Trade: "general", InspectionInterval: 172800},
		}}
	for _, role := range []world.LedgerRole{world.LedgerAdmin, world.LedgerAuditor, "planner", "requester", world.LedgerScheduler, "technician", "verifier"} {
		actor := world.MaintenanceActorSpec{LedgerActorSpec: world.LedgerActorSpec{ID: "actor-" + string(role), Role: role}}
		if role == "technician" {
			actor.Trade = "general"
		}
		spec.Actors = append(spec.Actors, actor)
	}
	spec.Actors = append(spec.Actors, world.MaintenanceActorSpec{LedgerActorSpec: world.LedgerActorSpec{ID: "actor-technician-other", Role: "technician"}, Trade: "facility"})
	slices.SortFunc(spec.Actors, func(a, b world.MaintenanceActorSpec) int { return strings.Compare(a.ID, b.ID) })
	state := world.MaintenanceState{Version: spec.Version, WorldID: spec.WorldID, Site: spec.Site, Clock: spec.Clock, Tickets: []world.MaintenanceTicket{}}
	for _, asset := range spec.Assets {
		state.Assets = append(state.Assets, world.MaintenanceAsset{MaintenanceAssetSpec: asset, Serviceable: true, LastServiceAt: spec.Clock, NextInspectionAt: spec.Clock + asset.InspectionInterval})
	}
	for _, actor := range spec.Actors {
		state.Actors = append(state.Actors, world.MaintenanceActor{MaintenanceActorSpec: actor, Active: true})
	}
	return spec, state
}

func cloneMaintenancePlanState(state world.MaintenanceState) world.MaintenanceState {
	state.Assets, state.Actors, state.Tickets = slices.Clone(state.Assets), slices.Clone(state.Actors), slices.Clone(state.Tickets)
	for i := range state.Tickets {
		state.Tickets[i].Attempts = slices.Clone(state.Tickets[i].Attempts)
	}
	return state
}

func planMaintenanceTicket(state *world.MaintenanceState, id string) *world.MaintenanceTicket {
	return &state.Tickets[slices.IndexFunc(state.Tickets, func(ticket world.MaintenanceTicket) bool { return ticket.ID == id })]
}

func planMaintenanceAsset(state *world.MaintenanceState, id string) *world.MaintenanceAsset {
	return &state.Assets[slices.IndexFunc(state.Assets, func(asset world.MaintenanceAsset) bool { return asset.ID == id })]
}

func (builder *maintenancePlanBuilder) step(name, actor string, command world.MaintenanceCommand, status int, changed []string, edit func(*world.MaintenanceState)) {
	command.ID, command.ExpectedWorldRevision = "cmd-"+name, builder.state.Revision
	if command.TicketID != "" && command.Action != world.MaintenanceRequest {
		command.ExpectedTicketRevision = planMaintenanceTicket(&builder.state, command.TicketID).Revision
	}
	next := cloneMaintenancePlanState(builder.state)
	if status == http.StatusOK {
		next.Revision++
		edit(&next)
	}
	builder.steps = append(builder.steps, maintenancePlanStep{name, actor, command, status, next, changed, false})
	builder.state = next
}

func (builder *maintenancePlanBuilder) request(name, ticket, asset string, kind world.MaintenanceKind, minutes, deadline int64) {
	command := world.MaintenanceCommand{Action: world.MaintenanceRequest, TicketID: ticket, Kind: kind, AssetID: asset, Minutes: minutes, Deadline: deadline}
	builder.step(name, "actor-requester", command, http.StatusOK, []string{ticket}, func(state *world.MaintenanceState) {
		state.Tickets = append(state.Tickets, world.MaintenanceTicket{ID: ticket, Kind: kind, RequesterID: "actor-requester", AssetID: asset, Minutes: minutes,
			Deadline: deadline, CreatedAt: state.Clock, CreatedRevision: state.Revision, Revision: 1, Status: world.MaintenanceRequested, Attempts: []world.MaintenanceAttempt{}})
		slices.SortFunc(state.Tickets, func(a, b world.MaintenanceTicket) int { return strings.Compare(a.ID, b.ID) })
		if kind == world.MaintenanceCorrective {
			planMaintenanceAsset(state, asset).Serviceable = false
		}
	})
}

func (builder *maintenancePlanBuilder) update(name, actor, ticket string, command world.MaintenanceCommand, status world.MaintenanceStatus, edit func(*world.MaintenanceState, *world.MaintenanceTicket)) {
	command.TicketID = ticket
	builder.step(name, actor, command, http.StatusOK, []string{ticket}, func(state *world.MaintenanceState) {
		current := planMaintenanceTicket(state, ticket)
		current.Revision++
		current.Status = status
		if edit != nil {
			edit(state, current)
		}
	})
}

func (builder *maintenancePlanBuilder) approve(name, ticket string) {
	builder.update(name, "actor-planner", ticket, world.MaintenanceCommand{Action: world.MaintenanceApprove}, world.MaintenanceApproved, nil)
}

func (builder *maintenancePlanBuilder) schedule(name, ticket string, start int64) {
	builder.update(name, "actor-planner", ticket, world.MaintenanceCommand{Action: world.MaintenanceSchedule, TechnicianID: "actor-technician", Start: start}, world.MaintenanceScheduled,
		func(state *world.MaintenanceState, current *world.MaintenanceTicket) {
			current.Attempts = append(current.Attempts, world.MaintenanceAttempt{TechnicianID: "actor-technician", BookedAt: state.Clock, Start: start, End: start + current.Minutes*60, Outcome: "pending"})
		})
}

func (builder *maintenancePlanBuilder) advance(name string, clock int64) {
	builder.step(name, "actor-scheduler", world.MaintenanceCommand{Action: world.MaintenanceAdvance, AdvanceTo: clock}, http.StatusOK, []string{}, func(state *world.MaintenanceState) {
		state.Clock = clock
	})
}

func (builder *maintenancePlanBuilder) start(name, ticket string) {
	builder.update(name, "actor-technician", ticket, world.MaintenanceCommand{Action: world.MaintenanceStart}, world.MaintenanceActive,
		func(state *world.MaintenanceState, current *world.MaintenanceTicket) {
			current.Attempts[len(current.Attempts)-1].StartedAt = state.Clock
			planMaintenanceAsset(state, current.AssetID).Serviceable = false
		})
}

func (builder *maintenancePlanBuilder) finish(name, ticket string, minutes int64) {
	builder.update(name, "actor-technician", ticket, world.MaintenanceCommand{Action: world.MaintenanceFinish, WorkMinutes: minutes}, world.MaintenanceReview,
		func(state *world.MaintenanceState, current *world.MaintenanceTicket) {
			attempt := &current.Attempts[len(current.Attempts)-1]
			attempt.FinishedAt, attempt.WorkMinutes = state.Clock, minutes
		})
}

func (builder *maintenancePlanBuilder) accept(name, ticket string, nextInspection int64) {
	builder.update(name, "actor-verifier", ticket, world.MaintenanceCommand{Action: world.MaintenanceAccept}, world.MaintenanceCompleted,
		func(state *world.MaintenanceState, current *world.MaintenanceTicket) {
			attempt := &current.Attempts[len(current.Attempts)-1]
			attempt.Outcome, attempt.OutcomeAt, attempt.ReviewerID = "accepted", state.Clock, "actor-verifier"
			current.ClosedAt, current.ClosedRevision = state.Clock, state.Revision
			asset := planMaintenanceAsset(state, current.AssetID)
			asset.Serviceable, asset.LastServiceAt, asset.CompletedJobs, asset.NextInspectionAt = true, state.Clock, 1, nextInspection
		})
}

func (builder *maintenancePlanBuilder) cancelBooking(name, ticket string) {
	builder.update(name, "actor-planner", ticket, world.MaintenanceCommand{Action: world.MaintenanceCancel}, world.MaintenanceCancelled,
		func(state *world.MaintenanceState, current *world.MaintenanceTicket) {
			attempt := &current.Attempts[len(current.Attempts)-1]
			attempt.Outcome, attempt.OutcomeAt = "voided", state.Clock
			current.ClosedAt, current.ClosedRevision = state.Clock, state.Revision
		})
}

func buildMaintenanceLivePlan() maintenanceLivePlan {
	spec, initial := maintenancePlanGenesis()
	builder := maintenancePlanBuilder{state: cloneMaintenancePlanState(initial)}
	const preventive, corrective, cancelled, rebooked = "ticket-preventive", "ticket-corrective", "ticket-cancelled", "ticket-rebooked"
	// Complete preventive maintenance and renew the inspection calendar.
	builder.request("preventive-request", preventive, "asset-a", world.MaintenancePreventive, 15, maintenanceClock+3600)
	builder.approve("preventive-approve", preventive)
	builder.schedule("preventive-schedule", preventive, maintenanceClock+60)
	builder.step("start-before-booking", "actor-technician", world.MaintenanceCommand{Action: world.MaintenanceStart, TicketID: preventive}, http.StatusUnprocessableEntity, nil, nil)
	builder.advance("preventive-start-time", maintenanceClock+60)
	builder.start("preventive-start", preventive)
	builder.advance("preventive-finish-time", maintenanceClock+960)
	builder.finish("preventive-finish", preventive, 15)
	builder.accept("preventive-accept", preventive, maintenanceClock+960+86400)
	// Corrective request is unavailable immediately. A returned attempt is
	// retained, reopened across an actual process restart, and independently
	// accepted after the second complete booked work period.
	builder.request("corrective-request", corrective, "asset-b", world.MaintenanceCorrective, 10, maintenanceClock+7200)
	builder.approve("corrective-approve", corrective)
	builder.step("wrong-trade-booking", "actor-planner", world.MaintenanceCommand{Action: world.MaintenanceSchedule, TicketID: corrective, TechnicianID: "actor-technician-other", Start: maintenanceClock + 960}, http.StatusUnprocessableEntity, nil, nil)
	builder.schedule("corrective-schedule", corrective, maintenanceClock+960)
	builder.start("corrective-start", corrective)
	builder.step("finish-before-elapsed-work", "actor-technician", world.MaintenanceCommand{Action: world.MaintenanceFinish, TicketID: corrective, WorkMinutes: 10}, http.StatusUnprocessableEntity, nil, nil)
	builder.advance("corrective-finish-time", maintenanceClock+1560)
	builder.finish("corrective-finish", corrective, 10)
	builder.step("technician-cannot-verify", "actor-technician", world.MaintenanceCommand{Action: world.MaintenanceAccept, TicketID: corrective}, http.StatusForbidden, nil, nil)
	builder.update("corrective-return", "actor-verifier", corrective, world.MaintenanceCommand{Action: world.MaintenanceReturn}, world.MaintenanceApproved,
		func(state *world.MaintenanceState, ticket *world.MaintenanceTicket) {
			attempt := &ticket.Attempts[0]
			attempt.Outcome, attempt.OutcomeAt, attempt.ReviewerID = "returned", state.Clock, "actor-verifier"
		})
	builder.steps[len(builder.steps)-1].RestartAfter = true
	builder.schedule("corrective-rebook", corrective, maintenanceClock+1560)
	builder.start("corrective-restart", corrective)
	builder.advance("corrective-refinish-time", maintenanceClock+2160)
	builder.finish("corrective-refinish", corrective, 10)
	builder.accept("corrective-accept", corrective, maintenanceClock+172800)
	// Two assets compete for one qualified technician. A cancelled booking
	// releases capacity; the other previously refused booking can then commit.
	builder.request("cancelled-request", cancelled, "asset-a", world.MaintenancePreventive, 12, maintenanceClock+9000)
	builder.approve("cancelled-approve", cancelled)
	builder.schedule("cancelled-schedule", cancelled, maintenanceClock+2220)
	builder.request("rebooked-request", rebooked, "asset-b", world.MaintenancePreventive, 12, maintenanceClock+9000)
	builder.approve("rebooked-approve", rebooked)
	builder.step("booking-capacity-overlap", "actor-planner", world.MaintenanceCommand{Action: world.MaintenanceSchedule, TicketID: rebooked, TechnicianID: "actor-technician", Start: maintenanceClock + 2220}, http.StatusConflict, nil, nil)
	builder.cancelBooking("cancelled-release", cancelled)
	builder.schedule("rebooked-schedule", rebooked, maintenanceClock+2220)
	builder.cancelBooking("rebooked-release", rebooked)
	builder.step("revoke-unused-technician", "actor-administrator", world.MaintenanceCommand{Action: world.MaintenanceRevoke, TargetActor: "actor-technician-other"}, http.StatusOK, []string{}, func(state *world.MaintenanceState) {
		index := slices.IndexFunc(state.Actors, func(actor world.MaintenanceActor) bool { return actor.ID == "actor-technician-other" })
		state.Actors[index].Active = false
	})
	return maintenanceLivePlan{Genesis: spec, Initial: initial, Steps: builder.steps,
		Goals: []string{"preventive-service-and-inspection-renewal", "corrective-service-return-and-rework", "cancel-reservation-and-rebook-capacity"}}
}
