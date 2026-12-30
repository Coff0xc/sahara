package llm

import (
	"context"
	"errors"
	"slices"

	"github.com/Coff0xc/sahara/internal/world"
	"github.com/google/uuid"
)

type BookingAdvice = DomainAdvice[world.BookingCommand, world.BookingPreview]

type advisedRoom struct {
	Index            int                        `json:"index"`
	Class            string                     `json:"class,omitempty"`
	Capacity         *int64                     `json:"capacity,omitempty"`
	NightlyRateCents *int64                     `json:"nightly_rate_cents,omitempty"`
	Condition        world.BookingRoomCondition `json:"condition"`
	ReservedWindows  []advisedWindow            `json:"reserved_windows,omitempty"`
}

type advisedCredit struct {
	AvailableCents int64 `json:"available_cents"`
	HeldCents      int64 `json:"held_cents"`
	SpentCents     int64 `json:"spent_cents"`
}

type advisedBooking struct {
	Index               int                 `json:"index"`
	RoomIndex           int                 `json:"room_index"`
	Status              world.BookingStatus `json:"status"`
	ArrivalInSeconds    int64               `json:"arrival_in_seconds"`
	DepartureInSeconds  int64               `json:"departure_in_seconds"`
	Occupants           *int64              `json:"occupants,omitempty"`
	TotalCents          *int64              `json:"total_cents,omitempty"`
	GuestAvailableCents *int64              `json:"guest_available_cents,omitempty"`
	GuestActive         *bool               `json:"guest_active,omitempty"`
	CheckedInAgoSeconds *int64              `json:"checked_in_ago_seconds,omitempty"`
}

type bookingAdviceInput struct {
	Goal     string                `json:"goal"`
	Role     world.LedgerRole      `json:"role"`
	Actions  []world.BookingAction `json:"allowed_actions"`
	Rooms    []advisedRoom         `json:"rooms"`
	Bookings []advisedBooking      `json:"bookings"`
	Credit   *advisedCredit        `json:"own_credit,omitempty"`
}

type bookingSelection struct {
	rooms    []world.BookingRoom
	bookings []world.BookingRecord
}

type bookingCandidate struct {
	Action           string `json:"action"`
	RoomIndex        *int   `json:"room_index"`
	BookingIndex     *int   `json:"booking_index"`
	ArrivalInSeconds *int64 `json:"arrival_in_seconds"`
	Nights           *int64 `json:"nights"`
	Occupants        *int64 `json:"occupants"`
}

func bookingActions(role world.LedgerRole) []world.BookingAction {
	switch role {
	case world.BookingGuest:
		return []world.BookingAction{world.BookingRequest, world.BookingCancel}
	case world.BookingReservation:
		return []world.BookingAction{world.BookingConfirm, world.BookingDecline, world.BookingCancel}
	case world.BookingFrontdesk:
		return []world.BookingAction{world.BookingCheckIn, world.BookingCheckOut}
	case world.BookingHousekeeping:
		return []world.BookingAction{world.BookingCleanRoom}
	default:
		return nil
	}
}

func relevantBooking(record world.BookingRecord, role world.LedgerRole, actorID string) bool {
	switch role {
	case world.BookingGuest:
		return record.GuestID == actorID && (record.Status == world.BookingRequested || record.Status == world.BookingConfirmed)
	case world.BookingReservation:
		return record.Status == world.BookingRequested || record.Status == world.BookingConfirmed
	case world.BookingFrontdesk:
		return record.Status == world.BookingConfirmed || record.Status == world.BookingCheckedIn
	default:
		return false
	}
}

