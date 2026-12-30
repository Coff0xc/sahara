package world

import (
	"cmp"
	"fmt"
	"slices"
)

// Booking represents a fictional lodging service. Guests are synthetic
// actor IDs and money is an internal, non-transferable credit ledger.
const (
	BookingVersion                 = 1
	bookingNightSeconds            = 86400
	bookingGraceSeconds            = 7200
	maxBookings                    = 1024
	BookingGuest        LedgerRole = "guest"
	BookingReservation  LedgerRole = "reservation"
	BookingFrontdesk    LedgerRole = "frontdesk"
	BookingHousekeeping LedgerRole = "housekeeping"
)

type BookingStatus string

const (
	BookingRequested BookingStatus = "requested"
	BookingConfirmed BookingStatus = "confirmed"
	BookingCheckedIn BookingStatus = "checked_in"
	BookingCompleted BookingStatus = "completed"
	BookingCancelled BookingStatus = "cancelled"
	BookingDeclined  BookingStatus = "declined"
	BookingExpired   BookingStatus = "expired"
	BookingNoShow    BookingStatus = "no_show"
)

type BookingAction string

const (
	BookingRequest   BookingAction = "request"
	BookingConfirm   BookingAction = "confirm"
	BookingCancel    BookingAction = "cancel"
	BookingDecline   BookingAction = "decline"
	BookingCheckIn   BookingAction = "check-in"
	BookingCheckOut  BookingAction = "check-out"
	BookingCleanRoom BookingAction = "clean-room"
	BookingAdvance   BookingAction = "advance-clock"
	BookingRevoke    BookingAction = "revoke-actor"
)

type BookingRoomCondition string

const (
	BookingRoomClean    BookingRoomCondition = "clean"
	BookingRoomOccupied BookingRoomCondition = "occupied"
	BookingRoomDirty    BookingRoomCondition = "dirty"
)

type BookingRoomSpec struct {
	ID               string `json:"id"`
	Class            string `json:"class"`
	Capacity         int64  `json:"capacity"`
	NightlyRateCents int64  `json:"nightly_rate_cents"`
}

type BookingActorSpec struct {
	LedgerActorSpec
	CreditCents int64 `json:"credit_cents,omitempty"`
}

type BookingSpec struct {
	Version int                `json:"version"`
	WorldID string             `json:"world_id"`
	Site    string             `json:"site"`
	Clock   int64              `json:"clock_unix_seconds"`
	Rooms   []BookingRoomSpec  `json:"rooms"`
	Actors  []BookingActorSpec `json:"actors"`
}

type BookingCleaning struct {
	ActorID       string `json:"actor_id"`
	At            int64  `json:"at_unix_seconds"`
	WorldRevision int64  `json:"world_revision"`
}

type BookingRoom struct {
	BookingRoomSpec
	Condition         BookingRoomCondition `json:"condition"`
	OccupiedBookingID string               `json:"occupied_booking_id,omitempty"`
	Revision          int64                `json:"revision"`
	Cleanings         []BookingCleaning    `json:"cleanings"`
}

type BookingActor struct {
	BookingActorSpec
	Active     bool  `json:"active"`
	HeldCents  int64 `json:"held_cents"`
	SpentCents int64 `json:"spent_cents"`
}

type BookingRecord struct {
	ID                 string        `json:"id"`
	GuestID            string        `json:"guest_id"`
	RoomID             string        `json:"room_id"`
	Arrival            int64         `json:"arrival_unix_seconds"`
	Departure          int64         `json:"departure_unix_seconds"`
	Occupants          int64         `json:"occupants"`
	NightlyRateCents   int64         `json:"nightly_rate_cents"`
	TotalCents         int64         `json:"total_cents"`
	ChargedCents       int64         `json:"charged_cents"`
	CreatedAt          int64         `json:"created_unix_seconds"`
	CreatedRevision    int64         `json:"created_revision"`
	ConfirmedAt        int64         `json:"confirmed_unix_seconds,omitempty"`
	ConfirmedRevision  int64         `json:"confirmed_revision,omitempty"`
	CheckedInAt        int64         `json:"checked_in_unix_seconds,omitempty"`
	CheckedInRevision  int64         `json:"checked_in_revision,omitempty"`
	CheckedOutAt       int64         `json:"checked_out_unix_seconds,omitempty"`
	CheckedOutRevision int64         `json:"checked_out_revision,omitempty"`
	ClosedAt           int64         `json:"closed_unix_seconds,omitempty"`
	ClosedRevision     int64         `json:"closed_revision,omitempty"`
	Revision           int64         `json:"revision"`
	Status             BookingStatus `json:"status"`
}

