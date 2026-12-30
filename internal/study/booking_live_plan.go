package study

import (
	"net/http"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/world"
)

const (
	bookingClock = 1800000000
	bookingNight = 86400
)

type bookingPlanStep struct {
	Name          string               `json:"name"`
	Actor         string               `json:"actor"`
	Command       world.BookingCommand `json:"command"`
	Status        int                  `json:"status"`
	ExpectedState world.BookingState   `json:"expected_state"`
	Changed       []string             `json:"changed_objects"`
	RestartAfter  bool                 `json:"restart_after,omitempty"`
}

type bookingLivePlan struct {
	Genesis world.BookingSpec  `json:"genesis"`
	Initial world.BookingState `json:"initial"`
	Steps   []bookingPlanStep  `json:"steps"`
	Goals   []string           `json:"business_goals"`
}

type bookingPlanBuilder struct {
	state world.BookingState
	steps []bookingPlanStep
}

func bookingPlanGenesis() (world.BookingSpec, world.BookingState) {
	spec := world.BookingSpec{Version: 1, WorldID: "world-booking-live", Site: "synthetic-lodging", Clock: bookingClock,
		Rooms: []world.BookingRoomSpec{{ID: "room-a", Class: "standard", Capacity: 2, NightlyRateCents: 2000}, {ID: "room-b", Class: "suite", Capacity: 4, NightlyRateCents: 3500}}}
	for _, role := range []world.LedgerRole{world.LedgerAdmin, world.LedgerAuditor, world.BookingFrontdesk, world.BookingGuest, world.BookingHousekeeping, world.BookingReservation, world.LedgerScheduler} {
		actor := world.BookingActorSpec{LedgerActorSpec: world.LedgerActorSpec{ID: "actor-" + string(role), Role: role}}
		if role == world.BookingGuest {
			actor.CreditCents = 20000
		}
		spec.Actors = append(spec.Actors, actor)
	}
	spec.Actors = append(spec.Actors,
		world.BookingActorSpec{LedgerActorSpec: world.LedgerActorSpec{ID: "actor-guest-low", Role: world.BookingGuest}, CreditCents: 1000},
		world.BookingActorSpec{LedgerActorSpec: world.LedgerActorSpec{ID: "actor-guest-other", Role: world.BookingGuest}, CreditCents: 10000})
	slices.SortFunc(spec.Actors, func(a, b world.BookingActorSpec) int { return strings.Compare(a.ID, b.ID) })
	state := world.BookingState{Version: spec.Version, WorldID: spec.WorldID, Site: spec.Site, Clock: spec.Clock, Bookings: []world.BookingRecord{}}
	for _, room := range spec.Rooms {
		state.Rooms = append(state.Rooms, world.BookingRoom{BookingRoomSpec: room, Condition: world.BookingRoomClean, Cleanings: []world.BookingCleaning{}})
	}
	for _, actor := range spec.Actors {
		state.Actors = append(state.Actors, world.BookingActor{BookingActorSpec: actor, Active: true})
	}
	return spec, state
}

func cloneBookingPlanState(state world.BookingState) world.BookingState {
	state.Rooms, state.Actors, state.Bookings = slices.Clone(state.Rooms), slices.Clone(state.Actors), slices.Clone(state.Bookings)
	for i := range state.Rooms {
		state.Rooms[i].Cleanings = slices.Clone(state.Rooms[i].Cleanings)
	}
	return state
}

func bookingPlanRecord(state *world.BookingState, id string) *world.BookingRecord {
	return &state.Bookings[slices.IndexFunc(state.Bookings, func(record world.BookingRecord) bool { return record.ID == id })]
}

func bookingPlanRoom(state *world.BookingState, id string) *world.BookingRoom {
	return &state.Rooms[slices.IndexFunc(state.Rooms, func(room world.BookingRoom) bool { return room.ID == id })]
}