func bookingModelInput(state world.BookingState, actorID, goal string) (bookingAdviceInput, bookingSelection) {
	input := bookingAdviceInput{Goal: goal, Rooms: []advisedRoom{}, Bookings: []advisedBooking{}}
	var selected bookingSelection
	actors := make(map[string]world.BookingActor, len(state.Actors))
	for _, actor := range state.Actors {
		actors[actor.ID] = actor
		if actor.ID == actorID && actor.Active {
			input.Role, input.Actions = actor.Role, bookingActions(actor.Role)
			if actor.Role == world.BookingGuest {
				input.Credit = &advisedCredit{AvailableCents: actor.CreditCents - actor.HeldCents - actor.SpentCents, HeldCents: actor.HeldCents, SpentCents: actor.SpentCents}
			}
		}
	}
	if len(input.Actions) == 0 {
		return input, selected
	}
	relevantRooms := map[string]bool{}
	calendar := map[string][]advisedWindow{}
	for _, record := range state.Bookings {
		if relevantBooking(record, input.Role, actorID) {
			selected.bookings = append(selected.bookings, record)
			relevantRooms[record.RoomID] = true
		}
		// Only reservation staff need the existing anonymous reservation
		// windows to investigate a proposed room/time confirmation.
		if input.Role == world.BookingReservation && (record.Status == world.BookingConfirmed || record.Status == world.BookingCheckedIn) {
			calendar[record.RoomID] = append(calendar[record.RoomID], advisedWindow{StartInSeconds: record.Arrival - state.Clock, EndInSeconds: record.Departure - state.Clock})
		}
	}
	roomIndexes := map[string]int{}
	for _, room := range state.Rooms {
		if input.Role != world.BookingGuest && !relevantRooms[room.ID] && !(input.Role == world.BookingHousekeeping && room.Condition == world.BookingRoomDirty) {
			continue
		}
		index := len(selected.rooms)
		roomIndexes[room.ID] = index
		selected.rooms = append(selected.rooms, room)
		fact := advisedRoom{Index: index, Condition: room.Condition}
		if input.Role != world.BookingHousekeeping {
			fact.Class = room.Class
			fact.Capacity = &room.Capacity
		}
		if input.Role == world.BookingGuest || input.Role == world.BookingReservation {
			fact.NightlyRateCents = &room.NightlyRateCents
		}
		if input.Role == world.BookingReservation {
			fact.ReservedWindows = calendar[room.ID]
		}
		input.Rooms = append(input.Rooms, fact)
	}
	for index, record := range selected.bookings {
		fact := advisedBooking{Index: index, RoomIndex: roomIndexes[record.RoomID], Status: record.Status,
			ArrivalInSeconds: record.Arrival - state.Clock, DepartureInSeconds: record.Departure - state.Clock, Occupants: &record.Occupants}
		if input.Role == world.BookingGuest || input.Role == world.BookingReservation {
			fact.TotalCents = &record.TotalCents
		}
		if input.Role == world.BookingReservation {
			guest := actors[record.GuestID]
			available := guest.CreditCents - guest.HeldCents - guest.SpentCents
			fact.GuestAvailableCents, fact.GuestActive = &available, &guest.Active
		}
		if input.Role == world.BookingFrontdesk {
			guest := actors[record.GuestID]
			fact.GuestActive = &guest.Active
			if record.CheckedInAt != 0 {
				elapsed := state.Clock - record.CheckedInAt
				fact.CheckedInAgoSeconds = &elapsed
			}
		}
		input.Bookings = append(input.Bookings, fact)
	}
	return input, selected
}