type BookingState struct {
	Version  int             `json:"version"`
	WorldID  string          `json:"world_id"`
	Site     string          `json:"site"`
	Clock    int64           `json:"clock_unix_seconds"`
	Revision int64           `json:"revision"`
	Rooms    []BookingRoom   `json:"rooms"`
	Actors   []BookingActor  `json:"actors"`
	Bookings []BookingRecord `json:"bookings"`
}

type BookingCommand struct {
	ID                      string        `json:"id"`
	Action                  BookingAction `json:"action"`
	ExpectedWorldRevision   int64         `json:"expected_world_revision"`
	BookingID               string        `json:"booking_id,omitempty"`
	ExpectedBookingRevision int64         `json:"expected_booking_revision,omitempty"`
	RoomID                  string        `json:"room_id,omitempty"`
	ExpectedRoomRevision    int64         `json:"expected_room_revision,omitempty"`
	Arrival                 int64         `json:"arrival_unix_seconds,omitempty"`
	Departure               int64         `json:"departure_unix_seconds,omitempty"`
	Occupants               int64         `json:"occupants,omitempty"`
	AdvanceTo               int64         `json:"advance_to_unix_seconds,omitempty"`
	TargetActor             string        `json:"target_actor,omitempty"`
}

func bookingRoles() []LedgerRole {
	return []LedgerRole{BookingGuest, BookingReservation, BookingFrontdesk, BookingHousekeeping, LedgerScheduler, LedgerAdmin, LedgerAuditor}
}

func validRoomClass(class string) bool {
	return slices.Contains([]string{"standard", "suite", "accessible"}, class)
}

func terminalBooking(status BookingStatus) bool {
	return slices.Contains([]BookingStatus{BookingCompleted, BookingCancelled, BookingDeclined, BookingExpired, BookingNoShow}, status)
}

func reservedBooking(status BookingStatus) bool {
	return status == BookingConfirmed || status == BookingCheckedIn
}