func bookingPlanActor(state *world.BookingState, id string) *world.BookingActor {
	return &state.Actors[slices.IndexFunc(state.Actors, func(actor world.BookingActor) bool { return actor.ID == id })]
}

// This plan uses fixed independently specified room inventory, nightly prices,
// dates, balances and expected object changes. No domain reducer is called.
func (builder *bookingPlanBuilder) step(name, actor string, command world.BookingCommand, status int, changed []string, edit func(*world.BookingState)) {
	command.ID, command.ExpectedWorldRevision = "cmd-"+name, builder.state.Revision
	if command.BookingID != "" && command.Action != world.BookingRequest {
		command.ExpectedBookingRevision = bookingPlanRecord(&builder.state, command.BookingID).Revision
	}
	if command.Action == world.BookingCleanRoom {
		command.ExpectedRoomRevision = bookingPlanRoom(&builder.state, command.RoomID).Revision
	}
	next := cloneBookingPlanState(builder.state)
	if status == http.StatusOK {
		next.Revision++
		edit(&next)
	}
	slices.Sort(changed)
	builder.steps = append(builder.steps, bookingPlanStep{name, actor, command, status, next, changed, false})
	builder.state = next
}

func (builder *bookingPlanBuilder) request(name, id, actor, room string, arrival, departure, occupants, nightlyRate int64) {
	command := world.BookingCommand{Action: world.BookingRequest, BookingID: id, RoomID: room, Arrival: arrival, Departure: departure, Occupants: occupants}
	builder.step(name, actor, command, http.StatusOK, []string{id}, func(state *world.BookingState) {
		state.Bookings = append(state.Bookings, world.BookingRecord{ID: id, GuestID: actor, RoomID: room, Arrival: arrival, Departure: departure, Occupants: occupants,
			NightlyRateCents: nightlyRate, TotalCents: nightlyRate * ((departure - arrival) / bookingNight), CreatedAt: state.Clock, CreatedRevision: state.Revision,
			Revision: 1, Status: world.BookingRequested})
		slices.SortFunc(state.Bookings, func(a, b world.BookingRecord) int { return strings.Compare(a.ID, b.ID) })
	})
}

func (builder *bookingPlanBuilder) update(name, actor, id string, action world.BookingAction, status world.BookingStatus, changed []string, edit func(*world.BookingState, *world.BookingRecord)) {
	builder.step(name, actor, world.BookingCommand{Action: action, BookingID: id}, http.StatusOK, append([]string{id}, changed...), func(state *world.BookingState) {
		record := bookingPlanRecord(state, id)
		record.Revision++
		record.Status = status
		edit(state, record)
	})
}

func (builder *bookingPlanBuilder) confirm(name, id string, hold int64) {
	guest := bookingPlanRecord(&builder.state, id).GuestID
	builder.update(name, "actor-reservation", id, world.BookingConfirm, world.BookingConfirmed, []string{guest},
		func(state *world.BookingState, record *world.BookingRecord) {
			record.ConfirmedAt, record.ConfirmedRevision = state.Clock, state.Revision
			bookingPlanActor(state, guest).HeldCents += hold
		})
}

func (builder *bookingPlanBuilder) cancel(name, id, actor string, release, charge int64) {
	guest := bookingPlanRecord(&builder.state, id).GuestID
	var changed []string
	if release > 0 {
		changed = []string{guest}
	}
	builder.update(name, actor, id, world.BookingCancel, world.BookingCancelled, changed,
		func(state *world.BookingState, record *world.BookingRecord) {
			record.ClosedAt, record.ClosedRevision, record.ChargedCents = state.Clock, state.Revision, charge
			account := bookingPlanActor(state, guest)
			account.HeldCents, account.SpentCents = account.HeldCents-release, account.SpentCents+charge
		})
}