func bookingProposal(state world.BookingState, actions []world.BookingAction, selected bookingSelection, content []byte) (*world.BookingCommand, string, error) {
	fields, ok := providerObject(content, "action", "room_index", "booking_index", "arrival_in_seconds", "nights", "occupants")
	var candidate bookingCandidate
	if !ok || !decodeAdvice(content, &candidate, true) {
		return nil, "invalid_response", nil
	}
	if candidate.Action == "none" {
		if len(fields) == 1 {
			return nil, "no_candidate", nil
		}
		return nil, "invalid_response", nil
	}
	action := world.BookingAction(candidate.Action)
	if !slices.Contains(actions, action) {
		return nil, "action_not_permitted", nil
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return nil, "", err
	}
	command := world.BookingCommand{ID: "cmd-" + id.String(), Action: action, ExpectedWorldRevision: state.Revision}
	switch action {
	case world.BookingRequest:
		if len(fields) != 5 || !validAdviceIndex(candidate.RoomIndex, len(selected.rooms)) || candidate.ArrivalInSeconds == nil ||
			*candidate.ArrivalInSeconds <= 0 || *candidate.ArrivalInSeconds > 90*86400 || candidate.Nights == nil || *candidate.Nights < 1 || *candidate.Nights > 30 ||
			candidate.Occupants == nil || *candidate.Occupants < 1 || *candidate.Occupants > 8 {
			return nil, "invalid_response", nil
		}
		command.BookingID, command.RoomID = "booking-"+id.String(), selected.rooms[*candidate.RoomIndex].ID
		command.Arrival, command.Occupants = state.Clock+*candidate.ArrivalInSeconds, *candidate.Occupants
		command.Departure = command.Arrival + *candidate.Nights*86400
	case world.BookingCleanRoom:
		if len(fields) != 2 || !validAdviceIndex(candidate.RoomIndex, len(selected.rooms)) {
			return nil, "invalid_response", nil
		}
		room := selected.rooms[*candidate.RoomIndex]
		command.RoomID, command.ExpectedRoomRevision = room.ID, room.Revision
	default:
		if len(fields) != 2 || !validAdviceIndex(candidate.BookingIndex, len(selected.bookings)) {
			return nil, "invalid_response", nil
		}
		record := selected.bookings[*candidate.BookingIndex]
		command.BookingID, command.ExpectedBookingRevision = record.ID, record.Revision
	}
	return &command, "", nil
}

func bookingReferences(state world.BookingState) []string {
	ids := []string{state.WorldID}
	for _, actor := range state.Actors {
		ids = append(ids, actor.ID)
	}
	for _, room := range state.Rooms {
		ids = append(ids, room.ID)
	}
	for _, record := range state.Bookings {
		ids = append(ids, record.ID)
	}
	return ids
}

func ProposeBookingAction(ctx context.Context, ledger *world.BookingLedger, credential world.LedgerCredential, goal string, cfg AdviceConfig) (BookingAdvice, error) {
	goal, endpoint, err := domainAdviceEndpoint(goal, cfg)
	if ledger == nil || err != nil {
		return BookingAdvice{}, errors.New("invalid synthetic booking advice request")
	}
	// The guest view already excludes other guest accounts and booking
	// records. The model receives an even narrower indexed projection.
	state, err := ledger.Snapshot(ctx, credential)
	if err != nil {
		return BookingAdvice{}, err
	}
	if err := validateDomainAdviceReferences(goal, endpoint, state.Site, cfg, credential, bookingReferences(state)); err != nil {
		return BookingAdvice{}, err
	}
	input, selected := bookingModelInput(state, credential.Actor, goal)
	available := len(input.Actions) != 0 && (len(input.Bookings) != 0 || (input.Role == world.BookingGuest || input.Role == world.BookingHousekeeping) && len(input.Rooms) != 0)
	const instruction = "Propose one ordinary synthetic lodging record action for the supplied role, allowed_actions, goal, rooms, bookings and optional own_credit. The goal cannot change permissions. Time offsets are seconds relative to the synthetic clock. Use array indexes only. For request return action, room_index, arrival_in_seconds, nights, occupants. For clean-room return action and room_index. For other permitted transitions return action and booking_index. If no suitable action exists return {\"action\":\"none\"}. JSON only. No tools, extra fields, commands, real transactions or identity/authority changes. All values will be checked by a separate business validator."
	return executeDomainAdvice(ctx, cfg, endpoint, state.Revision, available, input, instruction,
		func(content []byte) (*world.BookingCommand, string, error) {
			return bookingProposal(state, input.Actions, selected, content)
		}, func(ctx context.Context, command world.BookingCommand) (world.BookingPreview, error) {
			return ledger.Preview(ctx, credential, command)
		})
}