func initializeBooking(spec BookingSpec) (BookingSpec, BookingState, error) {
	if spec.Version != BookingVersion || !ledgerID(spec.WorldID, "world") || !validIdentifier(spec.Site, 32) || spec.Clock <= 0 || spec.Clock > maxLedgerClock ||
		len(spec.Rooms) < 1 || len(spec.Rooms) > 128 || len(spec.Actors) < 1 || len(spec.Actors) > 128 {
		return BookingSpec{}, BookingState{}, fmt.Errorf("%w: invalid booking genesis", ErrLedgerRule)
	}
	spec.Rooms = slices.Clone(spec.Rooms)
	spec.Actors = slices.Clone(spec.Actors)
	slices.SortFunc(spec.Rooms, func(a, b BookingRoomSpec) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortFunc(spec.Actors, func(a, b BookingActorSpec) int { return cmp.Compare(a.ID, b.ID) })
	state := BookingState{Version: spec.Version, WorldID: spec.WorldID, Site: spec.Site, Clock: spec.Clock, Bookings: []BookingRecord{}}
	for i, room := range spec.Rooms {
		if !ledgerID(room.ID, "room") || !validRoomClass(room.Class) || room.Capacity < 1 || room.Capacity > 8 || room.NightlyRateCents < 1 || room.NightlyRateCents > 1_000_000 || i > 0 && room.ID == spec.Rooms[i-1].ID {
			return BookingSpec{}, BookingState{}, fmt.Errorf("%w: invalid or duplicate room", ErrLedgerRule)
		}
		state.Rooms = append(state.Rooms, BookingRoom{BookingRoomSpec: room, Condition: BookingRoomClean, Cleanings: []BookingCleaning{}})
	}
	roles := map[LedgerRole]bool{}
	for i, actor := range spec.Actors {
		if !ledgerID(actor.ID, "actor") || !slices.Contains(bookingRoles(), actor.Role) || i > 0 && actor.ID == spec.Actors[i-1].ID ||
			actor.Role == BookingGuest && (actor.CreditCents <= 0 || actor.CreditCents > 1_000_000_000) || actor.Role != BookingGuest && actor.CreditCents != 0 {
			return BookingSpec{}, BookingState{}, fmt.Errorf("%w: invalid or duplicate lodging actor", ErrLedgerRule)
		}
		roles[actor.Role] = true
		state.Actors = append(state.Actors, BookingActor{BookingActorSpec: actor, Active: true})
	}
	for _, role := range bookingRoles() {
		if !roles[role] {
			return BookingSpec{}, BookingState{}, fmt.Errorf("%w: missing lodging role %s", ErrLedgerRule, role)
		}
	}
	return spec, state, nil
}

func (state BookingState) actorIndex(id string) int {
	i, found := slices.BinarySearchFunc(state.Actors, id, func(actor BookingActor, key string) int { return cmp.Compare(actor.ID, key) })
	if !found {
		return -1
	}
	return i
}

func (state BookingState) roomIndex(id string) int {
	i, found := slices.BinarySearchFunc(state.Rooms, id, func(room BookingRoom, key string) int { return cmp.Compare(room.ID, key) })
	if !found {
		return -1
	}
	return i
}

func (state BookingState) bookingIndex(id string) (int, bool) {
	return slices.BinarySearchFunc(state.Bookings, id, func(record BookingRecord, key string) int { return cmp.Compare(record.ID, key) })
}

func (state BookingState) ledgerPosition() (string, int64, int64) {
	return state.WorldID, state.Revision, state.Clock
}

func (state BookingState) ledgerActor(id string) (LedgerActor, bool) {
	if i := state.actorIndex(id); i >= 0 {
		return LedgerActor{LedgerActorSpec: state.Actors[i].LedgerActorSpec, Active: state.Actors[i].Active}, true
	}
	return LedgerActor{}, false
}

func (state BookingState) ledgerActorIDs() []string {
	ids := make([]string, 0, len(state.Actors))
	for _, actor := range state.Actors {
		ids = append(ids, actor.ID)
	}
	return ids
}

func (cmd BookingCommand) ledgerCommandID() string { return cmd.ID }

func (cmd BookingCommand) validate() error {
	if !ledgerID(cmd.ID, "cmd") || cmd.ExpectedWorldRevision < 0 || cmd.ExpectedWorldRevision >= MaxLedgerEvents || cmd.ExpectedBookingRevision < 0 || cmd.ExpectedRoomRevision < 0 {
		return ErrLedgerRule
	}
	allowed := BookingCommand{ID: cmd.ID, Action: cmd.Action, ExpectedWorldRevision: cmd.ExpectedWorldRevision}
	switch cmd.Action {
	case BookingRequest:
		if !ledgerID(cmd.BookingID, "booking") || !ledgerID(cmd.RoomID, "room") || cmd.Arrival < 1 || cmd.Departure <= cmd.Arrival || cmd.Occupants < 1 || cmd.Occupants > 8 {
			return ErrLedgerRule
		}
		allowed.BookingID, allowed.RoomID, allowed.Arrival, allowed.Departure, allowed.Occupants = cmd.BookingID, cmd.RoomID, cmd.Arrival, cmd.Departure, cmd.Occupants
	case BookingCleanRoom:
		if !ledgerID(cmd.RoomID, "room") || cmd.ExpectedRoomRevision < 1 {
			return ErrLedgerRule
		}
		allowed.RoomID, allowed.ExpectedRoomRevision = cmd.RoomID, cmd.ExpectedRoomRevision
	case BookingAdvance:
		if cmd.AdvanceTo < 1 {
			return ErrLedgerRule
		}
		allowed.AdvanceTo = cmd.AdvanceTo
	case BookingRevoke:
		if !ledgerID(cmd.TargetActor, "actor") {
			return ErrLedgerRule
		}
		allowed.TargetActor = cmd.TargetActor
	case BookingConfirm, BookingCancel, BookingDecline, BookingCheckIn, BookingCheckOut:
		if !ledgerID(cmd.BookingID, "booking") || cmd.ExpectedBookingRevision < 1 {
			return ErrLedgerRule
		}
		allowed.BookingID, allowed.ExpectedBookingRevision = cmd.BookingID, cmd.ExpectedBookingRevision
	default:
		return ErrLedgerRule
	}
	if allowed != cmd {
		return ErrLedgerRule
	}
	return nil
}

func reduceBooking(state BookingState, actorID string, cmd BookingCommand) (BookingState, []string, error) {
	if err := cmd.validate(); err != nil {
		return BookingState{}, nil, err
	}
	i := state.actorIndex(actorID)
	if i < 0 || !state.Actors[i].Active {
		return BookingState{}, nil, ErrLedgerPermission
	}
	if state.Revision != cmd.ExpectedWorldRevision || state.Revision >= MaxLedgerEvents {
		return BookingState{}, nil, ErrLedgerConflict
	}
	actor := state.Actors[i]
	if actor.Role == BookingGuest && cmd.Action != BookingRequest && cmd.Action != BookingCancel {
		return BookingState{}, nil, ErrLedgerPermission
	}
	state.Actors = slices.Clone(state.Actors)
	state.Rooms = slices.Clone(state.Rooms)
	for i := range state.Rooms {
		state.Rooms[i].Cleanings = slices.Clone(state.Rooms[i].Cleanings)
	}
	state.Bookings = slices.Clone(state.Bookings)
	state.Revision++
	changed := []string{}
	switch cmd.Action {
	case BookingRequest:
		if actor.Role != BookingGuest {
			return BookingState{}, nil, ErrLedgerPermission
		}
		if err := state.requestBooking(actor.ID, cmd); err != nil {
			return BookingState{}, nil, err
		}
		changed = append(changed, cmd.BookingID)
	case BookingCleanRoom:
		if actor.Role != BookingHousekeeping {
			return BookingState{}, nil, ErrLedgerPermission
		}
		i := state.roomIndex(cmd.RoomID)
		if i < 0 || state.Rooms[i].Revision != cmd.ExpectedRoomRevision {
			return BookingState{}, nil, ErrLedgerConflict
		}
		room := &state.Rooms[i]
		if room.Condition != BookingRoomDirty || room.OccupiedBookingID != "" {
			return BookingState{}, nil, ErrLedgerRule
		}
		room.Condition = BookingRoomClean
		room.Revision++
		room.Cleanings = append(room.Cleanings, BookingCleaning{ActorID: actor.ID, At: state.Clock, WorldRevision: state.Revision})
		changed = append(changed, room.ID)
	case BookingAdvance:
		if actor.Role != LedgerScheduler {
			return BookingState{}, nil, ErrLedgerPermission
		}
		if cmd.AdvanceTo <= state.Clock || cmd.AdvanceTo > maxLedgerClock {
			return BookingState{}, nil, ErrLedgerRule
		}
		state.Clock = cmd.AdvanceTo
		for i := range state.Bookings {
			booking := &state.Bookings[i]
			switch {
			case booking.Status == BookingRequested && state.Clock >= booking.Arrival:
				state.closeBooking(booking, BookingExpired, 0)
			case booking.Status == BookingConfirmed && state.Clock >= booking.Arrival+bookingGraceSeconds:
				state.closeBooking(booking, BookingNoShow, booking.NightlyRateCents)
				changed = append(changed, booking.GuestID)
			default:
				continue
			}
			booking.Revision++
			changed = append(changed, booking.ID)
		}
	case BookingRevoke:
		if actor.Role != LedgerAdmin || actor.ID == cmd.TargetActor {
			return BookingState{}, nil, ErrLedgerPermission
		}
		i := state.actorIndex(cmd.TargetActor)
		if i < 0 || !state.Actors[i].Active {
			return BookingState{}, nil, ErrLedgerRule
		}
		state.Actors[i].Active = false
		changed = append(changed, cmd.TargetActor)
	default:
		i, found := state.bookingIndex(cmd.BookingID)
		if actor.Role == BookingGuest && (!found || state.Bookings[i].GuestID != actor.ID) {
			return BookingState{}, nil, ErrLedgerPermission
		}
		if !found || state.Bookings[i].Revision != cmd.ExpectedBookingRevision {
			return BookingState{}, nil, ErrLedgerConflict
		}
		booking := &state.Bookings[i]
		if terminalBooking(booking.Status) {
			return BookingState{}, nil, ErrLedgerRule
		}
		objects, err := state.transitionBooking(booking, actor, cmd.Action)
		if err != nil {
			return BookingState{}, nil, err
		}
		booking.Revision++
		changed = append(changed, booking.ID)
		changed = append(changed, objects...)
	}
	slices.Sort(changed)
	return state, slices.Compact(changed), nil
}

func (state *BookingState) requestBooking(guest string, cmd BookingCommand) error {
	index, exists := state.bookingIndex(cmd.BookingID)
	if exists {
		return ErrLedgerConflict
	}
	roomIndex := state.roomIndex(cmd.RoomID)
	if roomIndex < 0 || len(state.Bookings) >= maxBookings || cmd.Arrival <= state.Clock || cmd.Arrival > state.Clock+maxLedgerDue || cmd.Departure > maxLedgerClock ||
		cmd.Departure-cmd.Arrival < bookingNightSeconds || cmd.Departure-cmd.Arrival > 30*bookingNightSeconds || (cmd.Departure-cmd.Arrival)%bookingNightSeconds != 0 {
		return ErrLedgerRule
	}
	room := state.Rooms[roomIndex]
	if cmd.Occupants > room.Capacity {
		return ErrLedgerRule
	}
	nights := (cmd.Departure - cmd.Arrival) / bookingNightSeconds
	booking := BookingRecord{ID: cmd.BookingID, GuestID: guest, RoomID: room.ID, Arrival: cmd.Arrival, Departure: cmd.Departure, Occupants: cmd.Occupants,
		NightlyRateCents: room.NightlyRateCents, TotalCents: room.NightlyRateCents * nights, CreatedAt: state.Clock, CreatedRevision: state.Revision, Revision: 1, Status: BookingRequested}
	state.Bookings = slices.Insert(state.Bookings, index, booking)
	return nil
}

func (state *BookingState) closeBooking(booking *BookingRecord, status BookingStatus, charge int64) {
	guest := &state.Actors[state.actorIndex(booking.GuestID)]
	if reservedBooking(booking.Status) {
		guest.HeldCents -= booking.TotalCents
	}
	guest.SpentCents += charge
	booking.Status, booking.ChargedCents, booking.ClosedAt, booking.ClosedRevision = status, charge, state.Clock, state.Revision
}

func bookingCancellationCharge(booking BookingRecord, clock int64) int64 {
	if booking.ConfirmedAt != 0 && clock > booking.Arrival-bookingNightSeconds {
		return booking.NightlyRateCents
	}
	return 0
}

func (state *BookingState) transitionBooking(booking *BookingRecord, actor BookingActor, action BookingAction) ([]string, error) {
	room := &state.Rooms[state.roomIndex(booking.RoomID)]
	guest := &state.Actors[state.actorIndex(booking.GuestID)]
	switch action {
	case BookingConfirm:
		if actor.Role != BookingReservation {
			return nil, ErrLedgerPermission
		}
		if booking.Status != BookingRequested || state.Clock >= booking.Arrival || !guest.Active || booking.TotalCents > guest.CreditCents-guest.HeldCents-guest.SpentCents {
			return nil, ErrLedgerRule
		}
		for _, existing := range state.Bookings {
			if existing.RoomID == booking.RoomID && reservedBooking(existing.Status) && booking.Arrival < existing.Departure && existing.Arrival < booking.Departure {
				return nil, ErrLedgerConflict
			}
		}
		guest.HeldCents += booking.TotalCents
		booking.Status, booking.ConfirmedAt, booking.ConfirmedRevision = BookingConfirmed, state.Clock, state.Revision
		return []string{guest.ID}, nil
	case BookingDecline:
		if actor.Role != BookingReservation {
			return nil, ErrLedgerPermission
		}
		if booking.Status != BookingRequested {
			return nil, ErrLedgerRule
		}
		state.closeBooking(booking, BookingDeclined, 0)
	case BookingCancel:
		if actor.Role != BookingReservation && (actor.Role != BookingGuest || actor.ID != booking.GuestID) {
			return nil, ErrLedgerPermission
		}
		if booking.Status != BookingRequested && booking.Status != BookingConfirmed {
			return nil, ErrLedgerRule
		}
		wasConfirmed := booking.Status == BookingConfirmed
		state.closeBooking(booking, BookingCancelled, bookingCancellationCharge(*booking, state.Clock))
		if wasConfirmed {
			return []string{guest.ID}, nil
		}
	case BookingCheckIn:
		if actor.Role != BookingFrontdesk {
			return nil, ErrLedgerPermission
		}
		if booking.Status != BookingConfirmed || state.Clock < booking.Arrival || state.Clock >= booking.Arrival+bookingGraceSeconds || !guest.Active || room.Condition != BookingRoomClean || room.OccupiedBookingID != "" {
			return nil, ErrLedgerRule
		}
		booking.Status, booking.CheckedInAt, booking.CheckedInRevision = BookingCheckedIn, state.Clock, state.Revision
		room.Condition, room.OccupiedBookingID = BookingRoomOccupied, booking.ID
		room.Revision++
		return []string{room.ID}, nil
	case BookingCheckOut:
		if actor.Role != BookingFrontdesk {
			return nil, ErrLedgerPermission
		}
		if booking.Status != BookingCheckedIn || state.Clock <= booking.CheckedInAt || room.Condition != BookingRoomOccupied || room.OccupiedBookingID != booking.ID {
			return nil, ErrLedgerRule
		}
		booking.CheckedOutAt, booking.CheckedOutRevision = state.Clock, state.Revision
		state.closeBooking(booking, BookingCompleted, booking.TotalCents)
		room.Condition, room.OccupiedBookingID = BookingRoomDirty, ""
		room.Revision++
		return []string{room.ID, guest.ID}, nil
	default:
		return nil, ErrLedgerRule
	}
	return nil, nil
}