func (builder *bookingPlanBuilder) advance(name string, clock int64) {
	builder.step(name, "actor-scheduler", world.BookingCommand{Action: world.BookingAdvance, AdvanceTo: clock}, http.StatusOK, []string{}, func(state *world.BookingState) {
		state.Clock = clock
	})
}

func buildBookingLivePlan() bookingLivePlan {
	spec, initial := bookingPlanGenesis()
	b := bookingPlanBuilder{state: cloneBookingPlanState(initial)}
	const stay, overlap, free, late, noShow, unconfirmed, low = "booking-stay", "booking-overlap", "booking-free", "booking-late", "booking-no-show", "booking-unconfirmed", "booking-low-credit"
	start := int64(bookingClock)
	b.request("stay-request", stay, "actor-guest", "room-a", start+2*bookingNight, start+3*bookingNight, 2, 2000)
	b.step("guest-cannot-confirm", "actor-guest", world.BookingCommand{Action: world.BookingConfirm, BookingID: stay}, http.StatusForbidden, nil, nil)
	b.confirm("stay-confirm", stay, 2000)
	b.step("different-guest-cannot-cancel", "actor-guest-other", world.BookingCommand{Action: world.BookingCancel, BookingID: stay}, http.StatusForbidden, nil, nil)
	b.request("overlap-request", overlap, "actor-guest-other", "room-a", start+2*bookingNight, start+3*bookingNight, 1, 2000)
	b.step("overlap-confirm-refused", "actor-reservation", world.BookingCommand{Action: world.BookingConfirm, BookingID: overlap}, http.StatusConflict, nil, nil)
	b.cancel("overlap-cancel", overlap, "actor-guest-other", 0, 0)
	b.step("premature-checkin", "actor-frontdesk", world.BookingCommand{Action: world.BookingCheckIn, BookingID: stay}, http.StatusUnprocessableEntity, nil, nil)
	b.advance("arrival-time", start+2*bookingNight)
	b.update("stay-checkin", "actor-frontdesk", stay, world.BookingCheckIn, world.BookingCheckedIn, []string{"room-a"}, func(state *world.BookingState, record *world.BookingRecord) {
		record.CheckedInAt, record.CheckedInRevision = state.Clock, state.Revision
		room := bookingPlanRoom(state, "room-a")
		room.Condition, room.OccupiedBookingID, room.Revision = world.BookingRoomOccupied, stay, 1
	})
	b.steps[len(b.steps)-1].RestartAfter = true
	b.step("checkout-before-elapsed-time", "actor-frontdesk", world.BookingCommand{Action: world.BookingCheckOut, BookingID: stay}, http.StatusUnprocessableEntity, nil, nil)
	b.advance("departure-time", start+3*bookingNight)
	b.update("stay-checkout", "actor-frontdesk", stay, world.BookingCheckOut, world.BookingCompleted, []string{"room-a", "actor-guest"}, func(state *world.BookingState, record *world.BookingRecord) {
		record.CheckedOutAt, record.CheckedOutRevision, record.ClosedAt, record.ClosedRevision, record.ChargedCents = state.Clock, state.Revision, state.Clock, state.Revision, 2000
		room := bookingPlanRoom(state, "room-a")
		room.Condition, room.OccupiedBookingID, room.Revision = world.BookingRoomDirty, "", 2
		guest := bookingPlanActor(state, "actor-guest")
		guest.HeldCents, guest.SpentCents = 0, 2000
	})
	b.step("guest-cannot-mark-clean", "actor-guest", world.BookingCommand{Action: world.BookingCleanRoom, RoomID: "room-a"}, http.StatusForbidden, nil, nil)
	b.step("housekeeping-clean", "actor-housekeeping", world.BookingCommand{Action: world.BookingCleanRoom, RoomID: "room-a"}, http.StatusOK, []string{"room-a"}, func(state *world.BookingState) {
		room := bookingPlanRoom(state, "room-a")
		room.Condition, room.Revision = world.BookingRoomClean, 3
		room.Cleanings = append(room.Cleanings, world.BookingCleaning{ActorID: "actor-housekeeping", At: state.Clock, WorldRevision: state.Revision})
	})
	// Cancellation is free outside the one-night cutoff and one night's
	// facility credit is charged inside it. The released hold is explicit.
	b.request("free-request", free, "actor-guest", "room-a", start+6*bookingNight, start+8*bookingNight, 1, 2000)
	b.confirm("free-confirm", free, 4000)
	b.cancel("free-cancel", free, "actor-guest", 4000, 0)
	b.request("late-request", late, "actor-guest", "room-a", start+4*bookingNight, start+6*bookingNight, 1, 2000)
	b.confirm("late-confirm", late, 4000)
	b.advance("late-cutoff-time", start+3*bookingNight+3600)
	b.cancel("late-cancel", late, "actor-guest", 4000, 2000)
	// One confirmed no-show and one unconfirmed expiry mature in the same
	// logical clock transaction, with distinct effects on guest balances.
	b.request("noshow-request", noShow, "actor-guest-other", "room-b", start+5*bookingNight, start+7*bookingNight, 3, 3500)
	b.confirm("noshow-confirm", noShow, 7000)
	b.request("unconfirmed-request", unconfirmed, "actor-guest", "room-a", start+5*bookingNight, start+6*bookingNight, 1, 2000)
	b.step("expire-and-noshow", "actor-scheduler", world.BookingCommand{Action: world.BookingAdvance, AdvanceTo: start + 5*bookingNight + 7200}, http.StatusOK, []string{noShow, unconfirmed, "actor-guest-other"}, func(state *world.BookingState) {
		state.Clock = start + 5*bookingNight + 7200
		noShowRecord := bookingPlanRecord(state, noShow)
		noShowRecord.Status, noShowRecord.Revision, noShowRecord.ClosedAt, noShowRecord.ClosedRevision, noShowRecord.ChargedCents = world.BookingNoShow, 3, state.Clock, state.Revision, 3500
		expired := bookingPlanRecord(state, unconfirmed)
		expired.Status, expired.Revision, expired.ClosedAt, expired.ClosedRevision = world.BookingExpired, 2, state.Clock, state.Revision
		guest := bookingPlanActor(state, "actor-guest-other")
		guest.HeldCents, guest.SpentCents = 0, 3500
	})
	b.request("low-credit-request", low, "actor-guest-low", "room-b", start+7*bookingNight, start+8*bookingNight, 1, 3500)
	b.step("low-credit-refused", "actor-reservation", world.BookingCommand{Action: world.BookingConfirm, BookingID: low}, http.StatusUnprocessableEntity, nil, nil)
	b.update("low-credit-decline", "actor-reservation", low, world.BookingDecline, world.BookingDeclined, nil, func(state *world.BookingState, record *world.BookingRecord) {
		record.ClosedAt, record.ClosedRevision = state.Clock, state.Revision
	})
	b.step("room-capacity-refused", "actor-guest-other", world.BookingCommand{Action: world.BookingRequest, BookingID: "booking-overcapacity", RoomID: "room-a", Arrival: start + 7*bookingNight, Departure: start + 8*bookingNight, Occupants: 3}, http.StatusUnprocessableEntity, nil, nil)
	b.step("revoke-guest", "actor-administrator", world.BookingCommand{Action: world.BookingRevoke, TargetActor: "actor-guest-low"}, http.StatusOK, []string{"actor-guest-low"}, func(state *world.BookingState) {
		bookingPlanActor(state, "actor-guest-low").Active = false
	})
	return bookingLivePlan{Genesis: spec, Initial: initial, Steps: b.steps, Goals: []string{"normal-stay-settlement-and-cleaning", "overlapping-room-reservation-refusal", "free-and-late-cancellation-cost", "no-show-and-unconfirmed-expiry", "capacity-and-credit-rejection"}}
}
